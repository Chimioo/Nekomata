import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:nekomata/composer_autocomplete.dart';
import 'package:nekomata/nmp_client.dart';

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
  group('detectAutocompleteTrigger', () {
    test('detects slash command only at start of prompt without spaces', () {
      expect(
        detectAutocompleteTrigger('/', 1),
        const AutocompleteTrigger(
          mode: AutocompleteMode.command,
          start: 0,
          end: 1,
          query: '',
        ),
      );
      expect(
        detectAutocompleteTrigger('  /com', 6),
        const AutocompleteTrigger(
          mode: AutocompleteMode.command,
          start: 2,
          end: 6,
          query: 'com',
        ),
      );
      expect(detectAutocompleteTrigger('/compact focus', 14), isNull);
      expect(detectAutocompleteTrigger('hello /help', 11), isNull);
    });

    test('detects @ mention on word boundary and ignores emails', () {
      expect(
        detectAutocompleteTrigger('@', 1),
        const AutocompleteTrigger(
          mode: AutocompleteMode.mention,
          start: 0,
          end: 1,
          query: '',
        ),
      );
      expect(
        detectAutocompleteTrigger('check @docs/gu', 14),
        const AutocompleteTrigger(
          mode: AutocompleteMode.mention,
          start: 6,
          end: 14,
          query: 'docs/gu',
        ),
      );
      expect(
        detectAutocompleteTrigger('(@ui://a', 8),
        const AutocompleteTrigger(
          mode: AutocompleteMode.mention,
          start: 1,
          end: 8,
          query: 'ui://a',
        ),
      );
      expect(detectAutocompleteTrigger('bob@example.com', 15), isNull);
      expect(detectAutocompleteTrigger('@docs/guide next', 16), isNull);
    });
  });

  group('filterSlashCommands & filterMentionResources', () {
    test('slash commands filter by prefix, alias, and description', () {
      expect(filterSlashCommands('').length, builtInSlashCommands.length);
      final st = filterSlashCommands('st');
      expect(st.map((e) => e.id), ['cmd:interrupt']);
      final com = filterSlashCommands('com');
      expect(com.first.id, 'cmd:compact');
      expect(com.first.autoSubmitOnEnter, isFalse);
    });

    test('mention resources filter by server/name, uri, and server directory', () {
      final resources = [
        {
          'server': 'docs',
          'name': 'guide',
          'uri': 'ui://guide',
          'description': 'Getting started',
        },
        {
          'server': 'git',
          'name': 'status',
          'uri': 'git://status',
          'description': 'Working tree',
        },
      ];
      final all = filterMentionResources('', resources);
      expect(all.any((e) => e.title == '@docs/guide'), isTrue);
      expect(all.any((e) => e.title == '@docs/'), isTrue);

      final filtered = filterMentionResources('gui', resources);
      expect(filtered.length, 1);
      expect(filtered.first.insertText, '@docs/guide ');
    });
  });

  group('ComposerAutocomplete widget', () {
    testWidgets('shows slash commands on / and completes with Tab / Enter', (
      tester,
    ) async {
      final controller = TextEditingController();
      final focusNode = FocusNode();
      var submitted = 0;

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: Center(
              child: ComposerAutocomplete(
                controller: controller,
                focusNode: focusNode,
                onSubmit: () => submitted++,
                child: TextField(
                  controller: controller,
                  focusNode: focusNode,
                ),
              ),
            ),
          ),
        ),
      );

      await tester.tap(find.byType(TextField));
      await tester.pump();

      controller.value = const TextEditingValue(
        text: '/',
        selection: TextSelection.collapsed(offset: 1),
      );
      await tester.pump();

      expect(
        find.byKey(const ValueKey('autocomplete-popup-command')),
        findsOneWidget,
      );
      expect(find.text('/help'), findsOneWidget);
      expect(find.text('/compact [focus]'), findsOneWidget);

      // Navigate down to /compact and press Tab to complete without submitting.
      await tester.sendKeyEvent(LogicalKeyboardKey.arrowDown);
      await tester.pump();
      await tester.sendKeyEvent(LogicalKeyboardKey.tab);
      await tester.pump();

      expect(controller.text, '/compact ');
      expect(submitted, 0);
      expect(
        find.byKey(const ValueKey('autocomplete-popup-command')),
        findsNothing,
      );

      // Type /he and press Enter -> completes /help and submits.
      controller.value = const TextEditingValue(
        text: '/he',
        selection: TextSelection.collapsed(offset: 3),
      );
      await tester.pump();
      await tester.sendKeyEvent(LogicalKeyboardKey.enter);
      await tester.pump();

      expect(controller.text, '/help');
      expect(submitted, 1);
    });

    testWidgets('shows MCP resources on @ and inserts selected mention', (
      tester,
    ) async {
      final client = _FakeNmpClient();
      client.handlers['mcp/resource_list'] = (_) => {
        'resources': [
          {
            'server': 'docs',
            'name': 'guide',
            'uri': 'ui://guide',
            'description': 'User guide',
          },
        ],
      };
      final controller = TextEditingController();
      final focusNode = FocusNode();

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: Center(
              child: ComposerAutocomplete(
                controller: controller,
                focusNode: focusNode,
                client: client,
                child: TextField(
                  controller: controller,
                  focusNode: focusNode,
                ),
              ),
            ),
          ),
        ),
      );

      await tester.tap(find.byType(TextField));
      await tester.pump();

      controller.value = const TextEditingValue(
        text: 'read @',
        selection: TextSelection.collapsed(offset: 6),
      );
      await tester.pumpAndSettle();

      expect(
        find.byKey(const ValueKey('autocomplete-popup-mention')),
        findsOneWidget,
      );
      expect(find.text('@docs/guide'), findsOneWidget);

      await tester.tap(find.text('@docs/guide'));
      await tester.pump();

      expect(controller.text, 'read @docs/guide ');
      expect(
        find.byKey(const ValueKey('autocomplete-popup-mention')),
        findsNothing,
      );
    });

    testWidgets('Enter submits multiline TextField while Shift+Enter inserts newline', (
      tester,
    ) async {
      final controller = TextEditingController();
      final focusNode = FocusNode();
      var submitted = 0;

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: Center(
              child: ComposerAutocomplete(
                controller: controller,
                focusNode: focusNode,
                onSubmit: () => submitted++,
                child: TextField(
                  controller: controller,
                  focusNode: focusNode,
                  minLines: 1,
                  maxLines: 5,
                ),
              ),
            ),
          ),
        ),
      );

      await tester.tap(find.byType(TextField));
      await tester.pump();

      controller.value = const TextEditingValue(
        text: 'line1',
        selection: TextSelection.collapsed(offset: 5),
      );
      await tester.pump();

      // Shift+Enter should insert a newline and NOT submit.
      await tester.sendKeyDownEvent(LogicalKeyboardKey.shiftLeft);
      await tester.sendKeyEvent(LogicalKeyboardKey.enter);
      await tester.sendKeyUpEvent(LogicalKeyboardKey.shiftLeft);
      await tester.pump();

      expect(submitted, 0);
      expect(controller.text, 'line1\n');

      // Plain Enter should submit.
      await tester.sendKeyEvent(LogicalKeyboardKey.enter);
      await tester.pump();

      expect(submitted, 1);
    });
  });
}
