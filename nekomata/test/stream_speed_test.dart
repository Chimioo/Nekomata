import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:gpt_markdown/gpt_markdown.dart';
import 'package:nekomata/features/chat/chat_page.dart';
import 'package:nekomata/features/chat/stream_speed.dart';

import 'codex_shell_test.dart' show FakeNmpClient;

void main() {
  group('estimateTokens', () {
    test('handles empty, ASCII, CJK, and mixed text', () {
      expect(estimateTokens(''), 0);
      expect(estimateTokens('a'), 0.25);
      expect(estimateTokens('hello world!'), 3.0); // 12 * 0.25
      expect(estimateTokens('你好世界'), closeTo(3.4, 0.01)); // 4 * 0.85
      expect(estimateTokens('你好 hello'), closeTo(3.2, 0.01)); // 2*0.85 + 6*0.25
    });
  });

  group('StreamSpeedEstimator', () {
    test('returns defaults before enough samples arrive', () {
      var now = DateTime(2026, 1, 1, 0, 0, 0);
      final est = StreamSpeedEstimator(clock: () => now);

      expect(est.tokensPerSecond, 0);
      expect(est.revealCharsPerSecond, est.defaultCharsPerSecond);

      est.addDelta('Hello');
      expect(est.tokensPerSecond, 0);
      expect(est.revealCharsPerSecond, est.defaultCharsPerSecond);
    });

    test('estimates steady-state token and character speed', () {
      var now = DateTime(2026, 1, 1, 0, 0, 0);
      final est = StreamSpeedEstimator(clock: () => now);

      // Emit 10 ASCII chars (2.5 tokens) every 100ms for 1s => ~100 chars/s, ~25 tok/s
      for (var i = 0; i < 10; i++) {
        est.addDelta('1234567890');
        now = now.add(const Duration(milliseconds: 100));
      }

      expect(est.tokensPerSecond, greaterThan(20));
      expect(est.tokensPerSecond, lessThan(35));
      expect(est.revealCharsPerSecond, greaterThan(80));
      expect(est.revealCharsPerSecond, lessThan(140));
    });

    test('clamps revealCharsPerSecond within bounds and resets cleanly', () {
      var now = DateTime(2026, 1, 1, 0, 0, 0);
      final est = StreamSpeedEstimator(
        clock: () => now,
        minCharsPerSecond: 24,
        maxCharsPerSecond: 800,
      );

      // Extremely fast burst: 1000 chars over 200ms => clamped to 800
      est.addDelta('a' * 500);
      now = now.add(const Duration(milliseconds: 200));
      est.addDelta('a' * 500);

      expect(est.revealCharsPerSecond, 800);
      expect(est.tokensPerSecond, greaterThan(0));

      est.reset();
      expect(est.tokensPerSecond, 0);
      expect(est.revealCharsPerSecond, est.defaultCharsPerSecond);
    });
  });

  group('ChatPage streaming animation', () {
    testWidgets('uses blurIn animation and keeps same key on completion', (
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
        '__method': 'turn/started',
        'thread_id': 'th-1',
      });
      fake.emit({
        '__method': 'item/delta',
        'thread_id': 'th-1',
        'item_id': 'a1',
        'delta': 'Hello ',
      });
      await tester.pump(const Duration(milliseconds: 50));

      final streamingMd = tester.widget<GptMarkdown>(find.byType(GptMarkdown));
      expect(streamingMd.animation, GptMarkdownAnimation.blurIn);
      expect(streamingMd.blockAnimation, GptMarkdownBlockAnimation.growIn);
      expect(streamingMd.isStreaming, isTrue);

      fake.emit({
        '__method': 'item/completed',
        'thread_id': 'th-1',
        'item': {
          'id': 'a1',
          'kind': 'assistant_message',
          'payload': {'text': 'Hello world!'},
        },
      });
      fake.emit({
        '__method': 'turn/completed',
        'thread_id': 'th-1',
      });
      await tester.pumpAndSettle();

      final completedMd = tester.widget<GptMarkdown>(find.byType(GptMarkdown));
      expect(completedMd.isStreaming, isFalse);
      expect(find.textContaining('Hello world!', findRichText: true), findsOneWidget);
    });
  });
}
