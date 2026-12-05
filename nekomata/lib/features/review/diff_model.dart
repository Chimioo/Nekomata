import 'package:flutter/material.dart';
import 'package:highlight/highlight.dart' show highlight, Node;

enum DiffFileStatus { modified, added, deleted, renamed, untracked }

enum DiffLineKind { context, addition, deletion }

class DiffLine {
  const DiffLine({
    required this.kind,
    required this.content,
    this.oldLine,
    this.newLine,
  });

  final DiffLineKind kind;
  final int? oldLine;
  final int? newLine;
  final String content;
}

class DiffHunk {
  const DiffHunk({
    required this.header,
    required this.oldStart,
    required this.oldCount,
    required this.newStart,
    required this.newCount,
    required this.lines,
  });

  final String header;
  final int oldStart;
  final int oldCount;
  final int newStart;
  final int newCount;
  final List<DiffLine> lines;
}

class ReviewFileDiff {
  const ReviewFileDiff({
    required this.path,
    this.oldPath,
    required this.status,
    required this.additions,
    required this.deletions,
    required this.rawDiff,
    required this.isBinary,
    required this.hunks,
  });

  final String path;
  final String? oldPath;
  final DiffFileStatus status;
  final int additions;
  final int deletions;
  final String rawDiff;
  final bool isBinary;
  final List<DiffHunk> hunks;

  String get fileName {
    final idx = path.lastIndexOf('/');
    return idx >= 0 ? path.substring(idx + 1) : path;
  }

  String get directory {
    final idx = path.lastIndexOf('/');
    return idx > 0 ? path.substring(0, idx) : '';
  }

  factory ReviewFileDiff.fromJson(Map<String, dynamic> json) {
    final rawDiff = json['diff']?.toString() ?? '';
    final oldRaw = json['old_path']?.toString() ?? '';
    return ReviewFileDiff(
      path: json['path']?.toString() ?? '',
      oldPath: oldRaw.isEmpty ? null : oldRaw,
      status: _parseStatus(json['status']?.toString()),
      additions: (json['additions'] as num?)?.toInt() ?? 0,
      deletions: (json['deletions'] as num?)?.toInt() ?? 0,
      rawDiff: rawDiff,
      isBinary: json['is_binary'] == true,
      hunks: parseUnifiedDiff(rawDiff),
    );
  }

  static DiffFileStatus _parseStatus(String? s) {
    switch (s) {
      case 'added':
        return DiffFileStatus.added;
      case 'deleted':
        return DiffFileStatus.deleted;
      case 'renamed':
        return DiffFileStatus.renamed;
      case 'untracked':
        return DiffFileStatus.untracked;
      default:
        return DiffFileStatus.modified;
    }
  }
}

class ReviewDiffResult {
  const ReviewDiffResult({
    this.engine = '',
    required this.isGit,
    required this.branch,
    required this.files,
    required this.additions,
    required this.deletions,
  });

  final String engine;
  final bool isGit;
  final String branch;
  final List<ReviewFileDiff> files;
  final int additions;
  final int deletions;

  bool get supportsDiff => isGit || engine == 'nekomata';

