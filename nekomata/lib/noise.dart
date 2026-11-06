import 'dart:convert';
import 'dart:math';
import 'dart:typed_data';

import 'package:cryptography/cryptography.dart';
import 'package:cryptography/dart.dart';

/// Noise XX/IK with X25519/AES-GCM/SHA256 (Plan M6, Dart UI side).
///
/// This is a line-for-line port of `internal/noise/noise.go` (protocol
/// names, HKDF layout, nonce discipline, transcript binding, token order)
/// plus the transport framing of `internal/transport/noise.go`
/// (base64 frames, AD `nmp/v1`). The bearer (TCP/WS) only ever sees
/// base64 ciphertext, exactly like the Go `NoiseConn`.
///
/// Interop anchors (emitted by `.tmp/noisevec`, Go stdlib):
///   sha256("hello") = 2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824
///   hkdf(ck=32x0x01, "hello-ikm") = 8a36b873…9766 / 0bef4f5e…9776
///   AES-GCM(key=32x0x02, nonce=12x0x00, AD="nmp/v1", "hello noise")
///     = base64 "MhdWoooMMM9C4cagMn8eOS7Mw/CL3n0wnoub"
///   X25519(priv=32x0x11) pub = 7b4e909b…73f13
///   X25519(priv=32x0x22) pub = 0faa684e…70f20
///   DH(0x11, 0x22) = 9e004098…f35056
/// See `test/noise_test.dart` for the assertions.

const String protocolXX = 'Noise_XX_25519_AESGCM_SHA256';
const String protocolIK = 'Noise_IK_25519_AESGCM_SHA256';
const String noiseADString = 'nmp/v1';
const int noiseHashLen = 32;
const int noiseDhLen = 32;
const int noiseMaxHandshakeMessage = 65535;
const int _maxNonce = 0xFFFFFFFFFFFFFFFF;

Uint8List get noiseAD => Uint8List.fromList(utf8.encode(noiseADString));

class NoiseException implements Exception {
  const NoiseException(this.message);
  final String message;
  @override
  String toString() => 'NoiseException: $message';
}

Uint8List _hashSum(List<int> a, [List<int>? b]) {
  final h = const DartSha256().hashSync([...a, ...?b]);
  return Uint8List.fromList(h.bytes);
}

Uint8List _hmacSum(List<int> key, List<int> data) {
  final mac = DartHmac.sha256().calculateMacSync(
    data,
    secretKeyData: SecretKeyData(Uint8List.fromList(key)),
    nonce: const [],
  );
  return Uint8List.fromList(mac.bytes);
}

/// HKDF from Noise §5 (chaining-key derivation, counter layout `i`).
List<Uint8List> noiseHkdf(List<int> ck, List<int> ikm, int num) {
  final tempKey = _hmacSum(ck, ikm);
  final outs = <Uint8List>[];
  var prev = <int>[];
  for (var i = 1; i <= num; i++) {
    final cur = _hmacSum(tempKey, [...prev, i]);
    outs.add(cur);
    prev = cur;
  }
  return outs;
}

/// AES-GCM nonce layout (matches Go `nonceBytes`): 4 zero bytes +
/// 8-byte big-endian counter. Invisible to self-consistency tests,
/// load-bearing for Go interop.
Uint8List noiseNonceBytes(int n) {
  final out = Uint8List(12);
  final view = ByteData.view(out.buffer);
  view.setUint32(0, 0);
  view.setUint32(4, (n >> 32) & 0xFFFFFFFF);
  view.setUint32(8, n & 0xFFFFFFFF);
  return out;
}

/// X25519 keypair. [priv] keeps the raw 32-byte seed (like Go's
/// `KeypairFromSecret`); clamping happens inside the DH itself and is
/// idempotent, so raw and clamped forms interoperate.
class NoiseKeypair {
  NoiseKeypair(this.priv, this.pub);

  final Uint8List priv;
  final Uint8List pub;

  static final DartX25519 _x = DartX25519();

  static Future<NoiseKeypair> generate() async {
    final rng = Random.secure();
    final seed = Uint8List.fromList(
      List<int>.generate(32, (_) => rng.nextInt(256)),
    );
    return fromSecret(seed);
  }

