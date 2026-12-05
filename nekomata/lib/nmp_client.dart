import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'noise.dart';

/// One NMP JSON-RPC client (TCP line framing or WebSocket text messages).
/// The UI only speaks NMP: it never imports Core packages (Plan 01/16).
///
/// [NmpClientBase] is the seam ChatPage/ThreadsPage program against so widget
/// tests can inject scripted fakes; [NmpClient] is the real transport.
abstract class NmpClientBase {
  Future<Map<String, dynamic>> request(
    String method, [
    Map<String, dynamic> params = const {},
  ]);
  Stream<Map<String, dynamic>> get events;
  Future<void> close();
}

class NmpClient implements NmpClientBase {
  NmpClient({
    required this.host,
    required this.port,
    this.useWebSocket = false,
    this.tls = false,
    this.noiseMode,
    this.noiseStatic,
    this.noisePeerStatic,
    this.bootstrapToken,
  });

  final String host;
  final int port;
  final bool useWebSocket;
  final bool tls;

  /// Noise E2E (Plan M6, mirrors `serve --noise xx|ik`): null disables,
  /// otherwise 'xx' or 'ik' (case-insensitive). The UI is always the
  /// initiator; the Core serves the matching responder role.
  final String? noiseMode;

  /// Local 32-byte static seed. Null generates an ephemeral static per
  /// connection (like serve without --noise-key). IK deployments should
  /// persist this the same way the Core persists --noise-key.
  final Uint8List? noiseStatic;

  /// Responder 32-byte static public key for IK (QR-preset noise_pub).
  final Uint8List? noisePeerStatic;

  /// Per-boot loopback UI token (M5 Keystore custody, mirrors serve
  /// --bootstrap-token). When non-empty it is sent once, inside the
  /// `initialize` params; the Core holds it in memory only and never
  /// logs it. Null/empty disables (desktop default).
  final String? bootstrapToken;

  Socket? _socket;
  WebSocket? _ws;
  StreamSubscription? _sub;
  String _partial = '';
  int _seq = 0;
  NoiseSession? _noise;
  NoiseKeypair? _noiseLocal;
  Completer<String>? _hsWaiter;
  final Map<String, Completer<Map<String, dynamic>>> _pending = {};
  final StreamController<Map<String, dynamic>> _events =
      StreamController<Map<String, dynamic>>.broadcast();
  final StreamController<String> _status = StreamController<String>.broadcast();

  @override
  Stream<Map<String, dynamic>> get events => _events.stream;
  Stream<String> get status => _status.stream;
  bool get connected => _socket != null || _ws != null;
  bool get noiseActive => _noise != null;

  /// Local static public key (32 bytes) once the handshake ran, for
  /// pinning/QR display. Null before connect or when Noise is off.
  Uint8List? get noiseLocalPub =>
      _noiseLocal == null ? null : Uint8List.fromList(_noiseLocal!.pub);

  /// Parses a 32-byte static key in the same layouts as serve --noise-key:
  /// 32 raw bytes, base64 (padded or raw) or hex text.
  static Uint8List parseNoiseKey(String input) {
    final s = input.trim().replaceAll(RegExp(r'\s+'), '');
    if (s.isEmpty) throw const FormatException('empty noise key');
    if (RegExp(r'^[0-9a-fA-F]{64}$').hasMatch(s)) {
      final out = Uint8List(32);
      for (var i = 0; i < 32; i++) {
        out[i] = int.parse(s.substring(i * 2, i * 2 + 2), radix: 16);
      }
      return out;
    }
    for (final candidate in [s, _padBase64(s)]) {
      try {
        final b = base64.decode(candidate);
        if (b.length == 32) return Uint8List.fromList(b);
      } catch (_) {
        // Try the next layout.
      }
    }
    final raw = Uint8List.fromList(utf8.encode(input.trim()));
    if (raw.length == 32) return raw;
    throw const FormatException('want 32 raw bytes, base64 or hex');
  }

  static String _padBase64(String s) {
    var t = s;
    while (t.length % 4 != 0) {
      t += '=';
    }
    return t;
  }

  String get httpScheme => tls ? 'https' : 'http';
  String get wsScheme => tls ? 'wss' : 'ws';

