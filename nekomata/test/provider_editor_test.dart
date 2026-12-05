import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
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
}

void main() {
  Future<void> scrollToSave(WidgetTester tester) async {
    // The dialog ListView builds lazily: scroll until the footer exists.
    await tester.scrollUntilVisible(
      find.text('保存'),
      300,
      scrollable: find.byType(Scrollable).first,
    );
    await tester.pumpAndSettle();
  }

  group('ProviderEditorDialog', () {
    testWidgets('empty save shows name error, no NMP calls', (tester) async {
      final fake = FakeNmpClient();
      await tester.pumpWidget(
        MaterialApp(
          home: ProviderEditorDialog(client: fake, takenIds: const {}),
        ),
      );
      await tester.pumpAndSettle();
      await scrollToSave(tester);
      await tester.tap(find.text('保存'));
      await tester.pumpAndSettle();
      expect(find.textContaining('请填写名称'), findsOneWidget);
      expect(
        fake.requests.where((r) => r['method'] == 'provider/save'),
        isEmpty,
      );
    });

    testWidgets('save posts provider/save plus persisted secret', (
      tester,
    ) async {
      final fake = FakeNmpClient();
      Map<String, dynamic>? saved;
      fake.handlers['provider/save'] = (p) {
        saved = (p['config'] as Map).cast<String, dynamic>();
        expect(p['provider_id'], 'myprov');
        return {'version': 3};
      };
      fake.handlers['provider/setSecret'] = (_) => {'ok': true};

      var popped = false;
      await tester.pumpWidget(
        MaterialApp(
          home: Builder(
            builder: (ctx) => TextButton(
              onPressed: () async {
                final ok = await showDialog<bool>(
                  context: ctx,
                  builder: (_) => Dialog(
                    child: ProviderEditorDialog(
                      client: fake,
                      takenIds: const {},
                    ),
                  ),
                );
                popped = ok == true;
              },
              child: const Text('open'),
            ),
          ),
        ),
      );
      await tester.tap(find.text('open'));
      await tester.pumpAndSettle();

      await tester.enterText(
        find.byKey(const ValueKey('provider-id')),
        'myprov',
      );
      await tester.enterText(
        find.byKey(const ValueKey('provider-base-url')),
        'https://api.example.com/v1',
      );
      await tester.enterText(
        find.byKey(const ValueKey('provider-api-key')),
        'sk-123',
      );
      await tester.enterText(
        find.byKey(const ValueKey('provider-model-id-0')),
        'm1',
      );
      await tester.enterText(
        find.byKey(const ValueKey('provider-model-context-0')),
        '64000',
      );
      await scrollToSave(tester);
      await tester.tap(find.text('保存'));
      await tester.pumpAndSettle();

      expect(popped, isTrue);
      expect(saved!['api_type'], isNotEmpty);
      expect(saved!['base_url'], 'https://api.example.com/v1');
      expect((saved!['models'] as Map)['m1']['context'], 64000);
      expect((saved!['auth'] as Map)['secret_ref'], 'secret://myprov');

      final secrets = fake.requests
          .where((r) => r['method'] == 'provider/setSecret')
          .toList();
      expect(secrets, hasLength(1));
      final sp = secrets.single['params'] as Map;
      expect(sp['name'], 'myprov');
      expect(sp['value'], 'sk-123');
      expect(sp['persist'], isTrue);
    });

    testWidgets('fetch models appends discovered rows', (tester) async {
      final fake = FakeNmpClient();
      fake.handlers['provider/fetchModels'] = (_) => {
        'models': ['a', 'b'],
        'count': 2,
      };
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: ProviderEditorDialog(client: fake, takenIds: const {}),
          ),
        ),
      );
      await tester.pumpAndSettle();
      await tester.enterText(
        find.byKey(const ValueKey('provider-base-url')),
        'https://api.example.com/v1',
      );
      await tester.tap(find.text('获取模型列表'));
      await tester.pumpAndSettle();
      final fetches = fake.requests
          .where((r) => r['method'] == 'provider/fetchModels')
          .toList();
      expect(fetches, hasLength(1));
      // Placeholder empty row is replaced by the two discovered models.
      expect(find.byKey(const ValueKey('provider-model-id-0')), findsOneWidget);
      expect(find.byKey(const ValueKey('provider-model-id-1')), findsOneWidget);
      expect(find.textContaining('新增 2 个'), findsOneWidget);
    });

    testWidgets('duplicate name blocked for new provider', (tester) async {
      final fake = FakeNmpClient();
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: ProviderEditorDialog(client: fake, takenIds: {'taken'}),
          ),
        ),
      );
      await tester.pumpAndSettle();
      await tester.enterText(
        find.byKey(const ValueKey('provider-id')),
        'taken',
      );
      await tester.enterText(
        find.byKey(const ValueKey('provider-base-url')),
        'https://api.example.com/v1',
      );
      await tester.enterText(
        find.byKey(const ValueKey('provider-api-key')),
        'sk-1',
      );
      await tester.enterText(
        find.byKey(const ValueKey('provider-model-id-0')),
        'm',
      );
      await scrollToSave(tester);
      await tester.tap(find.text('保存'));
      await tester.pumpAndSettle();
      expect(find.textContaining('名称已存在'), findsOneWidget);
      expect(
        fake.requests.where((r) => r['method'] == 'provider/save'),
        isEmpty,
      );
    });
  });

  group('SettingsPage providers section', () {
    void tallSurface(WidgetTester tester) {
      tester.view.physicalSize = const Size(800, 2400);
      tester.view.devicePixelRatio = 1.0;
      addTearDown(() {
        tester.view.resetPhysicalSize();
        tester.view.resetDevicePixelRatio();
      });
    }

    Map<String, dynamic> configWithProvider() => {
      'config': {
        'permissions': {'mode': 'ask'},
        'profiles': {
          'default': {'provider': 'myprov', 'model': 'm1'},
        },
        'memory': {'enabled': true},
        'mcp': {'servers': {}},
        'providers': {
          'myprov': {
            'api_type': 'openai-chat',
            'base_url': 'https://api.example.com/v1',
            'auth': {'secret_ref': 'secret://myprov'},
            'models': {
              'm1': {'context': 64000},
            },
          },
        },
      },
    };

    testWidgets('lists configured provider with edit and delete', (
      tester,
    ) async {
      tallSurface(tester);
      final fake = FakeNmpClient();
      fake.handlers['config/read'] = (_) => configWithProvider();
      fake.handlers['provider/list'] = (_) => {
        'providers': [
          {
            'id': 'myprov',
            'models': ['m1'],
          },
        ],
      };
      fake.handlers['mcp/list'] = (_) => {'servers': []};
      await tester.pumpWidget(MaterialApp(home: SettingsPage(client: fake)));
      await tester.pumpAndSettle();
      await tester.tap(find.text('提供商').first);
      await tester.pumpAndSettle();
      // Left nav entry + right-pane title + card section header.
      expect(find.text('提供商'), findsNWidgets(3));
      expect(find.textContaining('1 个模型'), findsOneWidget);
      expect(find.byIcon(Icons.edit_outlined), findsOneWidget);
      expect(find.byIcon(Icons.delete_outline), findsWidgets);
    });

    testWidgets('delete asks confirm then calls provider/delete', (
      tester,
    ) async {
      tallSurface(tester);
      final fake = FakeNmpClient();
      fake.handlers['config/read'] = (_) => configWithProvider();
      fake.handlers['provider/list'] = (_) => {
        'providers': [
          {
            'id': 'myprov',
            'models': ['m1'],
          },
        ],
      };
      fake.handlers['mcp/list'] = (_) => {'servers': []};
      fake.handlers['provider/delete'] = (_) => {'ok': true, 'version': 4};
      await tester.pumpWidget(MaterialApp(home: SettingsPage(client: fake)));
      await tester.pumpAndSettle();
      await tester.tap(find.text('提供商').first);
      await tester.pumpAndSettle();
      // The provider-row delete icon (first delete_outline on the page may be
      // a model-row icon; tap the provider section's row action instead).
      await tester.tap(find.byIcon(Icons.delete_outline).first);
      await tester.pumpAndSettle();
      // Either the confirm dialog or the editor model-row delete fired; only
      // the provider confirm dialog contains this title.
      if (find.textContaining('删除 myprov').evaluate().isEmpty) {
        // Tapped a model-row icon inside a closed editor — fail loudly.
        fail('provider delete confirm dialog did not open');
      }
      await tester.tap(find.widgetWithText(FilledButton, '删除'));
      await tester.pumpAndSettle();
      final dels = fake.requests
          .where((r) => r['method'] == 'provider/delete')
          .toList();
      expect(dels, hasLength(1));
      expect((dels.single['params'] as Map)['provider_id'], 'myprov');
    });
  });
}
