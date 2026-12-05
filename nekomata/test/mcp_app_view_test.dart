import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:webview_flutter/webview_flutter.dart';
import 'package:nekomata/app_sandbox.dart';
import 'package:nekomata/mcp_app_view.dart';
import 'package:nekomata/nmp_client.dart';

class FakeNmpClient implements NmpClientBase {
  FakeNmpClient({this.handler});
  Map<String, dynamic> Function(String method, Map<String, dynamic> params)?
  handler;
  final List<Map<String, dynamic>> requests = [];
  final StreamController<Map<String, dynamic>> _events =
      StreamController<Map<String, dynamic>>.broadcast();

  @override
  Stream<Map<String, dynamic>> get events => _events.stream;

  @override
  Future<Map<String, dynamic>> request(
    String method, [
    Map<String, dynamic> params = const {},
  ]) async {
    requests.add({'method': method, 'params': params});
    if (handler != null) return handler!(method, params);
    return <String, dynamic>{};
  }

  @override
  Future<void> close() async {}
}

AppAdvert advertFor(String body) {
  final bytes = utf8.encode(body);
  return AppAdvert(
    server: 'docs',
    uri: 'ui://guide',
    mime: 'text/html',
    sha256: sha256Hex(body),
    size: bytes.length,
    csp: "default-src 'none'",
  );
}

class FakeMcpWebController implements McpWebController {
  String? loadedHtml;
  bool initialized = false;
  final List<String> scripts = [];

  @override
  Future<void> initialize(
    Future<void> Function(JavaScriptMessage msg) onMessage,
  ) async {
    initialized = true;
  }

  @override
  Future<void> loadHtmlString(String html) async {
    loadedHtml = html;
  }

  @override
  Future<void> runJavaScript(String js) async {
    scripts.add(js);
  }
}

