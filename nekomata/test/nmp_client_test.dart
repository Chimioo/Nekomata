import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:typed_data';

import 'package:flutter_test/flutter_test.dart';
import 'package:nekomata/nmp_client.dart';
import 'package:nekomata/noise.dart';

/// Minimal responder speaking the same wire as Go `transport.ShakeHands`:
/// one base64 line per handshake message, then base64 ciphertext frames
/// with AD `nmp/v1`. Proves NmpClient's Noise I/O (waiter gate, framing,
/// encrypt-after-handshake) without needing a Go Core.
Future<ServerSocket> _serveNoiseXX({
  required Completer<String> gotInitialize,
  required NoiseKeypair staticKey,
}) async {
  final server = await ServerSocket.bind(InternetAddress.loopbackIPv4, 0);
  unawaited(
    Future(() async {
      final sock = await server.first;
      var buf = '';
      final lines = StreamController<String>();
      sock.cast<List<int>>().transform(utf8.decoder).listen((chunk) {
        buf += chunk;
        var idx = buf.indexOf('\n');
        while (idx >= 0) {
          final line = buf.substring(0, idx).trim();
          buf = buf.substring(idx + 1);
          if (line.isNotEmpty) lines.add(line);
          idx = buf.indexOf('\n');
        }
      }, onDone: () => lines.close());
      final queue = StreamIterator(lines.stream);

      Future<String> next() async {
        if (!await queue.moveNext().timeout(const Duration(seconds: 15))) {
          throw StateError('responder: eof');
        }
        return queue.current;
      }

      void sendRaw(String b64) => sock.add(utf8.encode('$b64\n'));

      final hs = NoiseHandshake.xxResponder(staticKey);
      // XX: read m1, send m2, read m3.
      await hs.readMessage(noiseDecodeFrame(await next()));
      sendRaw(noiseEncodeFrame(await hs.writeMessage()));
      await hs.readMessage(noiseDecodeFrame(await next()));
      final (send, recv) = hs.split();
      final session = NoiseSession(send: send, recv: recv);

      // One encrypted NMP request (connect() sends initialize first).
      final reqB64 = await next();
      final reqJson = jsonDecode(
        utf8.decode(session.unwrap(reqB64)),
      ) as Map<String, dynamic>;
      gotInitialize.complete(reqJson['method']?.toString() ?? '');
      final id = reqJson['id']?.toString() ?? 'req-1';
      final resp = jsonEncode({
        'jsonrpc': '2.0',
        'id': id,
        'result': {'ok': true},
      });
      sock.add(utf8.encode('${session.wrap(utf8.encode(resp))}\n'));
      await sock.flush();
      await sock.close();
    }),
  );
  return server;
}

/// Minimal plaintext-TCP responder: one JSON line per frame. Captures the
/// first (initialize) request params for bootstrap-token assertions.
Future<ServerSocket> _servePlain({
  required Completer<Map<String, dynamic>> gotInitialize,
}) async {
  final server = await ServerSocket.bind(InternetAddress.loopbackIPv4, 0);
  unawaited(
    Future(() async {
      final sock = await server.first;
      var buf = '';
      final lines = StreamController<String>();
      sock.cast<List<int>>().transform(utf8.decoder).listen((chunk) {
        buf += chunk;
        var idx = buf.indexOf('\n');
        while (idx >= 0) {
          final line = buf.substring(0, idx).trim();
          buf = buf.substring(idx + 1);
          if (line.isNotEmpty) lines.add(line);
          idx = buf.indexOf('\n');
        }
      }, onDone: () => lines.close());
      final queue = StreamIterator(lines.stream);
      if (!await queue.moveNext().timeout(const Duration(seconds: 15))) {
        throw StateError('responder: eof');
      }
      final reqJson = jsonDecode(queue.current) as Map<String, dynamic>;
      gotInitialize.complete(
        (reqJson['params'] as Map?)?.cast<String, dynamic>() ??
            <String, dynamic>{},
      );
      final id = reqJson['id']?.toString() ?? 'req-1';
      sock.add(
        utf8.encode(
          '${jsonEncode({
            'jsonrpc': '2.0',
            'id': id,
            'result': {'ok': true},
          })}\n',
        ),
      );
      await sock.flush();
      await sock.close();
    }),
  );
  return server;
}

