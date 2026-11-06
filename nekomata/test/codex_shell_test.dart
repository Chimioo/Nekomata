import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:nekomata/codex_shell.dart';
import 'package:nekomata/main.dart';
import 'package:nekomata/nmp_client.dart';
import 'package:nekomata/settings_page.dart';

class FakeNmpClient implements NmpClientBase {
  final List<Map<String, dynamic>> requests = [];
  final Map<String, Map<String, dynamic> Function(Map<String, dynamic>)> handlers = {};
  final StreamController<Map<String, dynamic>> _events =
      StreamController<Map<String, dynamic>>.broadcast();

  @override
  Stream<Map<String, dynamic>> get events => _events.stream;

  @override
  Future<Map<String, dynamic>> request(String method,
      [Map<String, dynamic> params = const {}]) async {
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
      await tester.pumpWidget(MaterialApp(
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
      ));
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
      await tester.pumpWidget(MaterialApp(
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
      ));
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
      await tester.pumpWidget(MaterialApp(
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
      ));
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
      await tester.pumpWidget(MaterialApp(
        home: Scaffold(
          body: CodexEmptyState(
            hasThreads: true,
            onNew: () => news++,
            onSubmit: got.add,
          ),
        ),
      ));
      expect(find.text('我们要做什么？'), findsOneWidget);
      expect(find.text('或从左侧选择一个已有对话继续'), findsOneWidget);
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
      await tester.pumpWidget(MaterialApp(
        home: Scaffold(
          body: CodexEmptyState(
            hasThreads: false,
            onNew: () {},
            onSubmit: (_) => calls++,
          ),
        ),
      ));
      await tester.enterText(find.byType(TextField), '   ');
      await tester.tap(find.byIcon(Icons.arrow_upward));
      await tester.pumpAndSettle();
      expect(calls, 0);
      expect(find.text('或从左侧选择一个已有对话继续'), findsNothing);
    });
  });

  group('CodexStatusPill', () {
    testWidgets('idle / working / waiting labels', (tester) async {
      await tester.pumpWidget(const MaterialApp(
        home: Scaffold(body: CodexStatusPill(busy: false, waitingApproval: false)),
      ));
      expect(find.text('Idle'), findsOneWidget);

      await tester.pumpWidget(const MaterialApp(
        home: Scaffold(body: CodexStatusPill(busy: true, waitingApproval: false)),
      ));
      await tester.pumpAndSettle();
      expect(find.text('Working…'), findsOneWidget);

      await tester.pumpWidget(const MaterialApp(
        home: Scaffold(body: CodexStatusPill(busy: true, waitingApproval: true)),
      ));
      await tester.pumpAndSettle();
      expect(find.text('Waiting for approval'), findsOneWidget);
    });
  });

  group('CodexApprovalCard', () {
    testWidgets('allow and deny report id plus decision', (tester) async {
      final calls = <List<dynamic>>[];
      await tester.pumpWidget(MaterialApp(
        home: Scaffold(
          body: CodexApprovalCard(
            approvalId: 'ap-1',
            title: 'shell',
            summary: 'rm -rf /tmp/x',
            onDecide: (id, allow) => calls.add([id, allow]),
          ),
        ),
      ));
      expect(find.text('shell'), findsOneWidget);
      expect(find.text('rm -rf /tmp/x'), findsOneWidget);
      await tester.tap(find.text('Deny'));
      await tester.pumpAndSettle();
      expect(calls, [
        ['ap-1', false]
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

    testWidgets('toggles round-trip config/read|write, roster both casings', (tester) async {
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
              {'ID': 'deepseek', 'Models': ['deepseek-chat']},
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
      // Provider names render twice now: model-card picker + roster below.
      expect(find.text('deepseek'), findsNWidgets(2));
      expect(find.text('deepseek-chat'), findsNWidgets(2));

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
      final writes = fake.requests.where((r) => r['method'] == 'config/write').toList();
      expect(writes, hasLength(3));
      expect((writes[1]['params'] as Map)['patch'], {
        'permissions': {'mode': 'yolo'}
      });
    });

    testWidgets('lowercase provider keys also render', (tester) async {
      tallSurface(tester);
      final fake = FakeNmpClient();
      fake.handlers['config/read'] = (_) => {
            'config': {
              'permissions': {'mode': 'yolo'},
            },
          };
      fake.handlers['provider/list'] = (_) => {
            'providers': [
              {'id': 'openai', 'models': ['gpt-4o', 'o1']},
            ],
          };
      await tester.pumpWidget(MaterialApp(home: SettingsPage(client: fake)));
      await tester.pumpAndSettle();
      expect(find.textContaining('permissions.mode = yolo'), findsOneWidget);
      expect(find.text('openai'), findsNWidgets(2));
      expect(find.text('gpt-4o, o1'), findsOneWidget);
    });

    Map<String, dynamic> settingsConfig() => {
          'config': {
            'permissions': {'mode': 'ask'},
            'profiles': {
              'default': {'provider': 'deepseek', 'model': 'deepseek-chat'},
            },
            'memory': {'enabled': true},
            'mcp': {
              'servers': {
                'docs': {'enabled': true},
              },
            },
          },
        };

    void stubProviders(FakeNmpClient fake) {
      fake.handlers['provider/list'] = (_) => {
            'providers': [
              {'id': 'deepseek', 'models': ['deepseek-chat', 'deepseek-reasoner']},
              {'id': 'openai', 'models': ['gpt-4o']},
            ],
          };
    }

    void stubMcpList(FakeNmpClient fake) {
      fake.handlers['mcp/list'] = (_) => {
            'servers': [
              {'server': 'docs', 'status': 'ready', 'enabled': true},
            ],
          };
    }

    testWidgets('model default shows, tests and saves', (tester) async {
      tallSurface(tester);
      final fake = FakeNmpClient();
      fake.handlers['config/read'] = (_) => settingsConfig();
      stubProviders(fake);
      stubMcpList(fake);
      Map<String, dynamic>? savedPatch;
      fake.handlers['config/write'] = (p) {
        savedPatch = (p['patch'] as Map).cast<String, dynamic>();
        return {'version': 3};
      };
      fake.handlers['provider/test'] = (p) => {'ok': true, 'family': 'deepseek'};
      await tester.pumpWidget(MaterialApp(home: SettingsPage(client: fake)));
      await tester.pumpAndSettle();
      expect(find.text('deepseek / deepseek-chat'), findsOneWidget);

      // Test uses the seeded (default) selection.
      await tester.tap(find.text('测试连接'));
      await tester.pumpAndSettle();
      final tests = fake.requests.where((r) => r['method'] == 'provider/test').toList();
      expect(tests, hasLength(1));
      expect((tests.single['params'] as Map)['provider_id'], 'deepseek');
      expect((tests.single['params'] as Map)['model'], 'deepseek-chat');
      expect(find.textContaining('连接成功'), findsOneWidget);

      // Switch provider via dropdown, then save persists profiles.default.
      await tester.tap(find.byKey(const ValueKey('provider-deepseek')));
      await tester.pumpAndSettle();
      // 'openai' now appears twice: roster row + open menu item (overlay last).
      expect(find.text('openai'), findsNWidgets(2));
      await tester.tap(find.text('openai').last);
      await tester.pumpAndSettle();
      await tester.tap(find.text('保存为默认'));
      await tester.pumpAndSettle();
      expect(savedPatch, {
        'profiles': {
          'default': {'provider': 'openai', 'model': 'gpt-4o'}
        }
      });
      expect(find.text('openai / gpt-4o'), findsOneWidget);
    });

    testWidgets('memory toggle writes config and flips', (tester) async {
      tallSurface(tester);
      final fake = FakeNmpClient();
      fake.handlers['config/read'] = (_) => settingsConfig();
      stubProviders(fake);
      stubMcpList(fake);
      final writes = <Map<String, dynamic>>[];
      fake.handlers['config/write'] = (p) {
        writes.add((p['patch'] as Map).cast<String, dynamic>());
        return {'version': 3};
      };
      await tester.pumpWidget(MaterialApp(home: SettingsPage(client: fake)));
      await tester.pumpAndSettle();
      await tester.tap(find.text('记忆'));
      await tester.pumpAndSettle();
      expect(writes, hasLength(1));
      expect(writes.single, {
        'memory': {'enabled': false}
      });
    });

    testWidgets('mcp toggle applies live then persists; failure reverts', (tester) async {
      tallSurface(tester);
      final fake = FakeNmpClient();
      fake.handlers['config/read'] = (_) => settingsConfig();
      stubProviders(fake);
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
      await tester.tap(find.text('docs'));
      await tester.pumpAndSettle();
      final live = fake.requests.where((r) => r['method'] == 'mcp/setEnabled').toList();
      expect(live, hasLength(1));
      expect((live.single['params'] as Map)['server'], 'docs');
      expect((live.single['params'] as Map)['enabled'], isFalse);
      expect(writes.single, {
        'mcp': {
          'servers': {
            'docs': {'enabled': false}
          }
        }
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
      stubProviders(fake);
      await tester.pumpWidget(MaterialApp(home: SettingsPage(client: fake)));
      await tester.pumpAndSettle();
      expect(find.text('暂无 MCP 服务器'), findsOneWidget);
    });
  });

  group('ChatPage inline approvals', () {
    testWidgets('request shows card, allow responds and clears', (tester) async {
      final fake = FakeNmpClient();
      await tester.pumpWidget(MaterialApp(
        home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 't'}),
      ));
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
      final responds = fake.requests.where((r) => r['method'] == 'approval/respond').toList();
      expect(responds, hasLength(1));
      expect((responds.single['params'] as Map)['approval_id'], 'ap-9');
      expect((responds.single['params'] as Map)['decision'], 'allow');
      expect(find.byKey(const ValueKey('approval-ap-9')), findsNothing);
    });

    testWidgets('deny responds deny, resolved event clears', (tester) async {
      final fake = FakeNmpClient();
      await tester.pumpWidget(MaterialApp(
        home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 't'}),
      ));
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
    testWidgets('default send omits provider/model keys', (tester) async {
      final fake = FakeNmpClient();
      fake.handlers['provider/list'] = (_) => {
            'providers': [
              {'ID': 'p1', 'Models': ['m1', 'm2']},
            ],
          };
      await tester.pumpWidget(MaterialApp(
        home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 't'}),
      ));
      await tester.pumpAndSettle();
      expect(find.textContaining('Default model'), findsOneWidget);
      await tester.enterText(find.byType(TextField).first, 'hello');
      await tester.testTextInput.receiveAction(TextInputAction.done);
      await tester.pumpAndSettle();
      final starts = fake.requests.where((r) => r['method'] == 'turn/start').toList();
      expect(starts, hasLength(1));
      final params = starts.single['params'] as Map;
      expect(params.containsKey('provider_id'), isFalse);
      expect(params.containsKey('model'), isFalse);
    });

    testWidgets('picked model is included in turn/start', (tester) async {
      final fake = FakeNmpClient();
      fake.handlers['provider/list'] = (_) => {
            'providers': [
              {'id': 'p1', 'models': ['m1', 'm2']},
            ],
          };
      await tester.pumpWidget(MaterialApp(
        home: ChatPage(client: fake, thread: {'id': 'th-1', 'title': 't'}),
      ));
      await tester.pumpAndSettle();
      await tester.tap(find.textContaining('Default model'));
      await tester.pumpAndSettle();
      expect(find.text('m2'), findsOneWidget);
      await tester.tap(find.text('m2'));
      await tester.pumpAndSettle();
      expect(find.text('p1 / m2'), findsOneWidget);
      await tester.enterText(find.byType(TextField).first, 'hi with model');
      await tester.testTextInput.receiveAction(TextInputAction.done);
      await tester.pumpAndSettle();
      final starts = fake.requests.where((r) => r['method'] == 'turn/start').toList();
      expect(starts, hasLength(1));
      final params = starts.single['params'] as Map;
      expect(params['provider_id'], 'p1');
      expect(params['model'], 'm2');
    });
  });

  group('CodexShell', () {
    testWidgets('empty threads show composer, submit creates thread', (tester) async {
      final fake = FakeNmpClient();
      var listed = 0;
      final serverThreads = <Map<String, dynamic>>[];
      fake.handlers['thread/list'] = (_) {
        listed++;
        return {
          'threads': serverThreads.map((e) => Map<String, dynamic>.from(e)).toList(),
        };
      };
      var created = 0;
      fake.handlers['thread/create'] = (_) {
        created++;
        final th = {'id': 'th-new', 'project_id': 'default', 'title': 'New thread'};
        serverThreads.add(th);
        return Map<String, dynamic>.from(th);
      };
      var built = 0;
      await tester.pumpWidget(MaterialApp(
        home: CodexShell(
          client: fake,
          chatBuilder: (context, thread, {initialMessage}) {
            built++;
            return Text('chat:${thread['id']}:$initialMessage');
          },
        ),
      ));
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
      await tester.pumpWidget(MaterialApp(
        home: CodexShell(
          client: fake,
          chatBuilder: (context, thread, {initialMessage}) {
            builtIds.add(thread['id'].toString());
            return Text('chat:${thread['id']}');
          },
        ),
      ));
      await tester.pumpAndSettle();
      await tester.tap(find.text('Beta').first);
      await tester.pumpAndSettle();
      expect(builtIds.last, 'b');
      expect(find.text('chat:b'), findsOneWidget);
    });
  });
}