  Future<void> connect() async {
    if (tls && !useWebSocket) {
      // No SecureSocket path: failing closed beats silently sending
      // plaintext. Use wss:// (WebSocket) or Noise E2E instead.
      throw UnsupportedError(
        'TCP+TLS is not supported: use WebSocket wss:// or Noise E2E instead',
      );
    }
    if (useWebSocket) {
      final ws = await WebSocket.connect('$wsScheme://$host:$port/nmp');
      _ws = ws;
      _sub = ws.listen(
        _onWsData,
        onDone: _onClosed,
        onError: (e) {
          _handleDisconnect(e);
        },
      );
    } else {
      final socket = await Socket.connect(
        host,
        port,
        timeout: const Duration(seconds: 8),
      );
      _socket = socket;
      _sub = socket
          .cast<List<int>>()
          .transform(utf8.decoder)
          .listen(
            _onData,
            onDone: _onClosed,
            onError: (e) => _handleDisconnect(e),
          );
    }
    _status.add('connected');
    if (noiseMode != null && noiseMode!.trim().isNotEmpty) {
      await _doNoiseHandshake();
    }
    await request('initialize', {
      'protocol': 'nmp/1.0',
      'client': {
        'name': 'nekomata-flutter',
        'version': '0.3.0',
        'platform': Platform.operatingSystem,
      },
      'capabilities': {'mcpApps': true, 'images': true, 'notifications': true},
      if (bootstrapToken != null && bootstrapToken!.isNotEmpty)
        'bootstrap_token': bootstrapToken!,
    });
    _status.add('ready');
  }

  /// WS is message-oriented: Go `WSConn` sends one text message per frame
  /// with no line delimiter (unlike TCP's `\n`). Each message is one frame;
  /// embedded newlines are tolerated by splitting.
  void _onWsData(dynamic data) {
    final chunk = data.toString();
    for (final part in chunk.split('\n')) {
      final line = part.trim();
      if (line.isEmpty) continue;
      final waiter = _hsWaiter;
      if (waiter != null && !waiter.isCompleted) {
        _hsWaiter = null;
        waiter.complete(line);
      } else {
        _onLine(line);
      }
    }
  }

  void _onData(String chunk) {
    _partial += chunk;
    var idx = _partial.indexOf('\n');
    while (idx >= 0) {
      final line = _partial.substring(0, idx).trim();
      _partial = _partial.substring(idx + 1);
      if (line.isNotEmpty) {
        final waiter = _hsWaiter;
        if (waiter != null && !waiter.isCompleted) {
          _hsWaiter = null;
          waiter.complete(line);
        } else {
          _onLine(line);
        }
      }
      idx = _partial.indexOf('\n');
    }
  }

  void _onLine(String line) {
    var text = line;
    if (_noise != null) {
      try {
        text = utf8.decode(_noise!.unwrap(line));
      } catch (_) {
        _status.add('noise decrypt failed');
        return;
      }
    }
    Map<String, dynamic> msg;
    try {
      msg = jsonDecode(text) as Map<String, dynamic>;
    } catch (_) {
      return;
    }
    final id = msg['id'];
    if (id is String && id.isNotEmpty && _pending.containsKey(id)) {
      final completer = _pending.remove(id)!;
      final err = msg['error'];
      if (err is Map) {
        completer.completeError(
          NmpException(
            (err['code'] as num?)?.toInt() ?? -32000,
            err['message']?.toString() ?? 'error',
            (err['data'] as Map?)?['kind']?.toString() ?? 'internal',
          ),
        );
      } else {
        completer.complete(
          (msg['result'] as Map?)?.cast<String, dynamic>() ??
              <String, dynamic>{},
        );
      }
      return;
    }
    final method = msg['method']?.toString();
    if (method != null) {
      final params =
          (msg['params'] as Map?)?.cast<String, dynamic>() ??
          <String, dynamic>{};
      params['__method'] = method;
      _events.add(params);
    }
  }

  void _onClosed() {
    _handleDisconnect(null);
  }

  /// Tears down a dead bearer: subscription, socket, pending requests.
  /// Without nulling the socket, `connected` stays true and later writes
  /// hit a dead connection (errno 10054 after a Core restart), surfacing
  /// as an uncatchable zone error that kills the app.
  void _handleDisconnect(Object? cause) {
    _status.add(cause == null ? 'closed' : 'error: $cause');
    _sub?.cancel();
    _sub = null;
    try {
      _socket?.destroy();
    } catch (_) {}
    _socket = null;
    if (_ws != null) {
      try {
        _ws!.close();
      } catch (_) {}
    }
    _ws = null;
    _noise = null;
    final waiter = _hsWaiter;
    _hsWaiter = null;
    if (waiter != null && !waiter.isCompleted) {
      waiter.completeError(
        const NmpException(-32000, 'connection closed', 'network'),
      );
    }
    for (final c in _pending.values) {
      if (!c.isCompleted) {
        c.completeError(
          const NmpException(-32000, 'connection closed', 'network'),
        );
      }
    }
    _pending.clear();
  }