  factory ReviewDiffResult.fromJson(
    Map<String, dynamic> json, {
    ReviewDiffResult? previous,
  }) {
    final engine = json['engine']?.toString() ?? '';
    final isGit = json['is_git'] == true;
    final branch = json['branch']?.toString() ?? '';
    final additions = (json['additions'] as num?)?.toInt() ?? 0;
    final deletions = (json['deletions'] as num?)?.toInt() ?? 0;
    final rawFiles = (json['files'] as List?) ?? const [];

    Map<String, ReviewFileDiff>? prevByPath;
    if (previous != null && previous.files.isNotEmpty) {
      prevByPath = {for (final f in previous.files) f.path: f};
    }

    var allSameAsPrevious =
        previous != null &&
        previous.engine == engine &&
        previous.isGit == isGit &&
        previous.branch == branch &&
        previous.additions == additions &&
        previous.deletions == deletions;

    final files = <ReviewFileDiff>[];
    var idx = 0;
    for (final item in rawFiles) {
      if (item is! Map) continue;
      final m = item.cast<String, dynamic>();
      final path = m['path']?.toString() ?? '';
      final oldRaw = m['old_path']?.toString() ?? '';
      final oldPath = oldRaw.isEmpty ? null : oldRaw;
      final status = ReviewFileDiff._parseStatus(m['status']?.toString());
      final fAdd = (m['additions'] as num?)?.toInt() ?? 0;
      final fDel = (m['deletions'] as num?)?.toInt() ?? 0;
      final isBinary = m['is_binary'] == true;
      final rawDiff = m['diff']?.toString() ?? '';

      final prev = prevByPath?[path];
      if (prev != null &&
          prev.oldPath == oldPath &&
          prev.status == status &&
          prev.additions == fAdd &&
          prev.deletions == fDel &&
          prev.isBinary == isBinary &&
          prev.rawDiff == rawDiff) {
        files.add(prev);
        if (allSameAsPrevious &&
            (idx >= previous!.files.length ||
                !identical(previous.files[idx], prev))) {
          allSameAsPrevious = false;
        }
      } else {
        allSameAsPrevious = false;
        files.add(
          ReviewFileDiff(
            path: path,
            oldPath: oldPath,
            status: status,
            additions: fAdd,
            deletions: fDel,
            rawDiff: rawDiff,
            isBinary: isBinary,
            hunks: parseUnifiedDiff(rawDiff),
          ),
        );
      }
      idx++;
    }

    if (allSameAsPrevious &&
        previous != null &&
        files.length == previous.files.length) {
      return previous;
    }

    return ReviewDiffResult(
      engine: engine,
      isGit: isGit,
      branch: branch,
      files: files,
      additions: additions,
      deletions: deletions,
    );
  }
}

final _hunkHeaderRe = RegExp(
  r'^@@ -(\d+)(?:,(\d+))? \+(\d+)(?:,(\d+))? @@(.*)$',
);

/// Parses a unified git diff string into structured [DiffHunk]s with accurate
/// old/new line numbers.
List<DiffHunk> parseUnifiedDiff(String rawDiff) {
  if (rawDiff.trim().isEmpty) return const [];
  final lines = rawDiff.replaceAll('\r\n', '\n').split('\n');
  final hunks = <DiffHunk>[];

  String? curHeader;
  int oldStart = 0;
  int oldCount = 0;
  int newStart = 0;
  int newCount = 0;
  int oldLine = 0;
  int newLine = 0;
  List<DiffLine> curLines = [];

  void flush() {
    final h = curHeader;
    if (h != null) {
      hunks.add(
        DiffHunk(
          header: h,
          oldStart: oldStart,
          oldCount: oldCount,
          newStart: newStart,
          newCount: newCount,
          lines: curLines,
        ),
      );
      curHeader = null;
      curLines = [];
    }
  }

  for (final line in lines) {
    final m = _hunkHeaderRe.firstMatch(line);
    if (m != null) {
      flush();
      oldStart = int.parse(m.group(1)!);
      oldCount = int.tryParse(m.group(2) ?? '') ?? 1;
      newStart = int.parse(m.group(3)!);
      newCount = int.tryParse(m.group(4) ?? '') ?? 1;
      oldLine = oldStart;
      newLine = newStart;
      curHeader = line;
      continue;
    }
    if (curHeader == null) {
      // Skip diff --git / index / --- / +++ file headers.
      continue;
    }
    if (line == r'\ No newline at end of file') {
      continue;
    }
    if (line.startsWith('+')) {
      curLines.add(
        DiffLine(
          kind: DiffLineKind.addition,
          newLine: newLine++,
          content: line.substring(1),
        ),
      );
    } else if (line.startsWith('-')) {
      curLines.add(
        DiffLine(
          kind: DiffLineKind.deletion,
          oldLine: oldLine++,
          content: line.substring(1),
        ),
      );
    } else if (line.startsWith(' ')) {
      curLines.add(
        DiffLine(
          kind: DiffLineKind.context,
          oldLine: oldLine++,
          newLine: newLine++,
          content: line.substring(1),
        ),
      );
    } else if (line.isEmpty) {
      // Trailing empty split element; ignore if it wasn't prefixed.
    }
  }
  flush();
  return hunks;
}

