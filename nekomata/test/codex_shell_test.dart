import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:gpt_markdown/gpt_markdown.dart';
import 'package:nekomata/codex_shell.dart';
import 'package:nekomata/main.dart';
import 'package:nekomata/nmp_client.dart';
import 'package:nekomata/settings_page.dart';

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
  group('groupThreadsByProject', () {
    test('missing project goes to default, order stable', () {
      final groups = groupThreadsByProject([
        {'id': 'a', 'project_id': 'p1'},
        {'id': 'b'},
        {'id': 'c', 'project_id': ''},
        {'id': 'd', 'project_id': 'p1'},
      ]);
      expect(groups.keys.toList(), ['p1', 'default']);
      expect(groups['p1']!.map((t) => t['id']), ['a', 'd']);
      expect(groups['default']!.map((t) => t['id']), ['b', 'c']);
    });
  });

  group('filterThreads', () {
    test('empty query keeps all, match is case-insensitive', () {
      final threads = [
        {'id': '1', 'title': 'Fix login bug'},
        {'id': '2', 'title': 'Write Docs'},
      ];
      expect(filterThreads(threads, ''), hasLength(2));
      expect(filterThreads(threads, '  '), hasLength(2));
      expect(filterThreads(threads, 'fix'), hasLength(1));
      expect(filterThreads(threads, 'DOCS'), hasLength(1));
      expect(filterThreads(threads, 'missing'), isEmpty);
    });
  });

  group('ThreadSidebar', () {
    testWidgets('folders render per project plus recent', (tester) async {
      final threads = [
        {'id': 'a', 'title': 'Alpha', 'project_id': 'p1', 'last_seq': 3},
        {'id': 'b', 'title': 'Beta', 'project_id': 'p2', 'last_seq': 1},
      ];
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: ThreadSidebar(
              threads: threads,
              loading: false,
              error: null,
              query: '',
              onQuery: (_) {},
              selectedId: null,
              onSelect: (_) {},
              onNew: () {},
              onRetry: () {},
              onOpenSettings: () {},
              projectForNew: 'default',
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('project-p1')), findsOneWidget);
      expect(find.byKey(const ValueKey('project-p2')), findsOneWidget);
      expect(find.text('Alpha'), findsWidgets);
      expect(find.text('Beta'), findsWidgets);
      expect(find.text('最近'), findsOneWidget);
    });

    testWidgets('search filters titles', (tester) async {
      final threads = [
        {'id': 'a', 'title': 'Alpha task', 'project_id': 'p1'},
        {'id': 'b', 'title': 'Beta task', 'project_id': 'p1'},
      ];
      String q = '';
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: StatefulBuilder(
              builder: (context, setState) => ThreadSidebar(
                threads: threads,
                loading: false,
                error: null,
                query: q,
                onQuery: (v) => setState(() => q = v),
                selectedId: null,
                onSelect: (_) {},
                onNew: () {},
                onRetry: () {},
                onOpenSettings: () {},
                projectForNew: 'default',
              ),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();
      await tester.enterText(find.byType(TextField), 'alpha');
      await tester.pumpAndSettle();
      expect(find.text('Alpha task'), findsWidgets);
      expect(find.text('Beta task'), findsNothing);
    });

    testWidgets('tap selects thread, new button fires', (tester) async {
      final threads = [
        {'id': 'a', 'title': 'Alpha', 'project_id': 'p1'},
      ];
      final picked = <Map<String, dynamic>>[];
      var news = 0;
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: ThreadSidebar(
              threads: threads,
              loading: false,
              error: null,
              query: '',
              onQuery: (_) {},
              selectedId: null,
              onSelect: (t) => picked.add(t),
              onNew: () => news++,
              onRetry: () {},
              onOpenSettings: () {},
              projectForNew: 'default',
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();
      await tester.tap(find.text('Alpha').first);
      await tester.pumpAndSettle();
      expect(picked, hasLength(1));
      expect(picked.single['id'], 'a');
      await tester.tap(find.text('新聊天'));
      await tester.pumpAndSettle();
      expect(news, 1);
    });
  });

  group('CodexEmptyState', () {
    testWidgets('submit forwards trimmed text and clears', (tester) async {
      final got = <String>[];
      var news = 0;
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: CodexEmptyState(
              hasThreads: true,
              onNew: () => news++,
              onSubmit: (s) async {
                got.add(s);
                return true;
              },
            ),
          ),
        ),
      );
      expect(find.text('我们要做什么？'), findsOneWidget);
      expect(find.text('或从左侧选择一个已有对话继续'), findsOneWidget);
      // The 聊天/工作 mode toggle is removed: single composer only.
      expect(find.text('聊天'), findsNothing);
      expect(find.text('工作'), findsNothing);
      await tester.enterText(find.byType(TextField), '  hello world  ');
      await tester.tap(find.byIcon(Icons.arrow_upward));
      await tester.pumpAndSettle();
      expect(got, ['hello world']);
      expect(find.byType(TextField), findsOneWidget);
      await tester.tap(find.text('新聊天'));
      await tester.pumpAndSettle();
      expect(news, 1);
    });

    testWidgets('empty input does nothing', (tester) async {
      var calls = 0;
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: CodexEmptyState(
              hasThreads: false,
              onNew: () {},
              onSubmit: (_) async {
                calls++;
                return true;
              },
            ),
          ),
        ),
      );
      await tester.enterText(find.byType(TextField), '   ');
      await tester.tap(find.byIcon(Icons.arrow_upward));
      await tester.pumpAndSettle();
      expect(calls, 0);
      expect(find.text('或从左侧选择一个已有对话继续'), findsNothing);
    });

    testWidgets('failed submit restores the cleared input', (tester) async {
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: CodexEmptyState(
              hasThreads: false,
              onNew: () {},
              onSubmit: (_) async => false,
            ),
          ),
        ),
      );
      await tester.enterText(find.byType(TextField), 'do not lose me');
      await tester.tap(find.byIcon(Icons.arrow_upward));
      await tester.pumpAndSettle();
      expect(
        tester.widget<TextField>(find.byType(TextField)).controller?.text,
        'do not lose me',
      );
    });
  });

  group('CodexStatusPill', () {
    testWidgets('idle / working / waiting labels', (tester) async {
      await tester.pumpWidget(
        const MaterialApp(
          home: Scaffold(
            body: CodexStatusPill(busy: false, waitingApproval: false),
          ),
        ),
      );
      expect(find.text('Idle'), findsOneWidget);

      await tester.pumpWidget(
        const MaterialApp(
          home: Scaffold(
            body: CodexStatusPill(busy: true, waitingApproval: false),
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.text('Working…'), findsOneWidget);

      await tester.pumpWidget(
        const MaterialApp(
          home: Scaffold(
            body: CodexStatusPill(busy: true, waitingApproval: true),
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.text('Waiting for approval'), findsOneWidget);
    });
  });

  group('CodexApprovalCard', () {
    testWidgets('allow and deny report id plus decision', (tester) async {
      final calls = <List<dynamic>>[];
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: CodexApprovalCard(
              approvalId: 'ap-1',
              title: 'shell',
              summary: 'rm -rf /tmp/x',
              onDecide: (id, allow) => calls.add([id, allow]),
            ),
          ),
        ),
      );
      expect(find.text('shell'), findsOneWidget);
      expect(find.text('rm -rf /tmp/x'), findsOneWidget);
      await tester.tap(find.text('Deny'));
      await tester.pumpAndSettle();
      expect(calls, [
        ['ap-1', false],
      ]);
      await tester.tap(find.text('Allow'));
      await tester.pumpAndSettle();
      expect(calls, [
        ['ap-1', false],
        ['ap-1', true],
      ]);
    });
  });

  group('SettingsPage', () {
    // The settings page is taller than the 800x600 test viewport
    // (ListView lazily builds offscreen rows); run it on a tall surface
    // so every card is asserted as built.
    void tallSurface(WidgetTester tester) {
      tester.view.physicalSize = const Size(800, 2400);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(() {
        tester.view.resetPhysicalSize();
        tester.view.resetDevicePixelRatio();
      });
    }

    testWidgets('toggles round-trip config/read|write, roster both casings', (
      tester,
    ) async {
      tallSurface(tester);
      final fake = FakeNmpClient();
      var mode = 'ask';
      fake.handlers['config/read'] = (_) => {
        'config': {
          'permissions': {'mode': mode},
        },
      };
      // Capitalized keys (Go struct without JSON tags) must render.
      fake.handlers['provider/list'] = (_) => {
        'providers': [
          {
            'ID': 'deepseek',
            'Models': ['deepseek-chat'],
          },
        ],
      };
      fake.handlers['config/write'] = (p) {
        final patch = (p['patch'] as Map).cast<String, dynamic>();
        final perms = (patch['permissions'] as Map).cast<String, dynamic>();
        mode = perms['mode'].toString();
        expect(p['scope'], 'global');
        return {'version': 2};
      };
      await tester.pumpWidget(MaterialApp(home: SettingsPage(client: fake)));
      await tester.pumpAndSettle();
      expect(find.textContaining('permissions.mode = ask'), findsOneWidget);
      // Paginated: provider section is not shown until switching to '提供商' tab.
      expect(find.text('添加提供商'), findsNothing);

      // Default toggle ON writes auto-edit.
      await tester.tap(find.text('默认权限'));
      await tester.pumpAndSettle();
      expect(mode, 'auto-edit');
      expect(
        fake.requests.where((r) => r['method'] == 'config/write'),
        hasLength(1),
      );

      // Full-access toggle ON writes yolo, OFF restores prior non-yolo mode.
      await tester.tap(find.text('完整访问权限'));
      await tester.pumpAndSettle();
      expect(mode, 'yolo');
      await tester.tap(find.text('完整访问权限'));
      await tester.pumpAndSettle();
      expect(mode, 'auto-edit');
      final writes = fake.requests
          .where((r) => r['method'] == 'config/write')
          .toList();
      expect(writes, hasLength(3));
      expect((writes[1]['params'] as Map)['patch'], {
        'permissions': {'mode': 'yolo'},
      });
    });

    testWidgets('settings page shows only 3 tabs without default model', (tester) async {
      tallSurface(tester);
      final fake = FakeNmpClient();
      fake.handlers['config/read'] = (_) => {
        'config': {
          'permissions': {'mode': 'yolo'},
        },
      };
      await tester.pumpWidget(MaterialApp(home: SettingsPage(client: fake)));
      await tester.pumpAndSettle();
      expect(find.textContaining('permissions.mode = yolo'), findsOneWidget);
      expect(find.text('默认模型'), findsNothing);
      expect(find.text('模型'), findsNothing);
    });

    Map<String, dynamic> settingsConfig() => {
      'config': {
        'permissions': {'mode': 'ask'},
        'memory': {'enabled': true},
        'mcp': {
          'servers': {
            'docs': {'enabled': true},
          },
        },
      },
    };

    void stubMcpList(FakeNmpClient fake) {
      fake.handlers['mcp/list'] = (_) => {
        'servers': [
          {'server': 'docs', 'status': 'ready', 'enabled': true},
        ],
      };
    }

    testWidgets('memory toggle writes config and flips', (tester) async {
      tallSurface(tester);
      final fake = FakeNmpClient();
      fake.handlers['config/read'] = (_) => settingsConfig();
      stubMcpList(fake);
      final writes = <Map<String, dynamic>>[];
      fake.handlers['config/write'] = (p) {
        writes.add((p['patch'] as Map).cast<String, dynamic>());
        return {'version': 3};
      };
      await tester.pumpWidget(MaterialApp(home: SettingsPage(client: fake)));
      await tester.pumpAndSettle();
      await tester.tap(find.text('功能开关').first);
      await tester.pumpAndSettle();
      await tester.tap(find.text('记忆'));
      await tester.pumpAndSettle();
      expect(writes, hasLength(1));
      expect(writes.single, {
        'memory': {'enabled': false},
      });
    });

    testWidgets('mcp toggle applies live then persists; failure reverts', (
      tester,
    ) async {
      tallSurface(tester);
      final fake = FakeNmpClient();
      fake.handlers['config/read'] = (_) => settingsConfig();
      stubMcpList(fake);
      var liveFail = false;
      fake.handlers['mcp/setEnabled'] = (p) {
        if (liveFail) throw const NmpException(-32000, 'denied', 'scope');
        return {'ok': true};
      };
      final writes = <Map<String, dynamic>>[];
      fake.handlers['config/write'] = (p) {
        writes.add((p['patch'] as Map).cast<String, dynamic>());
        return {'version': 3};
      };
      await tester.pumpWidget(MaterialApp(home: SettingsPage(client: fake)));
      await tester.pumpAndSettle();
      await tester.tap(find.text('功能开关').first);
      await tester.pumpAndSettle();
      await tester.tap(find.text('docs'));
      await tester.pumpAndSettle();
      final live = fake.requests
          .where((r) => r['method'] == 'mcp/setEnabled')
          .toList();
      expect(live, hasLength(1));
      expect((live.single['params'] as Map)['server'], 'docs');
      expect((live.single['params'] as Map)['enabled'], isFalse);
      expect(writes.single, {
        'mcp': {
          'servers': {
            'docs': {'enabled': false},
          },
        },
      });

      // Failure path reverts the switch (stays enabled).
      liveFail = true;
      await tester.tap(find.text('docs'));
      await tester.pumpAndSettle();
      expect(
        fake.requests.where((r) => r['method'] == 'mcp/setEnabled'),
        hasLength(2),
      );
    });

    testWidgets('no mcp section shows placeholder', (tester) async {
      tallSurface(tester);
      final fake = FakeNmpClient();
      fake.handlers['config/read'] = (_) => {
        'config': {
          'permissions': {'mode': 'ask'},
        },
      };
      await tester.pumpWidget(MaterialApp(home: SettingsPage(client: fake)));
      await tester.pumpAndSettle();
      await tester.tap(find.text('功能开关').first);
      await tester.pumpAndSettle();
      expect(find.text('暂无 MCP 服务器'), findsOneWidget);
    });
  });

  group('ChatPage inline approvals', () {
    testWidgets('request shows card, allow responds and clears', (
      tester,
    ) async {
      final fake = FakeNmpClient();
      await tester.pumpWidget(
        MaterialApp(
          home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 't'}),
        ),
      );
      await tester.pumpAndSettle();
      fake.emit({
        '__method': 'approval/request',
        'thread_id': 'th-1',
        'approval_id': 'ap-9',
        'tool': 'shell',
        'summary': 'rm -rf /tmp/x',
      });
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('approval-ap-9')), findsOneWidget);
      expect(find.text('Waiting for approval'), findsOneWidget);

      await tester.tap(find.text('Allow'));
      await tester.pumpAndSettle();
      final responds = fake.requests
          .where((r) => r['method'] == 'approval/respond')
          .toList();
      expect(responds, hasLength(1));
      expect((responds.single['params'] as Map)['approval_id'], 'ap-9');
      expect((responds.single['params'] as Map)['decision'], 'allow');
      expect(find.byKey(const ValueKey('approval-ap-9')), findsNothing);
    });

    testWidgets('deny responds deny, resolved event clears', (tester) async {
      final fake = FakeNmpClient();
      await tester.pumpWidget(
        MaterialApp(
          home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 't'}),
        ),
      );
      await tester.pumpAndSettle();
      fake.emit({
        '__method': 'approval/request',
        'thread_id': 'th-1',
        'approval_id': 'ap-2',
        'kind': 'trust',
        'summary': 'approve?',
      });
      await tester.pumpAndSettle();
      await tester.tap(find.text('Deny'));
      await tester.pumpAndSettle();
      expect((fake.requests.last['params'] as Map)['decision'], 'deny');

      // A second card cleared by server-side resolution.
      fake.emit({
        '__method': 'approval/request',
        'thread_id': 'th-1',
        'approval_id': 'ap-3',
        'tool': 'write',
        'summary': 'overwrite a.txt',
      });
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('approval-ap-3')), findsOneWidget);
      fake.emit({
        '__method': 'approval/resolved',
        'thread_id': 'th-1',
        'approval_id': 'ap-3',
      });
      await tester.pumpAndSettle();
      expect(find.byKey(const ValueKey('approval-ap-3')), findsNothing);
    });
  });

  group('ChatPage model picker', () {
    testWidgets('auto-selects first model without Default model and sends it', (
      tester,
    ) async {
      final fake = FakeNmpClient();
      fake.handlers['provider/list'] = (_) => {
        'providers': [
          {
            'ID': 'p1',
            'Models': ['m1', 'm2'],
          },
        ],
      };
      await tester.pumpWidget(
        MaterialApp(
          home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 't'}),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.text('Default model'), findsNothing);
      expect(find.text('p1 / m1'), findsOneWidget);
      await tester.enterText(find.byType(TextField).first, 'hello');
      await tester.testTextInput.receiveAction(TextInputAction.done);
      await tester.pumpAndSettle();
      final starts = fake.requests
          .where((r) => r['method'] == 'turn/start')
          .toList();
      expect(starts, hasLength(1));
      final params = starts.single['params'] as Map;
      expect(params['provider_id'], 'p1');
      expect(params['model'], 'm1');
    });

    testWidgets('picked model is included in turn/start', (tester) async {
      final fake = FakeNmpClient();
      fake.handlers['provider/list'] = (_) => {
        'providers': [
          {
            'id': 'p1',
            'models': ['m1', 'm2'],
          },
        ],
      };
      await tester.pumpWidget(
        MaterialApp(
          home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 't'}),
        ),
      );
      await tester.pumpAndSettle();
      await tester.tap(find.text('p1 / m1'));
      await tester.pumpAndSettle();
      expect(find.text('m2'), findsOneWidget);
      await tester.tap(find.text('m2'));
      await tester.pumpAndSettle();
      expect(find.text('p1 / m2'), findsOneWidget);
      await tester.enterText(find.byType(TextField).first, 'hi with model');
      await tester.testTextInput.receiveAction(TextInputAction.done);
      await tester.pumpAndSettle();
      final starts = fake.requests
          .where((r) => r['method'] == 'turn/start')
          .toList();
      expect(starts, hasLength(1));
      final params = starts.single['params'] as Map;
      expect(params['provider_id'], 'p1');
      expect(params['model'], 'm2');
    });
  });

  group('ChatPage stuck busy recovery', () {
    testWidgets('interrupt failure resets busy and send works again', (
      tester,
    ) async {
      final fake = FakeNmpClient();
      fake.handlers['turn/interrupt'] = (_) =>
          throw const NmpException(-32000, 'dead', 'network');
      await tester.pumpWidget(
        MaterialApp(
          home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 't'}),
        ),
      );
      await tester.pumpAndSettle();
      // A turn starts but the Core never finishes it (e.g. restarted mid-turn).
      fake.emit({'__method': 'turn/started', 'thread_id': 'th-1'});
      await tester.pumpAndSettle();
      expect(find.byIcon(Icons.stop), findsOneWidget);

      // Stop fails (dead connection) → local reset plus a reconnect hint.
      await tester.tap(find.byIcon(Icons.stop));
      await tester.pumpAndSettle();
      expect(find.textContaining('已重置发送状态'), findsOneWidget);

      // Composer is usable again.
      await tester.enterText(find.byType(TextField).first, 'hello again');
      await tester.testTextInput.receiveAction(TextInputAction.done);
      await tester.pumpAndSettle();
      expect(
        fake.requests.where((r) => r['method'] == 'turn/start'),
        hasLength(1),
      );
    });

    testWidgets(
      'busy send keeps the text and explains instead of dropping it',
      (tester) async {
        final fake = FakeNmpClient();
        await tester.pumpWidget(
          MaterialApp(
            home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 't'}),
          ),
        );
        await tester.pumpAndSettle();
        fake.emit({'__method': 'turn/started', 'thread_id': 'th-1'});
        await tester.pumpAndSettle();

        await tester.enterText(find.byType(TextField).first, 'held message');
        await tester.testTextInput.receiveAction(TextInputAction.done);
        await tester.pumpAndSettle();
        // No silent drop: no turn/start, composer text preserved, hint shown.
        expect(
          fake.requests.where((r) => r['method'] == 'turn/start'),
          isEmpty,
        );
        expect(find.textContaining('正在工作中'), findsOneWidget);
        expect(
          tester
              .widget<TextField>(find.byType(TextField).first)
              .controller
              ?.text,
          'held message',
        );
      },
    );

    testWidgets('switching threads reloads history for the new thread', (
      tester,
    ) async {
      final fake = FakeNmpClient();
      final attached = <String>[];
      fake.handlers['thread/attach'] = (p) {
        attached.add((p['thread_id'] ?? '').toString());
        return {
          'thread': {'id': p['thread_id']},
          'items': [],
        };
      };
      fake.handlers['thread/read'] = (p) {
        final tid = (p['thread_id'] ?? '').toString();
        return {
          'items': [
            {
              'id': 'item-$tid',
              'kind': 'user_message',
              'payload': {'text': 'history of $tid'},
            },
          ],
        };
      };
      await tester.pumpWidget(
        MaterialApp(
          home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 'one'}),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.text('history of th-1'), findsOneWidget);

      await tester.pumpWidget(
        MaterialApp(
          home: ChatPage(client: fake, thread: {'id': 'th-2', 'title': 'two'}),
        ),
      );
      await tester.pumpAndSettle();
      expect(attached, contains('th-2'));
      expect(find.text('history of th-2'), findsOneWidget);
      expect(find.text('history of th-1'), findsNothing);
    });
  });

  group('ChatPage Markdown rendering (Docs/gpt_markdown)', () {
    testWidgets('assistant messages render Markdown, user text stays plain', (
      tester,
    ) async {
      final fake = FakeNmpClient();
      await tester.pumpWidget(
        MaterialApp(
          home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 't'}),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.byType(GptMarkdown), findsNothing);

      fake.emit({
        '__method': 'item/completed',
        'thread_id': 'th-1',
        'item': {
          'id': 'a1',
          'kind': 'assistant_message',
          'payload': {'text': '**bold** and `code`'},
        },
      });
      await tester.pumpAndSettle();
      expect(find.byType(GptMarkdown), findsOneWidget);
      expect(find.textContaining('bold', findRichText: true), findsOneWidget);
      expect(find.textContaining('code', findRichText: true), findsOneWidget);

      fake.emit({
        '__method': 'item/completed',
        'thread_id': 'th-1',
        'item': {
          'id': 'u1',
          'kind': 'user_message',
          'payload': {'text': 'hi **there**'},
        },
      });
      await tester.pumpAndSettle();
      // User input keeps raw fidelity (no Markdown interpretation).
      expect(find.byType(GptMarkdown), findsOneWidget);
      expect(find.text('hi **there**'), findsOneWidget);
    });

    testWidgets('streaming deltas render through the same Markdown widget', (
      tester,
    ) async {
      final fake = FakeNmpClient();
      await tester.pumpWidget(
        MaterialApp(
          home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 't'}),
        ),
      );
      await tester.pumpAndSettle();
      fake.emit({
        '__method': 'item/delta',
        'thread_id': 'th-1',
        'item_id': 'a9',
        'delta': '# Partial ',
      });
      // No pumpAndSettle: the pending bubble's spinner never settles.
      await tester.pump();
      await tester.pump(const Duration(milliseconds: 100));
      expect(find.byType(GptMarkdown), findsOneWidget);
    });

    testWidgets('Markdown link taps use the injected opener', (tester) async {
      final fake = FakeNmpClient();
      final opened = <String>[];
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
        '__method': 'item/completed',
        'thread_id': 'th-1',
        'item': {
          'id': 'a1',
          'kind': 'assistant_message',
          'payload': {'text': 'see [docs](https://example.com/guide)'},
        },
      });
      await tester.pumpAndSettle();
      // Tap the link span itself (widget center may land on plain prose).
      final target = find.textContaining('docs', findRichText: true);
      expect(target, findsOneWidget);
      final renderObject =
          tester.element(target).renderObject! as RenderParagraph;
      final plain = (tester.widget<RichText>(target).text).toPlainText();
      final index = plain.indexOf('docs');
      final boxes = renderObject.getBoxesForSelection(
        TextSelection(baseOffset: index, extentOffset: index + 'docs'.length),
      );
      await tester.tapAt(
        renderObject.localToGlobal(boxes.first.toRect().center),
      );
      await tester.pumpAndSettle();
      expect(opened, ['https://example.com/guide']);
    });
  });

  group('CodexShell', () {
    testWidgets('empty threads show composer, submit creates thread', (
      tester,
    ) async {
      final fake = FakeNmpClient();
      var listed = 0;
      final serverThreads = <Map<String, dynamic>>[];
      fake.handlers['thread/list'] = (_) {
        listed++;
        return {
          'threads': serverThreads
              .map((e) => Map<String, dynamic>.from(e))
              .toList(),
        };
      };
      var created = 0;
      fake.handlers['thread/create'] = (_) {
        created++;
        final th = {
          'id': 'th-new',
          'project_id': 'default',
          'title': 'New thread',
        };
        serverThreads.add(th);
        return Map<String, dynamic>.from(th);
      };
      var built = 0;
      await tester.pumpWidget(
        MaterialApp(
          home: CodexShell(
            client: fake,
            chatBuilder: (context, thread, {initialMessage}) {
              built++;
              return Text('chat:${thread['id']}:$initialMessage');
            },
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(listed, greaterThanOrEqualTo(1));
      expect(find.text('我们要做什么？'), findsOneWidget);
      await tester.enterText(find.byType(TextField), 'do the thing');
      await tester.tap(find.byIcon(Icons.arrow_upward));
      await tester.pumpAndSettle();
      expect(created, 1);
      expect(find.text('chat:th-new:do the thing'), findsOneWidget);
      expect(built, 1);
    });

    testWidgets('selecting a thread builds its chat', (tester) async {
      tester.view.physicalSize = const Size(1200, 800);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(() {
        tester.view.resetPhysicalSize();
        tester.view.resetDevicePixelRatio();
      });
      final fake = FakeNmpClient();
      fake.handlers['thread/list'] = (_) => {
        'threads': [
          {'id': 'a', 'title': 'Alpha', 'project_id': 'p1', 'last_seq': 1},
          {'id': 'b', 'title': 'Beta', 'project_id': 'p1', 'last_seq': 2},
        ],
      };
      final builtIds = <String>[];
      await tester.pumpWidget(
        MaterialApp(
          home: CodexShell(
            client: fake,
            chatBuilder: (context, thread, {initialMessage}) {
              builtIds.add(thread['id'].toString());
              return Text('chat:${thread['id']}');
            },
          ),
        ),
      );
      await tester.pumpAndSettle();
      await tester.tap(find.text('Beta').first);
      await tester.pumpAndSettle();
      expect(builtIds.last, 'b');
      expect(find.text('chat:b'), findsOneWidget);
    });

    testWidgets('submit mounts the chat even when thread/list lags behind', (
      tester,
    ) async {
      final fake = FakeNmpClient();
      // The list never contains the new thread (stale/filtered view).
      fake.handlers['thread/list'] = (_) => {'threads': []};
      fake.handlers['thread/create'] = (_) => {
        'id': 'th-lag',
        'project_id': 'default',
        'title': 'New thread',
      };
      await tester.pumpWidget(
        MaterialApp(
          home: CodexShell(
            client: fake,
            chatBuilder: (context, thread, {initialMessage}) =>
                Text('chat:${thread['id']}:$initialMessage'),
          ),
        ),
      );
      await tester.pumpAndSettle();
      await tester.enterText(find.byType(TextField), 'lagging send');
      await tester.tap(find.byIcon(Icons.arrow_upward));
      await tester.pumpAndSettle();
      // Local fallback keeps the new thread so the pending message survives.
      expect(find.text('chat:th-lag:lagging send'), findsOneWidget);
    });

    testWidgets('adds an existing directory as a workspace', (tester) async {
      tester.view.physicalSize = const Size(1200, 800);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(() {
        tester.view.resetPhysicalSize();
        tester.view.resetDevicePixelRatio();
      });
      final fake = FakeNmpClient();
      final workspaces = <Map<String, dynamic>>[
        {
          'id': 'default',
          'name': 'default',
          'path': 'C:/main',
          'trusted': true,
          'linked': false,
        },
      ];
      fake.handlers['thread/list'] = (_) => {'threads': []};
      fake.handlers['workspace/list'] = (_) => {
        'workspaces': workspaces
            .map((w) => Map<String, dynamic>.from(w))
            .toList(),
      };
      Map<String, dynamic>? addParams;
      fake.handlers['workspace/add'] = (p) {
        addParams = Map<String, dynamic>.from(p);
        final ws = {
          'id': 'docs',
          'name': (p['name']?.toString() ?? '').isEmpty ? 'docs' : p['name'],
          'path': p['path'],
          'linked': true,
          'trusted': false,
        };
        workspaces.add(ws);
        return {'workspace': ws};
      };
      await tester.pumpWidget(
        MaterialApp(
          home: CodexShell(
            client: fake,
            pickDirectory: () async => r'C:\Project\docs',
            chatBuilder: (context, thread, {initialMessage}) =>
                Text('chat:${thread['id']}'),
          ),
        ),
      );
      await tester.pumpAndSettle();
      await tester.tap(find.byTooltip('添加工作区'));
      await tester.pumpAndSettle();
      expect(find.text('添加工作区'), findsWidgets);
      await tester.tap(find.text('添加现有目录'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('选择目录'));
      await tester.pumpAndSettle();
      await tester.tap(find.text('添加'));
      await tester.pumpAndSettle();
      expect(addParams?['path'], r'C:\Project\docs');
      expect(addParams?['name'], 'docs');
      expect(find.text('目录'), findsOneWidget);
    });

    testWidgets('thread/updated event refreshes the sidebar title', (
      tester,
    ) async {
      tester.view.physicalSize = const Size(1200, 800);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(() {
        tester.view.resetPhysicalSize();
        tester.view.resetDevicePixelRatio();
      });
      final fake = FakeNmpClient();
      fake.handlers['thread/list'] = (_) => {
        'threads': [
          {
            'id': 'a',
            'title': 'New thread',
            'project_id': 'default',
            'last_seq': 1,
          },
        ],
      };
      fake.handlers['workspace/list'] = (_) => {
        'workspaces': [
          {
            'id': 'default',
            'name': 'default',
            'path': 'C:/main',
            'trusted': true,
          },
        ],
      };
      await tester.pumpWidget(
        MaterialApp(
          home: CodexShell(
            client: fake,
            chatBuilder: (context, thread, {initialMessage}) =>
                Text('chat:${thread['id']}'),
          ),
        ),
      );
      await tester.pumpAndSettle();
      expect(find.text('New thread'), findsWidgets);
      fake.emit({
        '__method': 'thread/updated',
        'thread_id': 'a',
        'title': '修复登录跳转',
        'thread': {
          'id': 'a',
          'title': '修复登录跳转',
          'project_id': 'default',
          'last_seq': 1,
        },
      });
      await tester.pumpAndSettle();
      expect(find.text('修复登录跳转'), findsWidgets);
      expect(find.text('New thread'), findsNothing);
    });

    testWidgets(
      'new chat button stays in draft without creating blank threads until submit',
      (tester) async {
        tester.view.physicalSize = const Size(1200, 800);
        tester.view.devicePixelRatio = 1.0;
        addTearDown(() {
          tester.view.resetPhysicalSize();
          tester.view.resetDevicePixelRatio();
        });
        final fake = FakeNmpClient();
        final serverThreads = <Map<String, dynamic>>[
          {
            'id': 'th-existing',
            'title': 'Existing',
            'project_id': 'default',
            'last_seq': 2,
          },
        ];
        fake.handlers['thread/list'] = (_) => {
          'threads': serverThreads
              .map((e) => Map<String, dynamic>.from(e))
              .toList(),
        };
        var createCalls = 0;
        fake.handlers['thread/create'] = (_) {
          createCalls++;
          final th = {
            'id': 'th-$createCalls',
            'title': 'New thread',
            'project_id': 'default',
            'last_seq': 0,
          };
          serverThreads.add(th);
          return Map<String, dynamic>.from(th);
        };
        var draftBuilds = 0;
        await tester.pumpWidget(
          MaterialApp(
            home: CodexShell(
              client: fake,
              chatBuilder: (context, thread, {initialMessage}) =>
                  Text('chat:${thread['id']}'),
              draftChatBuilder: (context, ensureThread, workspacePicker) {
                draftBuilds++;
                return Column(
                  children: [
                    const Text('draft-view'),
                    TextButton(
                      onPressed: () async {
                        await ensureThread();
                      },
                      child: const Text('send-draft'),
                    ),
                  ],
                );
              },
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.text('draft-view'), findsOneWidget);
        expect(createCalls, 0);

        // Repeatedly tapping 新聊天 on a blank draft creates zero threads.
        await tester.tap(find.text('新聊天'));
        await tester.pumpAndSettle();
        await tester.tap(find.byIcon(Icons.edit_square).first);
        await tester.pumpAndSettle();
        expect(createCalls, 0);

        // Selecting an existing thread then tapping 新聊天 returns to draft
        // without creating a blank thread.
        await tester.tap(find.text('Existing').first);
        await tester.pumpAndSettle();
        expect(find.text('chat:th-existing'), findsOneWidget);
        await tester.tap(find.text('新聊天'));
        await tester.pumpAndSettle();
        expect(createCalls, 0);

        // Actually sending content promotes the draft (calls thread/create once).
        await tester.tap(find.text('send-draft'));
        await tester.pumpAndSettle();
        expect(createCalls, 1);

        // Clicking 新聊天 after sending starts a fresh draft widget.
        final beforeBuilds = draftBuilds;
        await tester.tap(find.text('新聊天'));
        await tester.pumpAndSettle();
        expect(createCalls, 1);
        expect(draftBuilds, greaterThan(beforeBuilds));
      },
    );

    testWidgets(
      'ChatPage restores recent_models and per-thread model across restarts',
      (tester) async {
        final fake = FakeNmpClient();
        fake.handlers['provider/list'] = (_) => {
          'providers': [
            {
              'id': 'anthropic',
              'models': ['claude-sonnet-4'],
            },
            {
              'id': 'deepseek',
              'models': ['deepseek-chat', 'deepseek-reasoner'],
            },
          ],
        };
        fake.handlers['config/read'] = (p) {
          if (p['thread_id'] == 'th-saved') {
            return {
              'config': {
                'profiles': {
                  'default': {
                    'provider': 'anthropic',
                    'model': 'claude-sonnet-4',
                  },
                },
              },
            };
          }
          return {
            'config': {
              'recent_models': [
                {'provider': 'deepseek', 'model': 'deepseek-reasoner'},
              ],
            },
          };
        };

        // Draft / new conversation inherits persisted recent_models instead of
        // resetting to the first provider's first model.
        await tester.pumpWidget(
          MaterialApp(
            home: ChatPage(client: fake, thread: const {}),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.text('deepseek / deepseek-reasoner'), findsOneWidget);

        // Opening an existing thread restores its own persisted model.
        await tester.pumpWidget(
          MaterialApp(
            home: ChatPage(
              client: fake,
              thread: const {'id': 'th-saved', 'title': 'Saved'},
            ),
          ),
        );
        await tester.pumpAndSettle();
        expect(find.text('anthropic / claude-sonnet-4'), findsOneWidget);

        // Switching model persists both global recent_models and thread profile.
        await tester.tap(find.text('anthropic / claude-sonnet-4'));
        await tester.pumpAndSettle();
        await tester.tap(find.text('deepseek-chat'));
        await tester.pumpAndSettle();
        expect(find.text('deepseek / deepseek-chat'), findsOneWidget);

        final writes = fake.requests
            .where((r) => r['method'] == 'config/write')
            .toList();
        expect(
          writes.any(
            (r) =>
                (r['params'] as Map)['scope'] == 'global' &&
                (((r['params'] as Map)['patch'] as Map)['recent_models']
                        as List)
                    .first['model'] ==
                    'deepseek-chat',
          ),
          isTrue,
        );
        expect(
          writes.any(
            (r) =>
                (r['params'] as Map)['scope'] == 'thread' &&
                (r['params'] as Map)['thread_id'] == 'th-saved',
          ),
          isTrue,
        );
      },
    );

    testWidgets(
      'SettingsPage toggling one switch does not disable others or reload page',
      (tester) async {
        final fake = FakeNmpClient();
        fake.handlers['config/read'] = (_) => {
          'config': {
            'permissions': {'mode': 'ask'},
            'memory': {'enabled': true},
            'mcp': {
              'servers': {
                'alpha': {'enabled': true},
                'beta': {'enabled': false},
              },
            },
          },
        };
        fake.handlers['mcp/list'] = (_) => {
          'servers': [
            {'server': 'alpha', 'status': 'connected'},
            {'server': 'beta', 'status': 'disabled'},
          ],
        };
        await tester.pumpWidget(
          MaterialApp(home: SettingsPage(client: fake)),
        );
        await tester.pumpAndSettle();

        // Navigate to 功能开关 (Features) where memory + MCP switches coexist.
        await tester.tap(find.text('功能开关'));
        await tester.pumpAndSettle();

        final memFinder = find.byKey(const ValueKey('switch-memory'));
        final alphaFinder = find.byKey(const ValueKey('switch-feature-mcp-alpha'));
        final betaFinder = find.byKey(const ValueKey('switch-feature-mcp-beta'));

        expect(tester.widget<SwitchListTile>(memFinder).value, isTrue);
        expect(tester.widget<SwitchListTile>(alphaFinder).value, isTrue);
        expect(tester.widget<SwitchListTile>(betaFinder).value, isFalse);

        // Toggle alpha off: must not show loading spinner or alter memory/beta.
        await tester.tap(alphaFinder);
        await tester.pump();
        expect(find.byKey(const ValueKey('settings-loading')), findsNothing);
        expect(tester.widget<SwitchListTile>(memFinder).onChanged, isNotNull);
        expect(tester.widget<SwitchListTile>(betaFinder).onChanged, isNotNull);
        await tester.pumpAndSettle();
        expect(find.byKey(const ValueKey('settings-loading')), findsNothing);
        expect(tester.widget<SwitchListTile>(memFinder).value, isTrue);
        expect(tester.widget<SwitchListTile>(betaFinder).value, isFalse);
      },
    );
  });
}