  void _send(Map<String, dynamic> frame) {
    if (!connected) {
      throw const NmpException(-32000, 'connection closed, 请返回重连', 'network');
    }
    final json = jsonEncode(frame);
    try {
      if (_ws != null) {
        // WS message-oriented: one text message per frame, no delimiter.
        _ws!.add(_noise != null ? _noise!.wrap(utf8.encode(json)) : json);
      } else {
        final String data;
        if (_noise != null) {
          data = '${_noise!.wrap(utf8.encode(json))}\n';
        } else {
          data = '$json\n';
        }
        _socket?.add(utf8.encode(data));
      }
    } catch (e) {
      _handleDisconnect(e);
      throw const NmpException(-32000, 'connection lost, 请返回重连', 'network');
    }
  }

  void _sendRaw(String base64Line) {
    if (_ws != null) {
      _ws!.add(base64Line);
    } else {
      _socket?.add(utf8.encode('$base64Line\n'));
    }
  }

  Future<String> _waitHsLine() {
    if (_hsWaiter != null && !_hsWaiter!.isCompleted) {
      throw const NmpException(-32000, 'noise handshake overlap', 'network');
    }
    final c = Completer<String>();
    _hsWaiter = c;
    return c.future.timeout(
      const Duration(seconds: 15),
      onTimeout: () {
        if (identical(_hsWaiter, c)) _hsWaiter = null;
        throw const NmpException(-32000, 'noise handshake timeout', 'network');
      },
    );
  }

  /// Runs the initiator side of the Noise handshake before any NMP frame.
  /// Wire form matches Go `transport.ShakeHands`: one base64 line per
  /// handshake message over the same bearer (TCP line / WS text).
  Future<void> _doNoiseHandshake() async {
    final mode = noiseMode!.trim().toLowerCase();
    if (mode != 'xx' && mode != 'ik') {
      throw NmpException(-32000, 'noise must be xx|ik, got "$mode"', 'config');
    }
    if (noiseStatic != null && noiseStatic!.length != 32) {
      throw const NmpException(
        -32000,
        'noise static must be 32 bytes',
        'config',
      );
    }
    final local = noiseStatic != null
        ? await NoiseKeypair.fromSecret(noiseStatic!)
        : await NoiseKeypair.generate();
    final NoiseHandshake hs;
    if (mode == 'xx') {
      hs = NoiseHandshake.xxInitiator(local);
    } else {
      if (noisePeerStatic == null || noisePeerStatic!.length != 32) {
        throw const NmpException(
          -32000,
          'IK needs the responder 32-byte static',
          'config',
        );
      }
      hs = NoiseHandshake.ikInitiator(local, noisePeerStatic!);
    }
    var myTurn = true;
    while (!hs.isComplete) {
      if (myTurn) {
        final msg = await hs.writeMessage();
        _sendRaw(noiseEncodeFrame(msg));
        myTurn = false;
      } else {
        final line = await _waitHsLine();
        late Uint8List raw;
        try {
          raw = noiseDecodeFrame(line);
        } catch (_) {
          throw const NmpException(
            -32000,
            'noise handshake frame encoding',
            'network',
          );
        }
        try {
          await hs.readMessage(raw);
        } on NoiseException catch (e) {
          throw NmpException(
            -32000,
            'noise handshake failed: ${e.message}',
            'network',
          );
        }
        myTurn = true;
      }
    }
    final (send, recv) = hs.split();
    _noiseLocal = local;
    _noise = NoiseSession(send: send, recv: recv);
    _status.add('noise $mode established');
  }

  @override
  Future<Map<String, dynamic>> request(
    String method, [
    Map<String, dynamic> params = const {},
  ]) async {
    if (!connected) {
      throw const NmpException(-32000, 'connection closed, 请返回重连', 'network');
    }
    final id = 'req-${++_seq}';
    final completer = Completer<Map<String, dynamic>>();
    _pending[id] = completer;
    try {
      _send({'jsonrpc': '2.0', 'id': id, 'method': method, 'params': params});
    } catch (e) {
      _pending.remove(id);
      rethrow;
    }
    return completer.future.timeout(
      const Duration(seconds: 60),
      onTimeout: () {
        _pending.remove(id);
        throw const NmpException(-32000, 'request timeout', 'network');
      },
    );
  }

  @override
  Future<void> close() async {
    final waiter = _hsWaiter;
    _hsWaiter = null;
    if (waiter != null && !waiter.isCompleted) {
      waiter.completeError(
        const NmpException(-32000, 'connection closed', 'network'),
      );
    }
    await _sub?.cancel();
    await _ws?.close();
    _socket?.destroy();
    _socket = null;
    _ws = null;
    _noise = null;
    _status.add('closed');
  }
}

class NmpException implements Exception {
  const NmpException(this.code, this.message, this.kind);
  final int code;
  final String message;
  final String kind;
  @override
  String toString() => 'NMP $code ($kind): $message';
}
