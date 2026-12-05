import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:nekomata/main.dart';
import 'package:nekomata/nmp_client.dart';
import 'package:nekomata/tool_activity.dart';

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
    final handler = handlers[method];
    if (handler != null) return handler(params);
    return <String, dynamic>{};
  }

  @override
  Future<void> close() async {}

  void emit(Map<String, dynamic> event) => _events.add(event);
}

Map<String, dynamic> toolCall(
  String callId,
  String name,
  String argsJson, {
  String? id,
}) => {
  'id': id ?? 'item-$callId',
  'kind': 'tool_call',
  'payload': {'name': name, 'args_json': argsJson, 'call_id': callId},
};

Map<String, dynamic> toolResult(
  String callId,
  String name,
  String text, {
  bool ok = true,
  int latencyMs = 0,
  String? error,
}) => {
  'id': 'result-$callId',
  'kind': 'tool_result',
  'payload': {
    'call_id': callId,
    'name': name,
    'ok': ok,
    'text': text,
    'latency_ms': latencyMs,
    'error': ?error,
  },
};

void main() {
  group('buildChatEntries', () {
    test('folds a tool result into its call, preserving orphans', () {
      final entries = buildChatEntries([
        {
          'id': 'u1',
          'kind': 'user_message',
          'payload': {'text': 'hi'},
        },
        toolCall('c1', 'read', '{"path":"a.txt"}'),
        toolResult('c1', 'read', 'contents'),
        toolResult('c2', 'grep', 'orphan'),
      ]);
      expect(entries, hasLength(3));
      expect(chatItemKind(entries[0].item), 'user_message');
      expect(chatItemKind(entries[1].item), 'tool_call');
      expect(entries[1].result, isNotNull);
      expect(chatItemPayload(entries[1].result!)['text'], 'contents');
      expect(chatItemKind(entries[2].item), 'tool_result');
    });

    test('a result before its call is not swallowed', () {
      final entries = buildChatEntries([
        toolResult('c1', 'read', 'early'),
        toolCall('c1', 'read', '{}'),
      ]);
      expect(entries, hasLength(2));
      expect(entries[0].result, isNull);
      expect(entries[1].result, isNull);
    });
  });

  group('tool summaries', () {
    test('prefers recognizable arguments', () {
      expect(
        summarizeToolArgs('read', '{"path":"lib/main.dart","limit":20}'),
        'lib/main.dart',
      );
      expect(
        summarizeToolArgs('shell', '{"command":"go test ./..."}'),
        'go test ./...',
      );
      expect(
        summarizeToolArgs('grep', '{"pattern":"TODO","path":"lib"}'),
        'TODO in lib',
      );
      expect(
        summarizeToolArgs('web_fetch', '{"url":"https://example.com/a"}'),
        'https://example.com/a',
      );
      expect(summarizeToolArgs('read', '{}'), isEmpty);
    });

    test('durations and token counts stay compact', () {
      expect(formatToolDuration(340), '340ms');
      expect(formatToolDuration(1200), '1.2s');
      expect(formatToolDuration(0), isEmpty);
      expect(formatTokenCount(999), '999');
      expect(formatTokenCount(1200), '1.2k');
      expect(formatTokenCount(45000), '45k');
    });
  });

  group('ChatPage quiet transcript', () {
    Future<FakeNmpClient> pumpChat(
      WidgetTester tester,
      List<Map<String, dynamic>> items,
    ) async {
      final fake = FakeNmpClient();
      fake.handlers['thread/read'] = (_) => {'items': items};
      fake.handlers['thread/attach'] = (_) => {'items': items};
      await tester.pumpWidget(
        MaterialApp(
          home: ChatPage(
            client: fake,
            thread: {'id': 'th-1', 'title': 'quiet'},
          ),
        ),
      );
      await tester.pumpAndSettle();
      return fake;
    }

    testWidgets('tool input/output and hooks are hidden by default', (
      tester,
    ) async {
      await pumpChat(tester, [
        toolCall('c1', 'read', '{"path":"lib/main.dart"}'),
        toolResult('c1', 'read', 'SECRET OUTPUT LINE', latencyMs: 1200),
        {
          'id': 'h1',
          'kind': 'hook_injection',
          'payload': {
            'hook': 'audit',
            'event': 'pre_tool_use',
            'text': 'HOOK INJECTION BODY',
          },
        },
        {
          'id': 'h2',
          'kind': 'hook_run',
          'payload': {
            'hook': 'audit',
            'event': 'post_tool_use',
            'exitCode': 0,
            'latencyMs': 4,
            'decision': 'allow',
          },
        },
      ]);

      // One compact row: name, argument summary, duration, no cards.
      expect(find.text('read'), findsOneWidget);
      expect(find.text('lib/main.dart'), findsOneWidget);
      expect(find.text('1.2s'), findsOneWidget);
      // Inputs, outputs and hook internals stay out of the transcript.
      expect(find.text('input'), findsNothing);
      expect(find.text('output'), findsNothing);
      expect(find.textContaining('SECRET OUTPUT'), findsNothing);
      expect(find.textContaining('HOOK INJECTION'), findsNothing);
      expect(find.textContaining('Hook ·'), findsNothing);
    });

    testWidgets('tapping a tool row reveals its input and output', (
      tester,
    ) async {
      await pumpChat(tester, [
        toolCall('c1', 'read', '{"path":"lib/main.dart"}'),
        toolResult('c1', 'read', 'SECRET OUTPUT LINE'),
      ]);

      await tester.tap(find.byKey(const ValueKey('tool-activity-c1')));
      await tester.pumpAndSettle();

      expect(find.text('input'), findsOneWidget);
      expect(find.text('output'), findsOneWidget);
      expect(find.textContaining('SECRET OUTPUT'), findsOneWidget);
      expect(find.textContaining('"path": "lib/main.dart"'), findsOneWidget);
    });

    testWidgets('app bar toggle expands every tool row at once', (
      tester,
    ) async {
      await pumpChat(tester, [
        toolCall('c1', 'grep', '{"pattern":"TODO"}'),
        toolResult('c1', 'grep', 'match one'),
        toolCall('c2', 'shell', '{"command":"git status"}'),
        toolResult('c2', 'shell', 'clean'),
      ]);
      expect(find.text('output'), findsNothing);

      await tester.tap(find.byKey(const ValueKey('toggle-tool-details')));
      await tester.pumpAndSettle();

      expect(find.text('output'), findsNWidgets(2));
      expect(find.textContaining('match one'), findsOneWidget);
      expect(find.textContaining('git status'), findsWidgets);
    });

    testWidgets('hook rows appear only after enabling internal events', (
      tester,
    ) async {
      await pumpChat(tester, [
        {
          'id': 'h1',
          'kind': 'hook_injection',
          'payload': {
            'hook': 'audit',
            'event': 'pre_tool_use',
            'text': 'HOOK INJECTION BODY',
          },
        },
      ]);
      expect(find.textContaining('Hook ·'), findsNothing);

      await tester.tap(find.byKey(const ValueKey('chat-view-menu')));
      await tester.pumpAndSettle();
      await tester.tap(find.byKey(const ValueKey('menu-internal-events')));
      await tester.pumpAndSettle();

      expect(find.textContaining('Hook · audit'), findsOneWidget);
      // Still collapsed: the hook body needs an explicit tap.
      expect(find.textContaining('HOOK INJECTION BODY'), findsNothing);
    });
  });

  group('ToolActivityRow', () {
    testWidgets('shows an error line instead of swallowing failures', (
      tester,
    ) async {
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: ToolActivityRow(
              activityId: 'c1',
              tool: 'write',
              argsJson: '{"path":"a.txt"}',
              result: {'ok': false, 'text': '', 'error': 'permission denied'},
              expanded: false,
              onToggle: () {},
            ),
          ),
        ),
      );
      expect(find.textContaining('permission denied'), findsOneWidget);
      expect(find.text('a.txt'), findsOneWidget);
    });
  });
}
