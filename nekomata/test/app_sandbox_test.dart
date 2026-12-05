import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:nekomata/app_sandbox.dart';

Map<String, dynamic> validEvent() => {
  'server': 'docs',
  'uri': 'ui://guide',
  'mime': 'text/html',
  'sha256': 'e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855',
  'size': 1234,
  'csp': "default-src 'none'",
};

void main() {
  group('validateAppAdvert', () {
    test('valid advert passes', () {
      final v = validateAppAdvert(validEvent());
      expect(v.ok, isTrue);
      expect(v.reasons, isEmpty);
    });

    test('each violation is rejected with reasons', () {
      final bad = <String, Map<String, dynamic>>{
        'scheme': {...validEvent(), 'uri': 'https://evil.ex/x'},
        'missing-scheme': {...validEvent(), 'uri': 'notauri'},
        'empty-server': {...validEvent(), 'server': ''},
        'mime': {...validEvent(), 'mime': 'text/plain'},
        'mime-params': {...validEvent(), 'mime': 'TEXT/HTML; charset=utf-8'},
        'hash': {...validEvent(), 'sha256': 'xyz'},
        'size': {...validEvent(), 'size': -1},
        'huge': {...validEvent(), 'size': maxAppStageBytes + 1},
        'csp': {...validEvent(), 'csp': "default-src 'self'"},
        'no-csp': {...validEvent(), 'csp': ''},
      };
      // mime with params stays valid (checked separately below).
      bad.remove('mime-params');
      for (final entry in bad.entries) {
        expect(validateAppAdvert(entry.value).ok, isFalse, reason: entry.key);
        expect(
          validateAppAdvert(entry.value).reasons,
          isNotEmpty,
          reason: entry.key,
        );
      }
      expect(
        validateAppAdvert({...validEvent(), 'mime': 'TEXT/HTML; charset=utf-8'})
            .ok,
        isTrue,
      );
    });

    test('advertFromEvent round-trips valid, null on invalid', () {
      final a = advertFromEvent(validEvent());
      expect(a, isNotNull);
      expect(a!.uri, 'ui://guide');
      expect(a.mime, 'text/html');
      expect(advertFromEvent({...validEvent(), 'uri': 'https://x/'}), isNull);
    });

    test('appChatItem routes valid vs blocked', () {
      expect(appChatItem(validEvent())['kind'], 'mcp_app_valid');
      final blocked = appChatItem({...validEvent(), 'mime': 'text/plain'});
      expect(blocked['kind'], 'mcp_app_blocked');
      expect((blocked['payload'] as Map)['reasons'], isNotEmpty);
    });
  });

  group('cards', () {
    testWidgets('valid card shows metadata, no payload execution', (
      tester,
    ) async {
      final a = advertFromEvent(validEvent())!;
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(body: McpAppCard(app: a)),
        ),
      );
      expect(find.textContaining('ui://guide'), findsOneWidget);
      expect(find.textContaining('docs'), findsOneWidget);
      // The HTML body itself is never part of the card.
      expect(find.textContaining('<b>'), findsNothing);
    });

    testWidgets('warning card lists reasons', (tester) async {
      await tester.pumpWidget(
        const MaterialApp(
          home: Scaffold(
            body: AppWarningCard(
              reasons: ['mime must be text/html'],
              rawUri: 'https://x/',
            ),
          ),
        ),
      );
      expect(find.text('Blocked app resource'), findsOneWidget);
      await tester.tap(find.text('Blocked app resource'));
      await tester.pumpAndSettle();
      expect(find.text('mime must be text/html'), findsOneWidget);
    });
  });
}