/// Maps a file path to a `syntax_highlighter_plus` language tag, or `null`
/// when the extension has no matching grammar.
String? languageForPath(String filePath) {
  final lower = filePath.toLowerCase();
  final slash = lower.lastIndexOf('/');
  final base = slash >= 0 ? lower.substring(slash + 1) : lower;

  if (base == 'dockerfile' || base.startsWith('dockerfile.')) {
    return 'docker';
  }
  if (base == 'makefile' || base == 'gnumakefile') {
    return 'make';
  }
  if (base == 'cmakelists.txt') {
    return 'cmake';
  }
  if (base == 'justfile') {
    return 'just';
  }

  final dot = base.lastIndexOf('.');
  if (dot < 0 || dot == base.length - 1) return null;
  final ext = base.substring(dot + 1);
  return _extToLang[ext];
}

const _extToLang = <String, String>{
  'dart': 'dart',
  'go': 'go',
  'ts': 'typescript',
  'mts': 'typescript',
  'cts': 'typescript',
  'tsx': 'tsx',
  'js': 'javascript',
  'mjs': 'javascript',
  'cjs': 'javascript',
  'jsx': 'jsx',
  'py': 'python',
  'pyw': 'python',
  'rs': 'rust',
  'json': 'json',
  'jsonc': 'jsonc',
  'json5': 'json5',
  'jsonl': 'jsonl',
  'yaml': 'yaml',
  'yml': 'yaml',
  'toml': 'toml',
  'md': 'markdown',
  'markdown': 'markdown',
  'sh': 'shellscript',
  'bash': 'shellscript',
  'zsh': 'shellscript',
  'ps1': 'powershell',
  'psm1': 'powershell',
  'bat': 'bat',
  'cmd': 'bat',
  'css': 'css',
  'scss': 'scss',
  'html': 'html',
  'htm': 'html',
  'xml': 'xml',
  'svg': 'xml',
  'sql': 'sql',
  'c': 'c',
  'h': 'c',
  'cpp': 'cpp',
  'cc': 'cpp',
  'cxx': 'cpp',
  'hpp': 'cpp',
  'cs': 'csharp',
  'java': 'java',
  'kt': 'kotlin',
  'kts': 'kotlin',
  'swift': 'swift',
  'rb': 'ruby',
  'php': 'php',
  'lua': 'lua',
  'zig': 'zig',
  'vue': 'vue',
  'svelte': 'svelte',
  'ini': 'ini',
  'cfg': 'ini',
  'conf': 'ini',
  'env': 'ini',
  'diff': 'diff',
  'patch': 'diff',
  'graphql': 'graphql',
  'gql': 'graphql',
  'hs': 'haskell',
  'ex': 'elixir',
  'exs': 'elixir',
  'erl': 'erlang',
  'clj': 'clojure',
  'scala': 'scala',
  'r': 'r',
  'jl': 'julia',
  'tex': 'tex',
  'csv': 'csv',
};

/// Splits a possibly multi-line [TextSpan] tree into one [TextSpan] per line,
/// preserving inherited [TextStyle]s across line breaks.
List<TextSpan> splitTextSpanByLines(TextSpan root) {
  final lines = <List<TextSpan>>[[]];

  void visit(InlineSpan span, TextStyle? inherited) {
    if (span is! TextSpan) return;
    final effective = inherited == null
        ? span.style
        : (span.style == null ? inherited : inherited.merge(span.style));
    final text = span.text;
    if (text != null && text.isNotEmpty) {
      final parts = text.split('\n');
      for (var i = 0; i < parts.length; i++) {
        if (i > 0) lines.add([]);
        if (parts[i].isNotEmpty) {
          lines.last.add(TextSpan(text: parts[i], style: effective));
        }
      }
    }
    final children = span.children;
    if (children != null) {
      for (final child in children) {
        visit(child, effective);
      }
    }
  }

  visit(root, null);
  return lines
      .map(
        (spans) => spans.isEmpty
            ? const TextSpan(text: '')
            : (spans.length == 1
                  ? spans.first
                  : TextSpan(children: spans)),
      )
      .toList();
}