  static Future<NoiseKeypair> fromSecret(List<int> raw) async {
    if (raw.length != noiseDhLen) {
      throw const NoiseException('noise: bad static key length');
    }
    final kp = await _x.newKeyPairFromSeed(raw);
    final pub = await kp.extractPublicKey();
    return NoiseKeypair(
      Uint8List.fromList(raw),
      Uint8List.fromList(pub.bytes),
    );
  }

  static void checkPublicKey(List<int> raw) {
    if (raw.length != noiseDhLen) {
      throw const NoiseException('noise: bad public key length');
    }
  }
}

Future<Uint8List> noiseDh(NoiseKeypair local, List<int> remotePub) async {
  NoiseKeypair.checkPublicKey(remotePub);
  if (local.priv.length != noiseDhLen) {
    throw const NoiseException('noise: missing dh key');
  }
  final data = SimpleKeyPairData(
    Uint8List.fromList(local.priv),
    publicKey: SimplePublicKey(
      Uint8List.fromList(local.pub),
      type: KeyPairType.x25519,
    ),
    type: KeyPairType.x25519,
  );
  final remote = SimplePublicKey(
    Uint8List.fromList(remotePub),
    type: KeyPairType.x25519,
  );
  final shared = DartX25519().sharedSecretSync(
    keyPairData: data,
    remotePublicKey: remote,
  ) as SecretKeyData;
  return Uint8List.fromList(shared.bytes);
}

/// One direction's AEAD state. Empty keys pass plaintext through (handshake
/// pre-key phase) and still bind it into the transcript via MixHash.
class NoiseCipherState {
  NoiseCipherState();

  Uint8List _k = Uint8List(0);
  bool hasKey = false;
  int n = 0;

  void initializeKey(List<int> k) {
    _k = Uint8List.fromList(k);
    hasKey = true;
    n = 0;
  }

  static final DartAesGcm _aes = DartAesGcm.with256bits();

  Uint8List encryptWithAd(List<int> ad, List<int> plaintext) {
    if (!hasKey) return Uint8List.fromList(plaintext);
    if (n == _maxNonce) throw const NoiseException('noise: nonce exhausted');
    final nonce = noiseNonceBytes(n);
    final box = _aes.encryptSync(
      plaintext,
      secretKeyData: SecretKeyData(Uint8List.fromList(_k)),
      nonce: nonce,
      aad: ad,
    );
    n++;
    // Go's gcm.Seal output is ciphertext||tag; concat to match byte-for-byte.
    return Uint8List.fromList([...box.cipherText, ...box.mac.bytes]);
  }

  Uint8List decryptWithAd(List<int> ad, List<int> ciphertext) {
    if (!hasKey) return Uint8List.fromList(ciphertext);
    if (n == _maxNonce) throw const NoiseException('noise: nonce exhausted');
    if (ciphertext.length < 16) {
      throw const NoiseException('noise: truncated message');
    }
    final nonce = noiseNonceBytes(n);
    final split = ciphertext.length - 16;
    final box = SecretBox(
      ciphertext.sublist(0, split),
      nonce: nonce,
      mac: Mac(ciphertext.sublist(split)),
    );
    try {
      final pt = _aes.decryptSync(
        box,
        secretKeyData: SecretKeyData(Uint8List.fromList(_k)),
        aad: ad,
      );
      n++;
      return Uint8List.fromList(pt);
    } on SecretBoxAuthenticationError {
      throw const NoiseException('noise: authentication failed');
    }
  }

  void rekey() {
    if (!hasKey) return;
    _k = _hmacSum(_k, const []);
    n = 0;
  }
}

class _SymmetricState {
  _SymmetricState(this.ck, this.h);

  Uint8List ck;
  Uint8List h;
  final NoiseCipherState cs = NoiseCipherState();

  factory _SymmetricState.named(String protocolName) {
    final raw = utf8.encode(protocolName);
    Uint8List h;
    if (raw.length <= noiseHashLen) {
      h = Uint8List(noiseHashLen);
      h.setRange(0, raw.length, raw);
    } else {
      h = _hashSum(raw);
    }
    return _SymmetricState(Uint8List.fromList(h), Uint8List.fromList(h));
  }

  void mixHash(List<int> data) {
    h = _hashSum(h, data);
  }

  void mixKey(List<int> ikm) {
    final outs = noiseHkdf(ck, ikm, 2);
    ck = outs[0];
    cs.initializeKey(outs[1]);
  }

  Uint8List encryptAndHash(List<int> plaintext) {
    final ct = cs.encryptWithAd(h, plaintext);
    mixHash(ct);
    return ct;
  }