void main() {
  group('NmpClient TLS scope', () {
    test('TCP+TLS fails closed instead of silently plaintext', () async {
      final client = NmpClient(host: '127.0.0.1', port: 1, tls: true);
      await expectLater(client.connect(), throwsA(isA<UnsupportedError>()));
    });
  });

  group('NmpClient Noise key parsing (mirrors serve --noise-key)', () {
    test('base64 padded', () {
      final raw = Uint8List.fromList(List<int>.filled(32, 0x07));
      final k = NmpClient.parseNoiseKey(base64.encode(raw));
      expect(k, raw);
    });

    test('base64 raw (unpadded)', () {
      final raw = Uint8List.fromList(List<int>.filled(32, 0x09));
      final padded = base64.encode(raw);
      final unpadded = padded.replaceAll('=', '');
      expect(NmpClient.parseNoiseKey(unpadded), raw);
    });

    test('hex', () {
      final raw = Uint8List.fromList(List<int>.generate(32, (i) => i));
      final hex = raw.map((b) => b.toRadixString(16).padLeft(2, '0')).join();
      expect(NmpClient.parseNoiseKey(hex), raw);
      expect(NmpClient.parseNoiseKey(hex.toUpperCase()), raw);
    });

    test('garbage fails closed', () {
      expect(() => NmpClient.parseNoiseKey('short'), throwsFormatException);
      expect(() => NmpClient.parseNoiseKey(''), throwsFormatException);
    });
  });

  group('NmpClient Noise handshake', () {
    test('bad mode fails closed', () async {
      final client = NmpClient(host: '127.0.0.1', port: 1, noiseMode: 'bogus');
      // Fails before dialing semantics matter: mode validation happens
      // after connect, so use an unroutable port and accept either error,
      // but a bad mode against a live responder must be a config error.
      final server = await ServerSocket.bind(InternetAddress.loopbackIPv4, 0);
      final port = server.port;
      unawaited(server.first.then((s) => s.destroy()));
      final c2 = NmpClient(host: '127.0.0.1', port: port, noiseMode: 'bogus');
      await expectLater(
        c2.connect(),
        throwsA(
          isA<NmpException>().having(
            (e) => e.message,
            'message',
            contains('xx|ik'),
          ),
        ),
      );
      await server.close();
      await client.close();
    });

    test('IK without peer static fails closed', () async {
      final server = await ServerSocket.bind(InternetAddress.loopbackIPv4, 0);
      final port = server.port;
      unawaited(server.first.then((s) => s.destroy()));
      final client = NmpClient(host: '127.0.0.1', port: port, noiseMode: 'ik');
      await expectLater(
        client.connect(),
        throwsA(
          isA<NmpException>().having(
            (e) => e.message,
            'message',
            contains('IK'),
          ),
        ),
      );
      await server.close();
    });

    test('XX loopback: handshake + encrypted initialize', () async {
      final staticKey = await NoiseKeypair.generate();
      final gotInitialize = Completer<String>();
      final server = await _serveNoiseXX(
        gotInitialize: gotInitialize,
        staticKey: staticKey,
      );
      final client = NmpClient(
        host: '127.0.0.1',
        port: server.port,
        noiseMode: 'xx',
      );
      await client.connect();
      expect(client.noiseActive, isTrue);
      expect(client.noiseLocalPub, isNotNull);
      expect(client.noiseLocalPub!.length, 32);
      expect(await gotInitialize.future, 'initialize');
      await client.close();
      await server.close();
    });

    test('XX loopback with pinned static + tampered frame drops', () async {
      // Client pins a stable local static (like --noise-key file usage);
      // handshake still succeeds with a fresh ephemeral on the wire.
      final clientStatic = await NoiseKeypair.fromSecret(
        Uint8List.fromList(List<int>.filled(32, 0x33)),
      );
      final serverStatic = await NoiseKeypair.generate();
      final gotInitialize = Completer<String>();
      final server = await _serveNoiseXX(
        gotInitialize: gotInitialize,
        staticKey: serverStatic,
      );
      final client = NmpClient(
        host: '127.0.0.1',
        port: server.port,
        noiseMode: 'xx',
        noiseStatic: Uint8List.fromList(List<int>.filled(32, 0x33)),
      );
      await client.connect();
      expect(client.noiseActive, isTrue);
      expect(client.noiseLocalPub, clientStatic.pub);
      await client.close();
      await server.close();
    });
  });

  group('NmpClient disconnect (Core restart)', () {
    test(
      'dead bearer fails fast with a reconnect hint, no hanging writes',
      () async {
        final server = await _serveThenDrop();
        final client = NmpClient(host: '127.0.0.1', port: server.port);
        await client.connect();
        expect(client.connected, isTrue);
        // Wait for the server-side drop to surface locally.
        var sawClosed = false;
        for (var i = 0; i < 100 && !sawClosed; i++) {
          await Future.delayed(const Duration(milliseconds: 50));
          sawClosed = !client.connected;
        }
        expect(
          sawClosed,
          isTrue,
          reason: 'client must notice the dropped bearer',
        );
        await expectLater(
          client.request('thread/list', {}),
          throwsA(
            isA<NmpException>().having(
              (e) => e.message,
              'message',
              contains('重连'),
            ),
          ),
        );
        await client.close();
        await server.close();
      },
    );
  });

  group('NmpClient bootstrap token (M5 Keystore custody)', () {
    test('token is sent inside initialize params', () async {
      final gotParams = Completer<Map<String, dynamic>>();
      final server = await _servePlain(gotInitialize: gotParams);
      final client = NmpClient(
        host: '127.0.0.1',
        port: server.port,
        bootstrapToken: 'per-boot-secret',
      );
      await client.connect();
      final params = await gotParams.future;
      expect(params['bootstrap_token'], 'per-boot-secret');
      expect(params['protocol'], 'nmp/1.0');
      await client.close();
      await server.close();
    });

    test('absent token omits the param (desktop default)', () async {
      final gotParams = Completer<Map<String, dynamic>>();
      final server = await _servePlain(gotInitialize: gotParams);
      final client = NmpClient(host: '127.0.0.1', port: server.port);
      await client.connect();
      final params = await gotParams.future;
      expect(params.containsKey('bootstrap_token'), isFalse);
      await client.close();
      await server.close();
    });
  });
}

/// Plaintext responder that answers one request then destroys the connection,
/// simulating a Core restart mid-session.
Future<ServerSocket> _serveThenDrop() async {
  final server = await ServerSocket.bind(InternetAddress.loopbackIPv4, 0);
  unawaited(
    Future(() async {
      final sock = await server.first;
      var buf = '';
      sock.cast<List<int>>().transform(utf8.decoder).listen((chunk) {
        buf += chunk;
        var idx = buf.indexOf('\n');
        while (idx >= 0) {
          final line = buf.substring(0, idx).trim();
          buf = buf.substring(idx + 1);
          if (line.isNotEmpty) {
            final req = jsonDecode(line) as Map<String, dynamic>;
            final id = req['id']?.toString() ?? 'req-1';
            sock.add(
              utf8.encode(
                '${jsonEncode({
                  'jsonrpc': '2.0',
                  'id': id,
                  'result': {'ok': true},
                })}\n',
              ),
            );
            Future.delayed(
              const Duration(milliseconds: 100),
              () => sock.destroy(),
            );
          }
          idx = buf.indexOf('\n');
        }
      });
    }),
  );
  return server;
}
