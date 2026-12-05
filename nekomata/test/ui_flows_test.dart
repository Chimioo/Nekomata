import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:nekomata/main.dart';
import 'package:nekomata/nmp_client.dart';

class FakeNmpClient implements NmpClientBase {
  final List<Map<String, dynamic>> requests = [];
  final Map<String, Map<String, dynamic> Function(Map<String, dynamic>)>
  handlers = {};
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
    final h = handlers[method];
    if (h != null) return h(params);
    return <String, dynamic>{};
  }

  @override
  Future<void> close() async {}

  void emit(Map<String, dynamic> e) => _events.add(e);
}

void main() {
  group('parseSlash', () {
    test('plain text is none', () {
      expect(parseSlash('hello').kind, SlashKind.none);
      expect(parseSlash('  hi there ').kind, SlashKind.none);
    });
    test('known commands', () {
      expect(parseSlash('/help').kind, SlashKind.help);
      expect(parseSlash('/HELP').kind, SlashKind.help);
      expect(parseSlash('/interrupt').kind, SlashKind.interrupt);
      expect(parseSlash('/stop').kind, SlashKind.interrupt);
      expect(parseSlash('/doctor').kind, SlashKind.doctor);
    });
    test('unknown keeps name', () {
      final c = parseSlash('/frobnicate extra');
      expect(c.kind, SlashKind.unknown);
      expect(c.arg, 'frobnicate');
    });
    test('compact carries focus', () {
      expect(parseSlash('/compact').kind, SlashKind.compact);
      expect(parseSlash('/COMPACT ship it').kind, SlashKind.compact);
      expect(parseSlash('/COMPACT ship it').arg, 'ship it');
      expect(parseSlash('/compact').arg, isEmpty);
    });
  });

  group('ElicitDialog', () {
    testWidgets('option tap submits option', (tester) async {
      String? got;
      await tester.pumpWidget(
        MaterialApp(
          home: Builder(
            builder: (ctx) => TextButton(
              onPressed: () async {
                got = await showDialog<String>(
                  context: ctx,
                  builder: (_) => const ElicitDialog(
                    prompt: 'Pick one',
                    options: ['a', 'b'],
                  ),
                );
              },
              child: const Text('open'),
            ),
          ),
        ),
      );
      await tester.tap(find.text('open'));
      await tester.pumpAndSettle();
      expect(find.text('Pick one'), findsOneWidget);
      await tester.tap(find.text('b'));
      await tester.pumpAndSettle();
      expect(got, 'b');
    });

    testWidgets('free text submits typed answer', (tester) async {
      String? got;
      await tester.pumpWidget(
        MaterialApp(
          home: Builder(
            builder: (ctx) => TextButton(
              onPressed: () async {
                got = await showDialog<String>(
                  context: ctx,
                  builder: (_) =>
                      const ElicitDialog(prompt: 'Name?', options: []),
                );
              },
              child: const Text('open'),
            ),
          ),
        ),
      );
      await tester.tap(find.text('open'));
      await tester.pumpAndSettle();
      await tester.enterText(find.byType(TextField), 'zeke');
      await tester.tap(find.text('Send'));
      await tester.pumpAndSettle();
      expect(got, 'zeke');
    });

    testWidgets('cancel pops null', (tester) async {
      var closed = false;
      String? got = 'sentinel';
      await tester.pumpWidget(
        MaterialApp(
          home: Builder(
            builder: (ctx) => TextButton(
              onPressed: () async {
                got = await showDialog<String>(
                  context: ctx,
                  builder: (_) =>
                      const ElicitDialog(prompt: 'Name?', options: []),
                );
                closed = true;
              },
              child: const Text('open'),
            ),
          ),
        ),
      );
      await tester.tap(find.text('open'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Cancel'));
      await tester.pumpAndSettle();
      expect(closed, isTrue);
      expect(got, isNull);
    });
  });

  group('OAuthDialog', () {
    testWidgets('shows url and code; check closes on complete', (tester) async {
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: OAuthDialog(
              server: 'docs',
              authUrl: 'https://auth.ex/go',
              code: 'ABCD-12',
              onCheck: () async => true,
              onOpen: () async => true,
            ),
          ),
        ),
      );
      expect(find.textContaining('https://auth.ex/go'), findsOneWidget);
      expect(find.text('ABCD-12'), findsOneWidget);
      await tester.tap(find.text('Check'));
      await tester.pumpAndSettle();
      expect(find.text('ABCD-12'), findsNothing);
    });

    testWidgets('pending check stays open with status', (tester) async {
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: OAuthDialog(
              server: 'docs',
              authUrl: 'https://auth.ex/go',
              code: 'ABCD-12',
              onCheck: () async => false,
              onOpen: () async => true,
            ),
          ),
        ),
      );
      await tester.tap(find.text('Check'));
      await tester.pumpAndSettle();
      expect(find.text('ABCD-12'), findsOneWidget);
      expect(find.textContaining('Still waiting'), findsOneWidget);
    });

    testWidgets('open browser calls opener; failure shows hint', (
      tester,
    ) async {
      var opened = 0;
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: OAuthDialog(
              server: 'docs',
              authUrl: 'https://auth.ex/go',
              code: 'ABCD-12',
              onCheck: () async => false,
              onOpen: () async {
                opened++;
                return false;
              },
            ),
          ),
        ),
      );
      await tester.tap(find.text('Open browser'));
      await tester.pumpAndSettle();
      expect(opened, 1);
      expect(find.textContaining('Could not open a browser'), findsOneWidget);
    });
  });

  group('ChatPage flows', () {
    testWidgets('/help shows command list', (tester) async {
      final fake = FakeNmpClient();
      await tester.pumpWidget(
        MaterialApp(
          home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 't'}),
        ),
      );
      await tester.pumpAndSettle();
      await tester.enterText(find.byType(TextField), '/help');
      await tester.testTextInput.receiveAction(TextInputAction.done);
      await tester.pumpAndSettle();
      expect(find.text('Commands'), findsOneWidget);
      expect(fake.requests.where((r) => r['method'] == 'turn/start'), isEmpty);
    });

    testWidgets('trust approval from attach renders and allow responds', (
      tester,
    ) async {
      final fake = FakeNmpClient();
      fake.handlers['thread/attach'] = (_) {
        fake.emit({
          '__method': 'approval/request',
          'thread_id': 'th-1',
          'approval_id': 'ap-trust',
          'kind': 'trust',
          'tool': 'trust',
          'summary': '信任并允许读写工作区 default',
        });
        return <String, dynamic>{};
      };
      await tester.pumpWidget(
        MaterialApp(
          home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 't'}),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.text('信任此工作区'), findsOneWidget);
      await tester.tap(find.text('Allow'));
      await tester.pumpAndSettle();
      final responds = fake.requests
          .where((r) => r['method'] == 'approval/respond')
          .toList();
      expect(responds, hasLength(1));
      expect((responds.single['params'] as Map)['approval_id'], 'ap-trust');
      expect((responds.single['params'] as Map)['decision'], 'allow');
    });

    testWidgets('elicit event answers via elicit/respond', (tester) async {
      final fake = FakeNmpClient();
      await tester.pumpWidget(
        MaterialApp(
          home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 't'}),
        ),
      );
      await tester.pumpAndSettle();
      fake.emit({
        '__method': 'elicit/request',
        'thread_id': 'th-1',
        'elicit_id': 'el-1',
        'prompt': 'Pick one',
        'schema': {
          'options': ['x', 'y'],
        },
      });
      await tester.pumpAndSettle();
      expect(find.text('Pick one'), findsOneWidget);
      await tester.tap(find.text('y'));
      await tester.pumpAndSettle();
      final responds = fake.requests
          .where((r) => r['method'] == 'elicit/respond')
          .toList();
      expect(responds, hasLength(1));
      final params = responds.single['params'] as Map;
      expect(params['elicit_id'], 'el-1');
      expect((params['result'] as Map)['answer'], 'y');
    });

    testWidgets('oauth event drives check loop to completion', (tester) async {
      final fake = FakeNmpClient();
      final opened = <String>[];
      var polls = 0;
      fake.handlers['mcp/oauthCallback'] = (_) {
        polls++;
        if (polls < 2) return {'status': 'pending'};
        return {'status': 'complete'};
      };
      await tester.pumpWidget(
        MaterialApp(
          home: ChatPage(
            client: fake,
            thread: {'id': 'th-1', 'title': 't'},
            openUrl: (uri) async {
              opened.add(uri.toString());
              return true;
            },
          ),
        ),
      );
      await tester.pumpAndSettle();
      fake.emit({
        '__method': 'mcp/oauth',
        'server': 'docs',
        'auth_url': 'https://auth.ex/go',
        'fallback_code': 'WXYZ-99',
      });
      await tester.pumpAndSettle();
      expect(find.text('WXYZ-99'), findsOneWidget);
      await tester.tap(find.text('Open browser'));
      await tester.pumpAndSettle();
      expect(opened, ['https://auth.ex/go']);
      await tester.tap(find.text('Check'));
      await tester.pumpAndSettle();
      expect(find.text('WXYZ-99'), findsOneWidget); // still pending
      await tester.tap(find.text('Check'));
      await tester.pumpAndSettle();
      expect(find.text('WXYZ-99'), findsNothing); // complete closes
      expect(polls, 2);
    });

    testWidgets('/compact calls turn/compact and refreshes', (tester) async {
      final fake = FakeNmpClient();
      fake.handlers['turn/compact'] = (params) {
        expect(params['thread_id'], 'th-1');
        expect(params['focus'], 'ship it');
        return {
          'item': {
            'id': 'c1',
            'kind': 'compaction',
            'payload': {'variant': 'full', 'covers': '[1, 4]'},
          },
        };
      };
      await tester.pumpWidget(
        MaterialApp(
          home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 't'}),
        ),
      );
      await tester.pumpAndSettle();
      await tester.enterText(find.byType(TextField), '/compact ship it');
      await tester.testTextInput.receiveAction(TextInputAction.done);
      await tester.pumpAndSettle();
      expect(
        fake.requests.where((r) => r['method'] == 'turn/compact'),
        hasLength(1),
      );
      expect(find.textContaining('Compacted [1, 4]'), findsOneWidget);
      expect(fake.requests.where((r) => r['method'] == 'turn/start'), isEmpty);
    });

    testWidgets('mcp/app valid event renders app card', (tester) async {
      final fake = FakeNmpClient();
      await tester.pumpWidget(
        MaterialApp(
          home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 't'}),
        ),
      );
      await tester.pumpAndSettle();
      fake.emit({
        '__method': 'mcp/app',
        'server': 'docs',
        'uri': 'ui://guide',
        'mime': 'text/html',
        'sha256':
            'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
        'size': 1234,
        'csp': "default-src 'none'",
      });
      await tester.pumpAndSettle();
      expect(find.textContaining('ui://guide'), findsOneWidget);
    });

    testWidgets('mcp/app invalid event renders warning', (tester) async {
      final fake = FakeNmpClient();
      await tester.pumpWidget(
        MaterialApp(
          home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 't'}),
        ),
      );
      await tester.pumpAndSettle();
      fake.emit({
        '__method': 'mcp/app',
        'server': 'docs',
        'uri': 'https://evil.ex/x',
        'mime': 'text/html',
        'sha256':
            'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
        'size': 10,
        'csp': "default-src 'none'",
      });
      await tester.pumpAndSettle();
      expect(find.text('Blocked app resource'), findsOneWidget);
    });

    testWidgets('@-mention resolves and injects context', (tester) async {
      final fake = FakeNmpClient();
      fake.handlers['mcp/resource_list'] = (_) => {
        'resources': [
          {'server': 'docs', 'uri': 'ui://guide', 'name': 'guide'},
        ],
      };
      fake.handlers['mcp/resource_read'] = (p) {
        expect(p['server'], 'docs');
        expect(p['uri'], 'ui://guide');
        return {'text': 'GUIDE BODY'};
      };
      await tester.pumpWidget(
        MaterialApp(
          home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 't'}),
        ),
      );
      await tester.pumpAndSettle();
      await tester.enterText(find.byType(TextField), 'summarize @ui://guide');
      await tester.testTextInput.receiveAction(TextInputAction.done);
      await tester.pumpAndSettle();
      final starts = fake.requests
          .where((r) => r['method'] == 'turn/start')
          .toList();
      expect(starts, hasLength(1));
      final msg = (starts.single['params'] as Map)['message'] as String;
      expect(msg, contains('summarize @ui://guide'));
      expect(msg, contains('[@ui://guide]'));
      expect(msg, contains('GUIDE BODY'));
    });

    testWidgets('unresolved mention warns and sends original', (tester) async {
      final fake = FakeNmpClient();
      fake.handlers['mcp/resource_list'] = (_) => {'resources': []};
      await tester.pumpWidget(
        MaterialApp(
          home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 't'}),
        ),
      );
      await tester.pumpAndSettle();
      await tester.enterText(find.byType(TextField), 'a @nope b');
      await tester.testTextInput.receiveAction(TextInputAction.done);
      await tester.pumpAndSettle();
      expect(find.textContaining('Could not resolve'), findsOneWidget);
      final starts = fake.requests
          .where((r) => r['method'] == 'turn/start')
          .toList();
      expect(starts, hasLength(1));
      expect((starts.single['params'] as Map)['message'], 'a @nope b');
    });

    testWidgets('@server/name resolves by resource name', (tester) async {
      final fake = FakeNmpClient();
      fake.handlers['mcp/resource_list'] = (_) => {
        'resources': [
          {'server': 'docs', 'uri': 'ui://guide', 'name': 'guide'},
        ],
      };
      fake.handlers['mcp/resource_read'] = (p) {
        expect(p['server'], 'docs');
        expect(p['uri'], 'ui://guide');
        return {'text': 'GUIDE BODY'};
      };
      await tester.pumpWidget(
        MaterialApp(
          home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 't'}),
        ),
      );
      await tester.pumpAndSettle();
      await tester.enterText(find.byType(TextField), 'read @docs/guide plz');
      await tester.testTextInput.receiveAction(TextInputAction.done);
      await tester.pumpAndSettle();
      final starts = fake.requests
          .where((r) => r['method'] == 'turn/start')
          .toList();
      expect(starts, hasLength(1));
      final msg = (starts.single['params'] as Map)['message'] as String;
      expect(msg, contains('GUIDE BODY'));
      expect(msg, contains('@docs/guide'));
    });

    testWidgets('@server/ injects a directory listing', (tester) async {
      final fake = FakeNmpClient();
      fake.handlers['mcp/resource_list'] = (_) => {
        'resources': [
          {'server': 'docs', 'uri': 'ui://b', 'name': 'b'},
          {'server': 'docs', 'uri': 'ui://a', 'name': 'a'},
          {'server': 'other', 'uri': 'ui://z', 'name': 'z'},
        ],
      };
      await tester.pumpWidget(
        MaterialApp(
          home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 't'}),
        ),
      );
      await tester.pumpAndSettle();
      await tester.enterText(find.byType(TextField), 'what is in @docs/?');
      await tester.testTextInput.receiveAction(TextInputAction.done);
      await tester.pumpAndSettle();
      final starts = fake.requests
          .where((r) => r['method'] == 'turn/start')
          .toList();
      expect(starts, hasLength(1));
      final msg = (starts.single['params'] as Map)['message'] as String;
      expect(msg, contains('Resources on docs:'));
      expect(msg, contains('ui://a'));
      expect(msg, contains('ui://b'));
      expect(msg.contains('ui://z'), isFalse);
      expect(
        fake.requests.where((r) => r['method'] == 'mcp/resource_read'),
        isEmpty,
      );
    });
  });
}