  Uint8List decryptAndHash(List<int> ciphertext) {
    final pt = cs.decryptWithAd(h, ciphertext);
    mixHash(ciphertext);
    return pt;
  }

  (NoiseCipherState, NoiseCipherState) split() {
    final outs = noiseHkdf(ck, const [], 2);
    final c1 = NoiseCipherState()..initializeKey(outs[0]);
    final c2 = NoiseCipherState()..initializeKey(outs[1]);
    return (c1, c2);
  }
}

// Token kinds in a message pattern.
enum _Tok { e, s, ee, es, se, ss }

const List<List<_Tok>> _patternXX = [
  [_Tok.e],
  [_Tok.e, _Tok.ee, _Tok.s],
  [_Tok.s, _Tok.se, _Tok.ss],
];

const List<List<_Tok>> _patternIK = [
  [_Tok.e, _Tok.es, _Tok.s, _Tok.ss],
  [_Tok.e, _Tok.ee, _Tok.se],
];

/// One side of an XX or IK handshake. Async only because ephemeral
/// generation needs the async X25519 keypair constructor; all crypto
/// below it is synchronous.
class NoiseHandshake {
  NoiseHandshake._({
    required _SymmetricState symm,
    required this.localStatic,
    required this.initiator,
    // ignore: library_private_types_in_public_api
    required this.pattern,
  }) : _symm = symm; // ignore: prefer_initializing_formals

  final _SymmetricState _symm;
  final NoiseKeypair? localStatic;
  NoiseKeypair? e;
  List<int>? rs;
  List<int>? re;
  final bool initiator;
  // ignore: library_private_types_in_public_api
  final List<List<_Tok>> pattern;
  int msgIndex = 0;
  bool complete = false;

  static NoiseHandshake xxInitiator(NoiseKeypair s) => NoiseHandshake._(
        symm: _SymmetricState.named(protocolXX),
        localStatic: s,
        initiator: true,
        pattern: _patternXX,
      );

  static NoiseHandshake xxResponder(NoiseKeypair s) => NoiseHandshake._(
        symm: _SymmetricState.named(protocolXX),
        localStatic: s,
        initiator: false,
        pattern: _patternXX,
      );

  static NoiseHandshake ikInitiator(NoiseKeypair s, List<int> peerStatic) {
    NoiseKeypair.checkPublicKey(peerStatic);
    final symm = _SymmetricState.named(protocolIK);
    symm.mixHash(peerStatic);
    return NoiseHandshake._(
      symm: symm,
      localStatic: s,
      initiator: true,
      pattern: _patternIK,
    )..rs = List<int>.from(peerStatic);
  }

  static NoiseHandshake ikResponder(NoiseKeypair s) {
    final symm = _SymmetricState.named(protocolIK);
    symm.mixHash(s.pub);
    return NoiseHandshake._(
      symm: symm,
      localStatic: s,
      initiator: false,
      pattern: _patternIK,
    );
  }

  Future<Uint8List> _dh(NoiseKeypair? local, List<int>? remote) async {
    if (local == null || remote == null) {
      throw const NoiseException('noise: missing dh key');
    }
    return noiseDh(local, remote);
  }

  /// Emits the next handshake message (payload may be empty).
  Future<Uint8List> writeMessage([List<int> payload = const []]) async {
    if (complete) throw const NoiseException('noise: handshake complete');
    if ((msgIndex % 2 == 1) == initiator) {
      throw NoiseException('noise: turn violation at message $msgIndex');
    }
    final out = <int>[];
    for (final t in pattern[msgIndex]) {
      switch (t) {
        case _Tok.e:
          e = await NoiseKeypair.generate();
          _symm.mixHash(e!.pub);
          out.addAll(e!.pub);
        case _Tok.s:
          out.addAll(_symm.encryptAndHash(localStatic!.pub));
        case _Tok.ee:
        case _Tok.es:
        case _Tok.se:
        case _Tok.ss:
          late Uint8List dhOut;
          switch (t) {
            case _Tok.ee:
              dhOut = await _dh(e, re);
            case _Tok.es:
              dhOut = initiator
                  ? await _dh(e, rs)
                  : await _dh(localStatic, re);
            case _Tok.se:
              dhOut = initiator
                  ? await _dh(localStatic, re)
                  : await _dh(e, rs);
            case _Tok.ss:
              if (localStatic == null || rs == null) {
                throw const NoiseException('noise: missing dh key');
              }
              dhOut = await noiseDh(localStatic!, rs!);
            case _Tok.e:
            case _Tok.s:
              throw StateError('unreachable');
          }
          _symm.mixKey(dhOut);
      }
    }
    out.addAll(_symm.encryptAndHash(payload));
    msgIndex++;
    if (msgIndex >= pattern.length) complete = true;
    return Uint8List.fromList(out);
  }

