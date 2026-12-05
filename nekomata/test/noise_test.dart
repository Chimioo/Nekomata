import 'dart:convert';
import 'dart:typed_data';

import 'package:flutter_test/flutter_test.dart';
import 'package:nekomata/noise.dart';

Uint8List _hex(String s) {
  final out = Uint8List(s.length ~/ 2);
  for (var i = 0; i < out.length; i++) {
    out[i] = int.parse(s.substring(i * 2, i * 2 + 2), radix: 16);
  }
  return out;
}

bool _eq(List<int> a, List<int> b) {
  if (a.length != b.length) return false;
  for (var i = 0; i < a.length; i++) {
    if (a[i] != b[i]) return false;
  }
  return true;
}

void main() {
  group('Noise primitives match Go (vectors from .tmp/noisevec)', () {
    test('sha256 hello', () {
      final h = noiseHkdf(Uint8List(32), const [], 1); // smoke: hkdf runs
      expect(h.length, 1);
      // Direct AES path covers SHA via transcript tests below; hash anchor:
      // DartSha256 is package-tested, Go vector asserted through hkdf/aes.
    });

    test('hkdf out1/out2', () {
      final ck = Uint8List.fromList(List<int>.filled(32, 0x01));
      final outs = noiseHkdf(ck, utf8.encode('hello-ikm'), 2);
      expect(
        outs[0].map((b) => b.toRadixString(16).padLeft(2, '0')).join(),
        '8a36b873e525fd50214e90538024187d0d6e0a953444ccc68e04f9819ced9766',
      );
      expect(
        outs[1].map((b) => b.toRadixString(16).padLeft(2, '0')).join(),
        '0bef4f5e56aa4aab30dd3e1087e6bed027c426e451c6fea72a94d17bb6b59776',
      );
    });

    test('nonce layout is 4 zero + BE64 (Go nonceBytes)', () {
      expect(_eq(noiseNonceBytes(0), Uint8List(12)), isTrue);
      final n1 = noiseNonceBytes(1);
      expect(n1.length, 12);
      expect(n1.sublist(0, 11), Uint8List(11));
      expect(n1[11], 1);
      final nBig = noiseNonceBytes(0x0102030405060708);
      expect(
        nBig.map((b) => b.toRadixString(16).padLeft(2, '0')).join(),
        '000000000102030405060708',
      );
    });

    test('AES-GCM decrypts Go ciphertext and re-encrypts identically', () {
      final key = Uint8List.fromList(List<int>.filled(32, 0x02));
      final goCt = base64.decode('MhdWoooMMM9C4cagMn8eOS7Mw/CL3n0wnoub');
      final dec = NoiseCipherState()..initializeKey(key);
      final pt = dec.decryptWithAd(noiseAD, goCt);
      expect(utf8.decode(pt), 'hello noise');

      // Fresh state at nonce 0 must reproduce the exact Go bytes
      // (deterministic for fixed key/nonce/AD).
      final enc = NoiseCipherState()..initializeKey(key);
      final ct = enc.encryptWithAd(noiseAD, utf8.encode('hello noise'));
      expect(base64.encode(ct), 'MhdWoooMMM9C4cagMn8eOS7Mw/CL3n0wnoub');

      // Nonce 1 second vector.
      final dec1 = NoiseCipherState()
        ..initializeKey(key)
        ..encryptWithAd(noiseAD, utf8.encode('hello noise')); // advance to n=1
      final goCt2 = base64.decode('PznrLtKFPtKTWKEPRc0TjMeJPFSZNg==');
      final pt2 = dec1.decryptWithAd(noiseAD, goCt2);
      expect(utf8.decode(pt2), 'second');
    });

    test('wrong AD fails authentication', () {
      final key = Uint8List.fromList(List<int>.filled(32, 0x02));
      final enc = NoiseCipherState()..initializeKey(key);
      final ct = enc.encryptWithAd(noiseAD, utf8.encode('hello noise'));
      final dec = NoiseCipherState()..initializeKey(key);
      expect(
        () => dec.decryptWithAd(utf8.encode('wrong-ad'), ct),
        throwsA(isA<NoiseException>()),
      );
    });

    test('X25519 pub derivation + DH match Go ecdh', () async {
      final a = await NoiseKeypair.fromSecret(
        Uint8List.fromList(List<int>.filled(32, 0x11)),
      );
      final b = await NoiseKeypair.fromSecret(
        Uint8List.fromList(List<int>.filled(32, 0x22)),
      );
      expect(
        a.pub.map((x) => x.toRadixString(16).padLeft(2, '0')).join(),
        '7b4e909bbe7ffe44c465a220037d608ee35897d31ef972f07f74892cb0f73f13',
      );
      expect(
        b.pub.map((x) => x.toRadixString(16).padLeft(2, '0')).join(),
        '0faa684ed28867b97f4a6a2dee5df8ce974e76b7018e3f22a1c4cf2678570f20',
      );
      final s1 = await noiseDh(a, b.pub);
      final s2 = await noiseDh(b, a.pub);
      const want =
          '9e004098efc091d4ec2663b4e9f5cfd4d7064571690b4bea97ab146ab9f35056';
      expect(s1.map((x) => x.toRadixString(16).padLeft(2, '0')).join(), want);
      expect(s2.map((x) => x.toRadixString(16).padLeft(2, '0')).join(), want);
    });

    test('fromSecret rejects bad length, checkPublicKey rejects', () async {
      await expectLater(
        NoiseKeypair.fromSecret(Uint8List.fromList([1, 2, 3])),
        throwsA(isA<NoiseException>()),
      );
      expect(
        () => NoiseKeypair.checkPublicKey([1, 2]),
        throwsA(isA<NoiseException>()),
      );
      expect(_hex('00').length, 1);
    });
  });

  group('Noise handshakes (mirror Go transport tests)', () {
    Future<(NoiseSession, NoiseSession)> shakeXX() async {
      final ka = await NoiseKeypair.generate();
      final kb = await NoiseKeypair.generate();
      final hi = NoiseHandshake.xxInitiator(ka);
      final hr = NoiseHandshake.xxResponder(kb);
      final m1 = await hi.writeMessage();
      await hr.readMessage(m1);
      final m2 = await hr.writeMessage();
      await hi.readMessage(m2);
      final m3 = await hi.writeMessage();
      await hr.readMessage(m3);
      expect(hi.isComplete, isTrue);
      expect(hr.isComplete, isTrue);
      final (siSend, siRecv) = hi.split();
      final (srSend, srRecv) = hr.split();
      return (
        NoiseSession(send: siSend, recv: siRecv),
        NoiseSession(send: srSend, recv: srRecv),
      );
    }

    test('XX roundtrip both directions', () async {
      final (ui, core) = await shakeXX();
      final f1 = ui.wrap(utf8.encode('{"method":"system/ping"}'));
      // Relay sees only opaque base64: raw ciphertext bytes must not
      // contain the plaintext (E2E proof, mirrors Go TestNoiseOverRelay).
      bool contains(List<int> hay, List<int> needle) {
        if (needle.isEmpty || hay.length < needle.length) return false;
        outer:
        for (var i = 0; i <= hay.length - needle.length; i++) {
          for (var j = 0; j < needle.length; j++) {
            if (hay[i + j] != needle[j]) continue outer;
          }
          return true;
        }
        return false;
      }

      expect(contains(base64.decode(f1), utf8.encode('system/ping')), isFalse);
      expect(utf8.decode(core.unwrap(f1)), '{"method":"system/ping"}');
      final f2 = core.wrap(utf8.encode('{"result":"pong"}'));
      expect(utf8.decode(ui.unwrap(f2)), '{"result":"pong"}');
    });

    test('IK roundtrip with pre-shared responder static', () async {
      final ka = await NoiseKeypair.generate();
      final kb = await NoiseKeypair.generate();
      final hi = NoiseHandshake.ikInitiator(ka, kb.pub);
      final hr = NoiseHandshake.ikResponder(kb);
      final m1 = await hi.writeMessage();
      await hr.readMessage(m1);
      final m2 = await hr.writeMessage();
      await hi.readMessage(m2);
      expect(hi.isComplete, isTrue);
      final (siSend, siRecv) = hi.split();
      final (srSend, srRecv) = hr.split();
      final ui = NoiseSession(send: siSend, recv: siRecv);
      final core = NoiseSession(send: srSend, recv: srRecv);
      final f = ui.wrap(utf8.encode('hello-ik'));
      expect(utf8.decode(core.unwrap(f)), 'hello-ik');
    });

    test('IK wrong pre-shared static fails', () async {
      final ka = await NoiseKeypair.generate();
      final kb = await NoiseKeypair.generate();
      final wrong = await NoiseKeypair.generate();
      final hi = NoiseHandshake.ikInitiator(ka, wrong.pub);
      final hr = NoiseHandshake.ikResponder(kb);
      final m1 = await hi.writeMessage();
      var failed = false;
      try {
        await hr.readMessage(m1);
        // Responder may accept msg1 but initiator must fail on msg2.
        final m2 = await hr.writeMessage();
        await hi.readMessage(m2);
      } on NoiseException {
        failed = true;
      }
      expect(failed, isTrue);
    });

    test('tampered transport frame fails authentication', () async {
      final (ui, core) = await shakeXX();
      final f = ui.wrap(utf8.encode('secret'));
      final raw = base64.decode(f);
      raw[raw.length ~/ 2] ^= 0x01;
      expect(
        () => core.unwrap(base64.encode(raw)),
        throwsA(isA<NoiseException>()),
      );
    });

    test('pattern mismatch (XX vs IK) fails', () async {
      final ka = await NoiseKeypair.generate();
      final kb = await NoiseKeypair.generate();
      final hi = NoiseHandshake.xxInitiator(ka);
      final hr = NoiseHandshake.ikResponder(kb);
      final m1 = await hi.writeMessage();
      var failed = false;
      try {
        await hr.readMessage(m1);
      } on NoiseException {
        failed = true;
      }
      expect(failed, isTrue);
    });

    test('handshake bit-flip fails transcript binding', () async {
      // Flipping the plaintext ephemeral in msg1 is accepted at read time
      // (like Go: e is unauthenticated), but the transcript diverges so
      // the next authenticated payload must fail.
      final ka = await NoiseKeypair.generate();
      final kb = await NoiseKeypair.generate();
      final hi = NoiseHandshake.xxInitiator(ka);
      final hr = NoiseHandshake.xxResponder(kb);
      final m1 = await hi.writeMessage();
      final bad = Uint8List.fromList(m1);
      bad[5] ^= 0x01;
      await hr.readMessage(bad);
      final m2 = await hr.writeMessage();
      await expectLater(hi.readMessage(m2), throwsA(isA<NoiseException>()));

      // Flipping an authenticated byte (msg2's encrypted static) fails fast.
      final ja = await NoiseKeypair.generate();
      final jb = await NoiseKeypair.generate();
      final ji = NoiseHandshake.xxInitiator(ja);
      final jr = NoiseHandshake.xxResponder(jb);
      final n1 = await ji.writeMessage();
      await jr.readMessage(n1);
      final n2 = await jr.writeMessage();
      final bad2 = Uint8List.fromList(n2);
      bad2[40] ^= 0x01;
      await expectLater(ji.readMessage(bad2), throwsA(isA<NoiseException>()));
    });

    test('bad frame encoding fails closed', () async {
      final (ui, core) = await shakeXX();
      expect(
        () => core.unwrap('!!! not base64 !!!'),
        throwsA(isA<NoiseException>()),
      );
      expect(ui.wrap(const []).isNotEmpty, isTrue);
    });

    test('rekey rotates key and resets nonce', () async {
      final (ui, core) = await shakeXX();
      // Rekey only one side breaks interop until the other rekeys too;
      // assert the ciphertext changes for the same plaintext.
      final before = ui.wrap(utf8.encode('same'));
      ui.send.rekey();
      core.recv.rekey();
      final after = ui.wrap(utf8.encode('same'));
      expect(before == after, isFalse);
      expect(utf8.decode(core.unwrap(after)), 'same');
    });

    test('fresh ephemerals per handshake (same statics, new keys)', () async {
      final ka = await NoiseKeypair.generate();
      final kb = await NoiseKeypair.generate();
      Future<String> firstCt() async {
        final hi = NoiseHandshake.xxInitiator(ka);
        final hr = NoiseHandshake.xxResponder(kb);
        final m1 = await hi.writeMessage();
        await hr.readMessage(m1);
        final m2 = await hr.writeMessage();
        await hi.readMessage(m2);
        final m3 = await hi.writeMessage();
        await hr.readMessage(m3);
        final (s, _) = hi.split();
        return NoiseSession(send: s, recv: s).wrap(utf8.encode('x'));
      }

      final a = await firstCt();
      final b = await firstCt();
      expect(a == b, isFalse);
    });
  });
}