const Map<String, TextStyle> _githubLightTheme = {
  'comment': TextStyle(color: Color(0xff6a737d), fontStyle: FontStyle.italic),
  'quote': TextStyle(color: Color(0xff6a737d), fontStyle: FontStyle.italic),
  'keyword': TextStyle(color: Color(0xffd73a49)),
  'selector-tag': TextStyle(color: Color(0xffd73a49)),
  'subst': TextStyle(color: Color(0xff24292e)),
  'number': TextStyle(color: Color(0xff005cc5)),
  'literal': TextStyle(color: Color(0xff005cc5)),
  'variable': TextStyle(color: Color(0xffe36209)),
  'template-variable': TextStyle(color: Color(0xffe36209)),
  'string': TextStyle(color: Color(0xff032f62)),
  'doctag': TextStyle(color: Color(0xff032f62)),
  'title': TextStyle(color: Color(0xff6f42c1)),
  'section': TextStyle(color: Color(0xff6f42c1)),
  'type': TextStyle(color: Color(0xff005cc5)),
  'built_in': TextStyle(color: Color(0xff005cc5)),
  'builtin-name': TextStyle(color: Color(0xff005cc5)),
  'attr': TextStyle(color: Color(0xff005cc5)),
  'attribute': TextStyle(color: Color(0xff005cc5)),
  'symbol': TextStyle(color: Color(0xff005cc5)),
  'bullet': TextStyle(color: Color(0xff005cc5)),
  'meta': TextStyle(color: Color(0xff005cc5)),
  'tag': TextStyle(color: Color(0xff22863a)),
  'name': TextStyle(color: Color(0xff22863a)),
};

TextSpan _nodesToTextSpan(List<Node> nodes, TextStyle? baseStyle) {
  List<TextSpan> convert(List<Node> list) {
    final spans = <TextSpan>[];
    for (final node in list) {
      final style = node.className != null ? _githubLightTheme[node.className] : null;
      if (node.value != null) {
        spans.add(TextSpan(text: node.value, style: style));
      } else if (node.children != null) {
        spans.add(TextSpan(children: convert(node.children!), style: style));
      }
    }
    return spans;
  }

  return TextSpan(style: baseStyle, children: convert(nodes));
}

/// Caches pure-Dart `highlight` tokenization results per `(lang, source)`
/// so diff scrolling and Unified/Split mode switches stay fast.
class DiffSyntaxHighlighter {
  DiffSyntaxHighlighter({
    this.theme = 'github-light',
    this.highlightOverride,
  });

  final String theme;
  final Future<TextSpan> Function(String language, String source)?
  highlightOverride;

  final Map<String, List<TextSpan>> _cache = {};

  /// Highlights [lines] of code in [language] and returns one [TextSpan] per
  /// input line. Falls back to plain [baseStyle] spans if [language] is null
  /// or unsupported.
  Future<List<TextSpan>> highlightLines({
    required String? language,
    required List<String> lines,
    TextStyle? baseStyle,
  }) async {
    if (lines.isEmpty) return const [];
    final plain = lines
        .map((l) => TextSpan(text: l, style: baseStyle))
        .toList(growable: false);
    if (language == null || language.isEmpty || lines.length > 500) {
      return plain;
    }

    final joined = lines.join('\n');
    if (joined.length > 65536) return plain;

    final key = '$language\u0000$joined';
    final cached = _cache.remove(key);
    if (cached != null && cached.length == lines.length) {
      _cache[key] = cached;
      return cached;
    }

    try {
      final TextSpan span;
      if (highlightOverride != null) {
        span = await highlightOverride!(language, joined);
      } else {
        final res = highlight.parse(joined, language: language);
        span = _nodesToTextSpan(res.nodes ?? const [], baseStyle);
      }
      final split = splitTextSpanByLines(span);
      if (split.length == lines.length) {
        while (_cache.length >= 200) {
          _cache.remove(_cache.keys.first);
        }
        _cache[key] = split;
        return split;
      }
    } catch (_) {
      // Unsupported language.
    }
    return plain;
  }
}