  /// Processes the next handshake message, returning its payload.
  Future<Uint8List> readMessage(List<int> msg) async {
    if (complete) throw const NoiseException('noise: handshake complete');
    if (msg.length > noiseMaxHandshakeMessage) {
      throw NoiseException(
          'noise: handshake message too large: ${msg.length}');
    }
    if ((msgIndex % 2 == 0) == initiator) {
      throw NoiseException('noise: turn violation at message $msgIndex');
    }
    var off = 0;
    Uint8List take(int n) {
      if (off + n > msg.length) {
        throw const NoiseException('noise: truncated message');
      }
      final out = Uint8List.fromList(msg.sublist(off, off + n));
      off += n;
      return out;
    }

    for (final t in pattern[msgIndex]) {
      switch (t) {
        case _Tok.e:
          final raw = take(noiseDhLen);
          NoiseKeypair.checkPublicKey(raw);
          re = raw.toList();
          _symm.mixHash(raw);
        case _Tok.s:
          final n = _symm.cs.hasKey ? noiseDhLen + 16 : noiseDhLen;
          final raw = take(n);
          final pt = _symm.decryptAndHash(raw);
          if (pt.length != noiseDhLen) {
            throw const NoiseException('noise: authentication failed');
          }
          NoiseKeypair.checkPublicKey(pt);
          rs = pt.toList();
        case _Tok.ee:
        case _Tok.es:
        case _Tok.se:
        case _Tok.ss:
          late Uint8List dhOut;
          switch (t) {
            case _Tok.ee:
              dhOut = await _dh(e, re);
            case _Tok.es:
              dhOut = initiator
                  ? await _dh(e, rs)
                  : await _dh(localStatic, re);
            case _Tok.se:
              dhOut = initiator
                  ? await _dh(localStatic, re)
                  : await _dh(e, rs);
            case _Tok.ss:
              if (localStatic == null || rs == null) {
                throw const NoiseException('noise: missing dh key');
              }
              dhOut = await noiseDh(localStatic!, rs!);
            case _Tok.e:
            case _Tok.s:
              throw StateError('unreachable');
          }
          _symm.mixKey(dhOut);
      }
    }
    final pt = _symm.decryptAndHash(msg.sublist(off));
    msgIndex++;
    if (msgIndex >= pattern.length) complete = true;
    return pt;
  }

  bool get isComplete => complete;

  /// Derives the transport pair once complete. The first state encrypts
  /// initiator→responder traffic (matches Go `Split`).
  (NoiseCipherState, NoiseCipherState) split() {
    if (!complete) throw const NoiseException('noise: handshake incomplete');
    final (c1, c2) = _symm.split();
    if (initiator) return (c1, c2);
    return (c2, c1);
  }
}

/// Transport framing (mirrors Go `encodeFrame`/`decodeFrame` + AD binding).
String noiseEncodeFrame(List<int> raw) => base64.encode(raw);

Uint8List noiseDecodeFrame(String frame) {
  try {
    return Uint8List.fromList(base64.decode(frame.trim()));
  } catch (_) {
    throw const NoiseException('noise: bad frame encoding');
  }
}

/// Encrypted NMP session after the handshake. Wire form is base64
/// ciphertext per line, valid over every line-delimited/UTF-8 bearer.
class NoiseSession {
  NoiseSession({required this.send, required this.recv});

  final NoiseCipherState send;
  final NoiseCipherState recv;

  String wrap(List<int> payload) {
    final ct = send.encryptWithAd(noiseAD, payload);
    return noiseEncodeFrame(ct);
  }

  Uint8List unwrap(String frame) {
    final ct = noiseDecodeFrame(frame);
    try {
      return recv.decryptWithAd(noiseAD, ct);
    } on NoiseException catch (e) {
      throw NoiseException('noise decrypt: ${e.message}');
    }
  }
}
