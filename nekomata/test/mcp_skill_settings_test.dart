import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:nekomata/mcp_settings.dart';
import 'package:nekomata/nmp_client.dart';
import 'package:nekomata/settings_page.dart';
import 'package:nekomata/skill_settings.dart';

class _FakeNmpClient implements NmpClientBase {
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
}

void main() {
  void tallSurface(WidgetTester tester) {
    tester.view.physicalSize = const Size(1100, 1800);
    tester.view.devicePixelRatio = 1.0;
    addTearDown(() {
      tester.view.resetPhysicalSize();
      tester.view.resetDevicePixelRatio();
    });
  }

  group('SettingsPage MCP & Skill pages', () {
    testWidgets('shows separate MCP and Skill pages with OpenCode/pi features', (
      tester,
    ) async {
      tallSurface(tester);
      final fake = _FakeNmpClient();
      fake.handlers['config/read'] = (_) => {
        'config': {
          'permissions': {'mode': 'ask'},
          'memory': {'enabled': true},
          'mcp': {
            'servers': {
              'context7': {
                'transport': 'http',
                'url': 'https://mcp.context7.com/mcp',
                'enabled': true,
              },
            },
          },
          'skills': {
            'hot_reload': true,
            'max_catalog_entries': 32,
            'extra_roots': ['.pi/skills'],
          },
        },
      };
      fake.handlers['mcp/list'] = (_) => {
        'servers': [
          {
            'server': 'context7',
            'transport': 'http',
            'status': 'ready',
            'enabled': true,
            'tools': 2,
            'resources': 1,
            'prompts': 0,
          },
        ],
      };
      fake.handlers['skill/list'] = (_) => {
        'skills': [
          {
            'name': 'code-review',
            'scope': 'global',
            'path': '/home/.nekomata/skills/code-review',
            'description': 'Review PR changes',
            'enabled': true,
            'disable_model_invocation': true,
          },
        ],
      };
      fake.handlers['mcp/tool_list'] = (_) => {
        'tools': [
          {
            'server': 'context7',
            'name': 'resolve-library-id',
            'wire': 'mcp__context7__resolve_library_id',
            'description': 'Resolve library id',
            'schema': '{"type":"object"}',
          },
        ],
      };

      await tester.pumpWidget(MaterialApp(home: SettingsPage(client: fake)));
      await tester.pumpAndSettle();

      // Switch to dedicated MCP tab.
      await tester.tap(find.text('MCP'));
      await tester.pumpAndSettle();
      expect(find.text('MCP 服务器'), findsOneWidget);
      expect(find.text('添加 MCP'), findsOneWidget);
      expect(find.text('context7'), findsOneWidget);
      expect(find.textContaining('2 工具 · 1 资源 · 0 提示词'), findsOneWidget);

      // Open MCP Inspector.
      await tester.tap(find.byTooltip('检查工具/资源/提示词'));
      await tester.pumpAndSettle();
      expect(find.text('MCP 检查器 · context7'), findsOneWidget);
      expect(find.text('resolve-library-id'), findsOneWidget);
      await tester.tap(find.byIcon(Icons.close).first);
      await tester.pumpAndSettle();

      // Switch to dedicated Skill tab.
      await tester.tap(find.text('Skill'));
      await tester.pumpAndSettle();
      expect(find.text('Skill 引擎与扫描目录'), findsOneWidget);
      expect(find.text('新建 Skill'), findsOneWidget);
      expect(find.text('code-review'), findsOneWidget);
      expect(find.text('仅手动'), findsOneWidget);
      expect(find.text('.pi/skills'), findsOneWidget);

      // Toggle Skill enabled sends skill/setEnabled.
      fake.handlers['skill/setEnabled'] = (p) {
        expect(p['name'], 'code-review');
        expect(p['enabled'], false);
        return {'version': 2};
      };
      await tester.tap(find.byType(Switch).last);
      await tester.pumpAndSettle();
      expect(
        fake.requests.where((r) => r['method'] == 'skill/setEnabled'),
        hasLength(1),
      );
    });

    testWidgets('McpEditorDialog validates and posts mcp/save', (tester) async {
      tallSurface(tester);
      final fake = _FakeNmpClient();
      fake.handlers['mcp/save'] = (p) {
        expect(p['server'], 'my-mcp');
        final cfg = (p['config'] as Map).cast<String, dynamic>();
        expect(cfg['transport'], 'stdio');
        expect(cfg['command'], 'npx');
        return {'version': 3};
      };
      await tester.pumpWidget(
        MaterialApp(
          home: Builder(
            builder: (ctx) => TextButton(
              onPressed: () => showDialog<bool>(
                context: ctx,
                builder: (_) => Dialog(
                  child: McpEditorDialog(client: fake, takenIds: const {}),
                ),
              ),
              child: const Text('open'),
            ),
          ),
        ),
      );
      await tester.tap(find.text('open'));
      await tester.pumpAndSettle();

      await tester.enterText(find.byType(TextFormField).at(0), 'my-mcp');
      await tester.enterText(find.byType(TextFormField).at(1), 'npx');
      await tester.tap(find.text('保存并连接'));
      await tester.pumpAndSettle();

      expect(
        fake.requests.where((r) => r['method'] == 'mcp/save'),
        hasLength(1),
      );
    });

    testWidgets('SkillEditorDialog validates and posts skill/save', (
      tester,
    ) async {
      tallSurface(tester);
      final fake = _FakeNmpClient();
      fake.handlers['skill/save'] = (p) {
        expect(p['name'], 'my-skill');
        expect(p['scope'], 'global');
        final cfg = (p['config'] as Map).cast<String, dynamic>();
        expect(cfg['description'], 'Helpful skill');
        return {'ok': true};
      };
      await tester.pumpWidget(
        MaterialApp(
          home: Builder(
            builder: (ctx) => TextButton(
              onPressed: () => showDialog<bool>(
                context: ctx,
                builder: (_) => Dialog(child: SkillEditorDialog(client: fake)),
              ),
              child: const Text('open'),
            ),
          ),
        ),
      );
      await tester.tap(find.text('open'));
      await tester.pumpAndSettle();

      await tester.enterText(find.byType(TextFormField).at(0), 'my-skill');
      await tester.enterText(
        find.byType(TextFormField).at(1),
        'Helpful skill',
      );
      await tester.tap(find.text('保存 Skill'));
      await tester.pumpAndSettle();

      expect(
        fake.requests.where((r) => r['method'] == 'skill/save'),
        hasLength(1),
      );
    });
  });
}
