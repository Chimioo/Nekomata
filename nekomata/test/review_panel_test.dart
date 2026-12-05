import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:nekomata/features/review/diff_model.dart';
import 'package:nekomata/features/review/review_panel.dart';

void main() {
  group('diff_model', () {
    test('parseUnifiedDiff parses hunks and line numbers', () {
      const raw = '''
diff --git a/lib/main.dart b/lib/main.dart
index 1111111..2222222 100644
--- a/lib/main.dart
+++ b/lib/main.dart
@@ -1,3 +1,4 @@
 void main() {
-  print('old');
+  print('new');
+  print('extra');
 }
''';
      final hunks = parseUnifiedDiff(raw);
      expect(hunks, hasLength(1));
      final h = hunks.first;
      expect(h.oldStart, 1);
      expect(h.oldCount, 3);
      expect(h.newStart, 1);
      expect(h.newCount, 4);
      expect(h.lines, hasLength(5));
      expect(h.lines[0].kind, DiffLineKind.context);
      expect(h.lines[0].oldLine, 1);
      expect(h.lines[0].newLine, 1);
      expect(h.lines[1].kind, DiffLineKind.deletion);
      expect(h.lines[1].oldLine, 2);
      expect(h.lines[1].newLine, isNull);
      expect(h.lines[2].kind, DiffLineKind.addition);
      expect(h.lines[2].oldLine, isNull);
      expect(h.lines[2].newLine, 2);
      expect(h.lines[3].kind, DiffLineKind.addition);
      expect(h.lines[3].newLine, 3);
      expect(h.lines[4].kind, DiffLineKind.context);
      expect(h.lines[4].oldLine, 3);
      expect(h.lines[4].newLine, 4);
    });

    test('languageForPath maps common extensions and filenames', () {
      expect(languageForPath('lib/app.dart'), 'dart');
      expect(languageForPath('internal/agent/service.go'), 'go');
      expect(languageForPath('src/App.tsx'), 'tsx');
      expect(languageForPath('scripts/build.py'), 'python');
      expect(languageForPath('Dockerfile'), 'docker');
      expect(languageForPath('Makefile'), 'make');
      expect(languageForPath('unknown.xyz'), isNull);
    });

    test('splitTextSpanByLines preserves styles across newlines', () {
      const root = TextSpan(
        style: TextStyle(fontFamily: 'monospace'),
        children: [
          TextSpan(
            text: 'line1\nline2',
            style: TextStyle(color: Colors.blue),
          ),
          TextSpan(text: ' end\nline3'),
        ],
      );
      final lines = splitTextSpanByLines(root);
      expect(lines, hasLength(3));
      expect(lines[0].toPlainText(), 'line1');
      expect(lines[1].toPlainText(), 'line2 end');
      expect(lines[2].toPlainText(), 'line3');
    });

    test('DiffSyntaxHighlighter caches and falls back gracefully', () async {
      var calls = 0;
      final hl = DiffSyntaxHighlighter(
        highlightOverride: (lang, src) async {
          calls++;
          return TextSpan(
            text: src,
            style: const TextStyle(color: Colors.indigo),
          );
        },
      );
      final first = await hl.highlightLines(
        language: 'dart',
        lines: const ['final x = 1;', 'print(x);'],
      );
      final second = await hl.highlightLines(
        language: 'dart',
        lines: const ['final x = 1;', 'print(x);'],
      );
      expect(calls, 1);
      expect(first, hasLength(2));
      expect(second, hasLength(2));

      final plain = await hl.highlightLines(
        language: null,
        lines: const ['plain text'],
      );
      expect(plain.first.toPlainText(), 'plain text');
    });
  });

  group('ReviewPanel widget', () {
    final sampleDiff = ReviewDiffResult.fromJson({
      'is_git': true,
      'branch': 'feat/review',
      'additions': 2,
      'deletions': 1,
      'files': [
        {
          'path': 'lib/main.dart',
          'status': 'modified',
          'additions': 1,
          'deletions': 1,
          'is_binary': false,
          'diff': '''
diff --git a/lib/main.dart b/lib/main.dart
--- a/lib/main.dart
+++ b/lib/main.dart
@@ -1,2 +1,2 @@
-final a = 1;
+final a = 2;
 print(a);
''',
        },
        {
          'path': 'README.md',
          'status': 'untracked',
          'additions': 1,
          'deletions': 0,
          'is_binary': false,
          'diff': '''
diff --git a/README.md b/README.md
--- /dev/null
+++ b/README.md
@@ -0,0 +1,1 @@
+# Hello
''',
        },
      ],
    });

    testWidgets('renders files, toggles Split mode, and filters', (
      tester,
    ) async {
      final hl = DiffSyntaxHighlighter(
        highlightOverride: (_, src) async => TextSpan(text: src),
      );
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: SizedBox(
              width: 520,
              height: 700,
              child: ReviewPanel(
                diff: sampleDiff,
                loading: false,
                onRefresh: () {},
                onClose: () {},
                highlighter: hl,
              ),
            ),
          ),
        ),
      );
      await tester.pumpAndSettle();

      expect(find.text('Review'), findsOneWidget);
      expect(find.text('feat/review'), findsOneWidget);
      expect(find.text('main.dart'), findsOneWidget);
      expect(find.text('README.md'), findsOneWidget);
      expect(find.text('+2'), findsOneWidget);
      expect(find.text('-1'), findsWidgets);

      // Switch to Split mode.
      await tester.tap(find.byKey(const ValueKey('review-mode-split')));
      await tester.pumpAndSettle();
      expect(find.text('main.dart'), findsOneWidget);

      // Filter files.
      await tester.enterText(
        find.byKey(const ValueKey('review-filter-input')),
        'README',
      );
      await tester.pumpAndSettle();
      expect(find.text('README.md'), findsOneWidget);
      expect(find.text('main.dart'), findsNothing);
    });

    testWidgets('renders clean working tree empty state', (tester) async {
      await tester.pumpWidget(
        MaterialApp(
          home: Scaffold(
            body: ReviewPanel(
              diff: const ReviewDiffResult(
                isGit: true,
                branch: 'main',
                files: [],
                additions: 0,
                deletions: 0,
              ),
              loading: false,
              onRefresh: () {},
            ),
          ),
        ),
      );
      expect(find.text('工作区干净'), findsOneWidget);
    });
  });
}
