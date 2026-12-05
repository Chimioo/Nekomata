import 'package:flutter/gestures.dart';
import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:gpt_markdown/gpt_markdown.dart';
import 'package:nekomata/features/chat/chat_page.dart';
import 'package:nekomata/features/chat/smooth_grow_box.dart';
import 'package:nekomata/features/chat/stream_speed.dart';
import 'package:nekomata/features/chat/thinking_block.dart';

import 'codex_shell_test.dart' show FakeNmpClient;

void main() {
  group('SpringScrollFollower', () {
    test('approaches target smoothly with C1 velocity and zero overshoot', () {
      final spring = SpringScrollFollower(omega: 15.0);
      var pos = 0.0;
      const target = 120.0;
      var prevStep = 0.0;
      var sawAcceleration = false;

      for (var i = 0; i < 60; i++) {
        final next = spring.step(current: pos, target: target, dt: 1 / 60);
        final delta = next - pos;
        expect(next, greaterThanOrEqualTo(pos));
        expect(next, lessThanOrEqualTo(target + 0.001));
        if (i == 1 && delta > prevStep) {
          sawAcceleration = true;
        }
        prevStep = delta;
        pos = next;
      }

      // 2nd-order critically damped spring accelerates from rest on frame 2
      // instead of snapping at max velocity on frame 1.
      expect(sawAcceleration, isTrue);
      expect(spring.isSettled(pos, target), isTrue);
      expect(pos, closeTo(target, 0.5));

      spring.reset();
      expect(spring.velocity, 0);
    });

    test('adapts omega on large gaps and clamps overshoot in both directions', () {
      final smallGap = SpringScrollFollower(
        omega: 9.0,
        maxOmega: 18.0,
        adaptiveGapStart: 48.0,
        adaptiveGapSpan: 180.0,
      );
      final largeGap = SpringScrollFollower(
        omega: 9.0,
        maxOmega: 18.0,
        adaptiveGapStart: 48.0,
        adaptiveGapSpan: 180.0,
      );

      final s1 = smallGap.step(current: 0.0, target: 20.0, dt: 1 / 60) / 20.0;
      final l1 =
          largeGap.step(current: 0.0, target: 400.0, dt: 1 / 60) / 400.0;
      expect(l1, greaterThan(s1));

      // Upward return (current > target) also settles cleanly without overshoot.
      var pos = 120.0;
      for (var i = 0; i < 120; i++) {
        pos = largeGap.step(current: pos, target: 20.0, dt: 1 / 60);
        expect(pos, greaterThanOrEqualTo(20.0 - 0.001));
      }
      expect(largeGap.isSettled(pos, 20.0), isTrue);
      expect(pos, closeTo(20.0, 0.15));
    });
  });

  group('SmoothGrowBox', () {
    testWidgets('snaps on mount then spring-interpolates height growth', (
      tester,
    ) async {
      final boxKey = GlobalKey();
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: Align(
              alignment: Alignment.topLeft,
              child: SmoothGrowBox(
                key: boxKey,
                active: true,
                omega: 16.0,
                child: const SizedBox(width: 200, height: 24),
              ),
            ),
          ),
        ),
      );
      expect(tester.getSize(find.byKey(boxKey)).height, 24.0);

      // Grow child height: frame 0 holds previous height, intermediate frames
      // interpolate strictly between 24 and 120, and pumpAndSettle reaches 120.
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: Align(
              alignment: Alignment.topLeft,
              child: SmoothGrowBox(
                key: boxKey,
                active: true,
                omega: 16.0,
                child: const SizedBox(width: 200, height: 120),
              ),
            ),
          ),
        ),
      );
      expect(tester.getSize(find.byKey(boxKey)).height, 24.0);

      await tester.pump(const Duration(milliseconds: 16));
      await tester.pump(const Duration(milliseconds: 16));
      await tester.pump(const Duration(milliseconds: 16));
      final midHeight = tester.getSize(find.byKey(boxKey)).height;
      expect(midHeight, greaterThan(24.0));
      expect(midHeight, lessThan(120.0));

      await tester.pumpAndSettle();
      expect(tester.getSize(find.byKey(boxKey)).height, 120.0);
    });

    testWidgets('passes through natural height once maxAnimatedHeight is reached', (
      tester,
    ) async {
      final boxKey = GlobalKey();
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: Align(
              alignment: Alignment.topLeft,
              child: SmoothGrowBox(
                key: boxKey,
                active: true,
                omega: 16.0,
                maxAnimatedHeight: 220.0,
                child: const SizedBox(width: 200, height: 180),
              ),
            ),
          ),
        ),
      );
      expect(tester.getSize(find.byKey(boxKey)).height, 180.0);

      // Grow past ceiling (180 -> 280): animates toward 220 then passes through.
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: Align(
              alignment: Alignment.topLeft,
              child: SmoothGrowBox(
                key: boxKey,
                active: true,
                omega: 16.0,
                maxAnimatedHeight: 220.0,
                child: const SizedBox(width: 200, height: 280),
              ),
            ),
          ),
        ),
      );
      await tester.pump(const Duration(milliseconds: 16));
      await tester.pump(const Duration(milliseconds: 16));
      final early = tester.getSize(find.byKey(boxKey)).height;
      expect(early, greaterThan(180.0));
      expect(early, lessThan(220.0));

      await tester.pumpAndSettle();
      expect(tester.getSize(find.byKey(boxKey)).height, 280.0);
    });
  });

  group('SmoothScrollController', () {
    testWidgets('drives spring follow via native ScrollActivity and yields on upward wheel', (
      tester,
    ) async {
      final controller = SmoothScrollController();
      addTearDown(controller.dispose);
      final spring = SpringScrollFollower(omega: 9.0, maxOmega: 16.0);
      var interrupted = false;
      var keepAlive = false;
      late TickerProvider vsync;

      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: StatefulBuilder(
              builder: (context, _) {
                return _VsyncProbe(
                  onReady: (t) => vsync = t,
                  child: SizedBox(
                    height: 300,
                    child: ListView(
                      controller: controller,
                      children: const [SizedBox(height: 1500)],
                    ),
                  ),
                );
              },
            ),
          ),
        ),
      );

      controller.startSpringFollow(
        vsync: vsync,
        spring: spring,
        keepAlive: () => keepAlive,
        onUserInterrupt: () => interrupted = true,
        idleFramesBeforeStop: 4,
      );
      expect(controller.isSpringFollowing, isTrue);

      await tester.pump(const Duration(milliseconds: 16));
      await tester.pump(const Duration(milliseconds: 16));
      await tester.pump(const Duration(milliseconds: 16));
      expect(controller.offset, greaterThan(0.0));
      expect(controller.offset, lessThan(controller.position.maxScrollExtent));

      await tester.pumpAndSettle();
      expect(controller.offset, closeTo(controller.position.maxScrollExtent, 0.5));
      expect(controller.isSpringFollowing, isFalse);
      expect(interrupted, isFalse);

      // Re-start in keepAlive mode and send one upward mouse-wheel notch.
      keepAlive = true;
      controller.startSpringFollow(
        vsync: vsync,
        spring: spring,
        keepAlive: () => keepAlive,
        onUserInterrupt: () => interrupted = true,
      );
      expect(controller.isSpringFollowing, isTrue);

      final center = tester.getCenter(find.byType(ListView));
      final pointer = TestPointer(1, PointerDeviceKind.mouse);
      await tester.sendEventToBinding(pointer.hover(center));
      await tester.sendEventToBinding(pointer.scroll(const Offset(0, -120)));
      await tester.pump();

      expect(interrupted, isTrue);
      expect(controller.isSpringFollowing, isFalse);

      keepAlive = false;
      await tester.pumpAndSettle();
    });
  });

  group('ThinkingBlock formatting & widget', () {
    test('formats durations and previews compactly', () {
      expect(formatThinkingDuration(null), '');
      expect(formatThinkingDuration(0), '');
      expect(formatThinkingDuration(860), '0.9s');
      expect(formatThinkingDuration(3420), '3.4s');
      expect(formatThinkingDuration(65000), '1m 05s');

      expect(
        thinkingPreviewLine('**Step 1:** Check `main.go`\nThen verify.'),
        'Step 1: Check main.go Then verify.',
      );
    });

    testWidgets('shows live thinking state then settles on completion', (
      tester,
    ) async {
      var expanded = true;
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: StatefulBuilder(
              builder: (ctx, setS) => ThinkingBlock(
                text: 'Analyzing architecture...',
                isStreaming: true,
                expanded: expanded,
                startedAt: DateTime.now().subtract(const Duration(seconds: 2)),
                onToggle: () => setS(() => expanded = !expanded),
              ),
            ),
          ),
        ),
      );
      await tester.pump(const Duration(milliseconds: 120));

      expect(find.text('正在深度思考'), findsOneWidget);
      expect(find.byType(GptMarkdown), findsOneWidget);

      // Transition to completed collapsed state and ensure widget settles.
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: ThinkingBlock(
              text: 'Analyzing architecture...',
              isStreaming: false,
              expanded: false,
              durationMs: 3400,
              onToggle: () {},
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.text('已深度思考'), findsOneWidget);
      expect(find.text('· 3.4s'), findsOneWidget);
      expect(find.text('Analyzing architecture...'), findsOneWidget);
    });

    testWidgets(
      'smooth-scrolls long streaming reasoning and keeps content visible mid-collapse',
      (tester) async {
        final longReasoning = List.generate(
          26,
          (i) => 'Line ${i + 1}: Checking module invariants and dependencies.',
        ).join('\n\n');

        await tester.pumpWidget(
          MaterialApp(
            home: Scaffold(
              body: SizedBox(
                width: 360,
                child: ThinkingBlock(
                  text: 'Line 1: Initial reasoning step.',
                  isStreaming: true,
                  expanded: true,
                  startedAt: DateTime.now(),
                  charactersPerSecond: 600,
                  onToggle: () {},
                ),
              ),
            ),
          ),
        );
        await tester.pump(const Duration(milliseconds: 350));

        await tester.pumpWidget(
          MaterialApp(
            home: Scaffold(
              body: SizedBox(
                width: 360,
                child: ThinkingBlock(
                  text: longReasoning,
                  isStreaming: true,
                  expanded: true,
                  startedAt: DateTime.now(),
                  charactersPerSecond: 600,
                  onToggle: () {},
                ),
              ),
            ),
          ),
        );
        // Pump several frames so RevealEngine & SmoothGrowBox advance past 220px.
        for (var i = 0; i < 18; i++) {
          await tester.pump(const Duration(milliseconds: 32));
        }

        final scrollable = tester.state<ScrollableState>(
          find.descendant(
            of: find.byType(ThinkingBlock),
            matching: find.byType(Scrollable),
          ),
        );
        expect(scrollable.position.maxScrollExtent, greaterThan(40.0));
        expect(scrollable.position.pixels, greaterThan(0.0));

        // Transition to collapsed completed state: body stays visible mid-collapse
        // rather than flashing blank, then unmounts cleanly after settling.
        await tester.pumpWidget(
          MaterialApp(
            home: Scaffold(
              body: SizedBox(
                width: 360,
                child: ThinkingBlock(
                  text: longReasoning,
                  isStreaming: false,
                  expanded: false,
                  durationMs: 2800,
                  onToggle: () {},
                ),
              ),
            ),
          ),
        );
        await tester.pump(const Duration(milliseconds: 80));
        expect(
          find.descendant(
            of: find.byType(ThinkingBlock),
            matching: find.byType(GptMarkdown),
          ),
          findsOneWidget,
        );

        await tester.pumpAndSettle();
        expect(find.text('已深度思考'), findsOneWidget);
        expect(
          find.descendant(
            of: find.byType(ThinkingBlock),
            matching: find.byType(GptMarkdown),
          ),
          findsNothing,
        );
      },
    );
  });

  group('ChatPage thinking & chain-of-thought flow', () {
    testWidgets(
      'composer thinking selector sends reasoning_effort in turn/start',
      (tester) async {
        final fake = FakeNmpClient();
        fake.handlers['turn/start'] = (_) => {'turn_id': 't1'};
        await tester.pumpWidget(
          MaterialApp(
            home: ChatPage(client: fake, thread: {'id': 'th-think', 'title': 't'}),
          ),
        );
        await tester.pumpAndSettle();

        await tester.tap(find.byKey(const ValueKey('reasoning-effort-picker')));
        await tester.pumpAndSettle();
        await tester.tap(find.byKey(const ValueKey('reasoning-opt-high')));
        await tester.pumpAndSettle();

        expect(find.text('思考 · 高'), findsOneWidget);

        await tester.enterText(find.byType(TextField), 'Solve this puzzle');
        await tester.testTextInput.receiveAction(TextInputAction.done);
        await tester.pumpAndSettle();

        final starts = fake.requests
            .where((r) => r['method'] == 'turn/start')
            .toList();
        expect(starts, hasLength(1));
        final params = starts.single['params'] as Map<String, dynamic>;
        expect(params['reasoning_effort'], 'high');
      },
    );

    testWidgets(
      'streams reasoning expanded, auto-collapses when answer starts, and expands on tap',
      (tester) async {
        final fake = FakeNmpClient();
        await tester.pumpWidget(
          MaterialApp(
            home: ChatPage(client: fake, thread: {'id': 'th-cot', 'title': 't'}),
          ),
        );
        await tester.pumpAndSettle();

        fake.emit({'__method': 'turn/started', 'thread_id': 'th-cot'});
        await tester.pump(const Duration(milliseconds: 40));

        // Waiting indicator shows before first token.
        expect(find.textContaining('正在'), findsOneWidget);

        // Reasoning deltas stream into an expanded ThinkingBlock.
        fake.emit({
          '__method': 'item/delta',
          'thread_id': 'th-cot',
          'item_id': 'r1',
          'kind': 'reasoning',
          'delta': 'Let me break down the steps carefully.',
        });
        await tester.pump(const Duration(milliseconds: 60));

        expect(find.text('正在深度思考'), findsOneWidget);
        expect(find.byType(ThinkingBlock), findsOneWidget);

        // Once assistant text starts arriving, reasoning card freezes & collapses.
        fake.emit({
          '__method': 'item/delta',
          'thread_id': 'th-cot',
          'item_id': 'a1',
          'kind': 'assistant_message',
          'delta': 'Here is the concise final answer.',
        });
        await tester.pump(const Duration(milliseconds: 60));

        expect(find.text('已深度思考'), findsOneWidget);

        // Complete both items with matching IDs + turn_stats with reasoning tokens.
        fake.emit({
          '__method': 'item/completed',
          'thread_id': 'th-cot',
          'item': {
            'id': 'r1',
            'kind': 'reasoning',
            'payload': {
              'text': 'Let me break down the steps carefully.',
              'provider': 'openai',
              'duration_ms': 2500,
            },
          },
        });
        fake.emit({
          '__method': 'item/completed',
          'thread_id': 'th-cot',
          'item': {
            'id': 'a1',
            'kind': 'assistant_message',
            'payload': {'text': 'Here is the concise final answer.'},
          },
        });
        fake.emit({
          '__method': 'item/completed',
          'thread_id': 'th-cot',
          'item': {
            'id': 's1',
            'kind': 'turn_stats',
            'payload': {
              'tokens': {'in': 120, 'out': 45, 'reasoning': 30},
              'steps': 1,
            },
          },
        });
        fake.emit({'__method': 'turn/completed', 'thread_id': 'th-cot'});
        await tester.pumpAndSettle();

        // Single completed ThinkingBlock (no duplicate), collapsed by default,
        // and reasoning tokens shown in turn_stats.
        expect(find.byType(ThinkingBlock), findsOneWidget);
        expect(find.text('已深度思考'), findsOneWidget);
        expect(find.text('· 2.5s'), findsOneWidget);
        expect(find.textContaining('30 思考'), findsOneWidget);
        expect(
          find.textContaining('Here is the concise final answer.', findRichText: true),
          findsOneWidget,
        );

        // Tapping header expands full chain of thought with copy action.
        await tester.tap(find.byKey(const ValueKey('thinking-header')));
        await tester.pumpAndSettle();
        expect(find.text('复制思维链'), findsOneWidget);
        expect(
          find.textContaining('Let me break down the steps carefully.', findRichText: true),
          findsOneWidget,
        );
      },
    );
  });
}

class _VsyncProbe extends StatefulWidget {
  const _VsyncProbe({required this.onReady, required this.child});

  final ValueSetter<TickerProvider> onReady;
  final Widget child;

  @override
  State<_VsyncProbe> createState() => _VsyncProbeState();
}

class _VsyncProbeState extends State<_VsyncProbe>
    with TickerProviderStateMixin {
  @override
  void initState() {
    super.initState();
    widget.onReady(this);
  }

  @override
  Widget build(BuildContext context) => widget.child;
}