void main() {
  group('sha256Hex', () {
    test('empty string matches well-known vector', () {
      expect(
        sha256Hex(''),
        'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
      );
    });
  });

  group('verifyAppBody', () {
    test('valid body passes through', () {
      const body = '<h1>hi</h1>';
      expect(verifyAppBody(advertFor(body), body), body);
    });

    test('sha mismatch fails closed', () {
      const body = '<h1>hi</h1>';
      final bad = AppAdvert(
        server: 'docs',
        uri: 'ui://guide',
        mime: 'text/html',
        sha256: sha256Hex('something else'),
        size: utf8.encode(body).length,
        csp: "default-src 'none'",
      );
      expect(
        () => verifyAppBody(bad, body),
        throwsA(isA<AppVerifyException>()),
      );
    });

    test('size mismatch fails closed', () {
      const body = '<h1>hi</h1>';
      final a = advertFor(body);
      final bad = AppAdvert(
        server: a.server,
        uri: a.uri,
        mime: a.mime,
        sha256: a.sha256,
        size: a.size + 1,
        csp: a.csp,
      );
      expect(
        () => verifyAppBody(bad, body),
        throwsA(isA<AppVerifyException>()),
      );
    });

    test('oversize body fails closed', () {
      final a = AppAdvert(
        server: 'docs',
        uri: 'ui://big',
        mime: 'text/html',
        sha256: sha256Hex('x'),
        size: maxAppStageBytes + 1,
        csp: "default-src 'none'",
      );
      expect(() => verifyAppBody(a, 'x'), throwsA(isA<AppVerifyException>()));
    });
  });

  group('fetchAndVerifyAppBody', () {
    test('fetches resource_read and verifies', () async {
      const body = '<p>app</p>';
      final client = FakeNmpClient(
        handler: (m, p) => {'text': m == 'mcp/resource_read' ? body : ''},
      );
      final text = await fetchAndVerifyAppBody(client, advertFor(body));
      expect(text, body);
      expect(client.requests.first['method'], 'mcp/resource_read');
      expect((client.requests.first['params'] as Map)['server'], 'docs');
      expect((client.requests.first['params'] as Map)['uri'], 'ui://guide');
    });

    test('tampered body fails closed', () async {
      const body = '<p>app</p>';
      final client = FakeNmpClient(handler: (m, p) => {'text': '<p>evil</p>'});
      await expectLater(
        fetchAndVerifyAppBody(client, advertFor(body)),
        throwsA(isA<AppVerifyException>()),
      );
    });

    test('missing text fails closed', () async {
      const body = '<p>app</p>';
      final client = FakeNmpClient(handler: (m, p) => <String, dynamic>{});
      await expectLater(
        fetchAndVerifyAppBody(client, advertFor(body)),
        throwsA(isA<AppVerifyException>()),
      );
    });

    test('request error fails closed', () async {
      const body = '<p>app</p>';
      final client = FakeNmpClient(
        handler: (m, p) {
          throw const NmpException(-32000, 'denied', 'scope');
        },
      );
      await expectLater(
        fetchAndVerifyAppBody(client, advertFor(body)),
        throwsA(isA<AppVerifyException>()),
      );
    });
  });

  group('parseAppCallMessage', () {
    test('valid with args', () {
      final r = parseAppCallMessage(
        jsonEncode({
          'callId': 'c1',
          'tool': 'get_doc',
          'args': {'id': 7},
        }),
      );
      expect(r.callId, 'c1');
      expect(r.tool, 'get_doc');
      expect(jsonDecode(r.argsJson), {'id': 7});
    });

    test('missing args become {}', () {
      final r = parseAppCallMessage(
        jsonEncode({'callId': 'c1', 'tool': 'get_doc'}),
      );
      expect(r.argsJson, '{}');
    });

    test('violations throw FormatException', () {
      for (final bad in [
        'not json',
        '[]',
        '{}',
        jsonEncode({'tool': 'x'}),
        jsonEncode({'callId': 'c'}),
        jsonEncode({'callId': '', 'tool': 'x'}),
        jsonEncode({'callId': 'c', 'tool': ''}),
        jsonEncode({
          'callId': 'c',
          'tool': 'x',
          'args': [1],
        }),
        jsonEncode({'callId': 'c', 'tool': 'x', 'args': 's'}),
      ]) {
        expect(
          () => parseAppCallMessage(bad),
          throwsFormatException,
          reason: bad,
        );
      }
    });
  });

  group('buildAppCallParams', () {
    test('exact wire keys for gateway pstr', () {
      final req = parseAppCallMessage(
        jsonEncode({
          'callId': 'c9',
          'tool': 't',
          'args': {'a': 1},
        }),
      );
      expect(buildAppCallParams(server: 'docs', req: req), {
        'server': 'docs',
        'call_id': 'c9',
        'tool': 't',
        'args_json': '{"a":1}',
      });
    });
  });

  group('navigation policy', () {
    test('every navigation is blocked', () {
      for (final u in [
        '',
        'about:blank',
        'https://example.com/',
        'http://example.com/x',
        'file:///etc/passwd',
        'ui://guide',
        'data:text/html,<b>x</b>',
        'javascript:alert(1)',
      ]) {
        expect(isNavigationBlocked(u), isTrue, reason: u);
      }
    });
  });

  group('result JS encoding', () {
    test('resolve/reject quote their args', () {
      final js = appResultJs('c"1', 'a"b');
      expect(js, contains('__nekomataResolve'));
      // Must remain one statement: embedded quotes are JSON-escaped.
      expect(js, contains(r'c\"1'));
      expect(appErrorJs('c1', 'boom'), contains('__nekomataReject'));
    });
  });

  group('handleAppCallMessage', () {
    test('routes app_call with pinned server and resolves page', () async {
      final client = FakeNmpClient(
        handler: (m, p) => {'result': 'doc-body', 'call_id': 'c1'},
      );
      final controller = FakeMcpWebController();
      await handleAppCallMessage(
        client: client,
        server: 'docs',
        controller: controller,
        rawMessage: jsonEncode({'callId': 'c1', 'tool': 'get_doc', 'args': {}}),
      );
      final sent = client.requests.single;
      expect(sent['method'], 'mcp/app_call');
      final params = sent['params'] as Map;
      // Server is pinned by the host, never taken from the page.
      expect(params['server'], 'docs');
      expect(params['call_id'], 'c1');
      expect(params['tool'], 'get_doc');
      expect(params['args_json'], '{}');
      expect(controller.scripts.single, contains('__nekomataResolve'));
      expect(controller.scripts.single, contains('doc-body'));
    });

    test('core failure rejects the page call', () async {
      final client = FakeNmpClient(
        handler: (m, p) {
          throw const NmpException(-32000, 'denied', 'scope');
        },
      );
      final controller = FakeMcpWebController();
      await handleAppCallMessage(
        client: client,
        server: 'docs',
        controller: controller,
        rawMessage: jsonEncode({'callId': 'c2', 'tool': 't'}),
      );
      expect(controller.scripts.single, contains('__nekomataReject'));
      expect(controller.scripts.single, contains('c2'));
    });

    test('malformed page message is dropped without NMP', () async {
      final client = FakeNmpClient();
      final controller = FakeMcpWebController();
      await handleAppCallMessage(
        client: client,
        server: 'docs',
        controller: controller,
        rawMessage: 'not json',
      );
      expect(client.requests, isEmpty);
      expect(controller.scripts, isEmpty);
    });
  });

  group('widgets', () {
    testWidgets('loading shows spinner, mismatch shows warning (no webview)', (
      tester,
    ) async {
      const body = '<p>app</p>';
      final client = FakeNmpClient(handler: (m, p) => {'text': '<p>evil</p>'});
      var webViewBuilt = false;
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: McpAppView(
              client: client,
              app: advertFor(body),
              controllerFactory: () => FakeMcpWebController(),
              webViewBuilder: (_) {
                webViewBuilt = true;
                return const Placeholder();
              },
            ),
          ),
        ),
      );
      expect(find.byType(CircularProgressIndicator), findsOneWidget);
      await tester.pumpAndSettle();
      // Hash mismatch: warning card, platform view never built.
      expect(find.text('Blocked app resource'), findsOneWidget);
      expect(webViewBuilt, isFalse);
    });

    testWidgets('verified body loads into controller and builds stub', (
      tester,
    ) async {
      const body = '<p>app</p>';
      final client = FakeNmpClient(handler: (m, p) => {'text': body});
      final fake = FakeMcpWebController();
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: McpAppView(
              client: client,
              app: advertFor(body),
              controllerFactory: () => fake,
              webViewBuilder: (_) => const Text(
                'SANDBOXED_WEBVIEW',
                textDirection: TextDirection.ltr,
              ),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.text('SANDBOXED_WEBVIEW'), findsOneWidget);
      expect(find.text('Blocked app resource'), findsNothing);
      expect(fake.initialized, isTrue);
      expect(fake.loadedHtml, body);
    });

    testWidgets('card opens sandboxed view when onOpen set', (tester) async {
      final a = advertFor('<p>x</p>');
      var opened = false;
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: McpAppCard(app: a, onOpen: () => opened = true),
          ),
        ),
      );
      // Card body is inside the ExpansionTile: expand first.
      await tester.tap(find.textContaining('ui://guide'));
      await tester.pumpAndSettle();
      expect(find.text('Open sandboxed view'), findsOneWidget);
      await tester.tap(find.text('Open sandboxed view'));
      await tester.pump();
      expect(opened, isTrue);
    });

    testWidgets('card without onOpen keeps metadata text', (tester) async {
      final a = advertFor('<p>x</p>');
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(body: McpAppCard(app: a)),
        ),
      );
      expect(find.text('Open sandboxed view'), findsNothing);
      expect(find.textContaining('ui://guide'), findsOneWidget);
    });
  });
}
