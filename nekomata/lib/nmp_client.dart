import 'dart:async';
import 'dart:convert';
import 'dart:io';

/// One NMP JSON-RPC client (TCP line framing or WebSocket text messages).
/// The UI only speaks NMP: it never imports Core packages (Plan 01/16).
///
/// [NmpClientBase] is the seam ChatPage/ThreadsPage program against so widget
/// tests can inject scripted fakes; [NmpClient] is the real transport.
abstract class NmpClientBase {
  Future<Map<String, dynamic>> request(String method, [Map<String, dynamic> params = const {}]);
  Stream<Map<String, dynamic>> get events;
  Future<void> close();
}

class NmpClient implements NmpClientBase {
  NmpClient({required this.host, required this.port, this.useWebSocket = false, this.tls = false});

  final String host;
  final int port;
  final bool useWebSocket;
  final bool tls;

  Socket? _socket;
  WebSocket? _ws;
  StreamSubscription? _sub;
  String _partial = '';
  int _seq = 0;
  final Map<String, Completer<Map<String, dynamic>>> _pending = {};
  final StreamController<Map<String, dynamic>> _events =
      StreamController<Map<String, dynamic>>.broadcast();
  final StreamController<String> _status = StreamController<String>.broadcast();

  @override
  Stream<Map<String, dynamic>> get events => _events.stream;
  Stream<String> get status => _status.stream;
  bool get connected => _socket != null || _ws != null;

  String get httpScheme => tls ? 'https' : 'http';
  String get wsScheme => tls ? 'wss' : 'ws';

  Future<void> connect() async {
    if (tls && !useWebSocket) {
      // No SecureSocket path: failing closed beats silently sending
      // plaintext. Use wss:// (WebSocket) or Noise E2E instead.
      throw UnsupportedError(
          'TCP+TLS is not supported: use WebSocket wss:// or Noise E2E instead');
    }
    if (useWebSocket) {
      final ws = await WebSocket.connect('$wsScheme://$host:$port/nmp');
      _ws = ws;
      _sub = ws.listen((data) => _onData(data.toString()), onDone: _onClosed, onError: (e) {
        _status.add('error: $e');
      });
    } else {
      final socket = await Socket.connect(host, port, timeout: const Duration(seconds: 8));
      _socket = socket;
      _sub = socket
          .cast<List<int>>()
          .transform(utf8.decoder)
          .listen(_onData, onDone: _onClosed, onError: (e) => _status.add('error: $e'));
    }
    _status.add('connected');
    await request('initialize', {
      'protocol': 'nmp/1.0',
      'client': {'name': 'nekomata-flutter', 'version': '0.3.0', 'platform': Platform.operatingSystem},
      'capabilities': {'mcpApps': true, 'images': true, 'notifications': true},
    });
    _status.add('ready');
  }

  void _onData(String chunk) {
    _partial += chunk;
    var idx = _partial.indexOf('\n');
    while (idx >= 0) {
      final line = _partial.substring(0, idx).trim();
      _partial = _partial.substring(idx + 1);
      if (line.isNotEmpty) _onLine(line);
      idx = _partial.indexOf('\n');
    }
  }

  void _onLine(String line) {
    Map<String, dynamic> msg;
    try {
      msg = jsonDecode(line) as Map<String, dynamic>;
    } catch (_) {
      return;
    }
    final id = msg['id'];
    if (id is String && id.isNotEmpty && _pending.containsKey(id)) {
      final completer = _pending.remove(id)!;
      final err = msg['error'];
      if (err is Map) {
        completer.completeError(NmpException(
          (err['code'] as num?)?.toInt() ?? -32000,
          err['message']?.toString() ?? 'error',
          (err['data'] as Map?)?['kind']?.toString() ?? 'internal',
        ));
      } else {
        completer.complete((msg['result'] as Map?)?.cast<String, dynamic>() ?? <String, dynamic>{});
      }
      return;
    }
    final method = msg['method']?.toString();
    if (method != null) {
      final params = (msg['params'] as Map?)?.cast<String, dynamic>() ?? <String, dynamic>{};
      params['__method'] = method;
      _events.add(params);
    }
  }

  void _onClosed() {
    _status.add('closed');
    for (final c in _pending.values) {
      if (!c.isCompleted) c.completeError(const NmpException(-32000, 'connection closed', 'network'));
    }
    _pending.clear();
  }

  void _send(Map<String, dynamic> frame) {
    final data = '${jsonEncode(frame)}\n';
    if (_ws != null) {
      _ws!.add(data);
    } else {
      _socket?.add(utf8.encode(data));
    }
  }

  @override
  Future<Map<String, dynamic>> request(String method, [Map<String, dynamic> params = const {}]) async {
    final id = 'req-${++_seq}';
    final completer = Completer<Map<String, dynamic>>();
    _pending[id] = completer;
    _send({'jsonrpc': '2.0', 'id': id, 'method': method, 'params': params});
    return completer.future.timeout(const Duration(seconds: 60), onTimeout: () {
      _pending.remove(id);
      throw const NmpException(-32000, 'request timeout', 'network');
    });
  }

  @override
  Future<void> close() async {
    await _sub?.cancel();
    await _ws?.close();
    _socket?.destroy();
    _socket = null;
    _ws = null;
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
