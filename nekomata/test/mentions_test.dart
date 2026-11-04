import 'package:flutter_test/flutter_test.dart';
import 'package:nekomata/mentions.dart';

void main() {
  group('extractMentions', () {
    test('finds mentions in order, deduped', () {
      expect(extractMentions('look at @ui://guide and @file:///n.md please @ui://guide'),
          ['ui://guide', 'file:///n.md']);
    });

    test('ignores email-like tokens', () {
      expect(extractMentions('mail me at bob@example.com ok'), isEmpty);
      expect(extractMentions('@lead paint'), ['lead']);
    });

    test('strips trailing sentence punctuation', () {
      expect(extractMentions('see @ui://guide, then @file:///n.md.'), ['ui://guide', 'file:///n.md']);
      expect(extractMentions('(@ui://a)'), ['ui://a']);
    });

    test('no mentions', () {
      expect(extractMentions('plain text'), isEmpty);
      expect(extractMentions(''), isEmpty);
    });
  });

  group('expandMentions', () {
    test('appends quoted blocks for hits', () async {
      final out = await expandMentions(
        'summarize @ui://guide',
        (uri) async => uri == 'ui://guide' ? 'GUIDE BODY' : null,
      );
      expect(out.missing, isEmpty);
      expect(out.text, 'summarize @ui://guide\n\n[@ui://guide]\nGUIDE BODY');
    });

    test('missing stays verbatim and is reported', () async {
      final out = await expandMentions('a @nope b', (_) async => null);
      expect(out.text, 'a @nope b');
      expect(out.missing, ['nope']);
    });

    test('long bodies truncate with marker', () async {
      final big = 'x' * (maxMentionChars + 100);
      final out = await expandMentions('a @u b', (_) async => big);
      expect(out.text, contains('[truncated 100 chars]'));
      expect(out.text.length, lessThan(big.length + 200));
    });
  });
}
