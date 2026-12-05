import 'dart:math' as math;

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import '../../ui_tokens.dart';
import 'diff_model.dart';

enum ReviewViewMode { unified, split }

/// OpenCode-style right-side Review panel: displays workspace git changes as
/// collapsible per-file diff cards with Unified / Split modes and
/// `syntax_highlighter_plus` syntax highlighting.
class ReviewPanel extends StatefulWidget {
  const ReviewPanel({
    super.key,
    required this.diff,
    required this.loading,
    this.error,
    required this.onRefresh,
    this.onClose,
    this.highlighter,
  });

  final ReviewDiffResult? diff;
  final bool loading;
  final String? error;
  final VoidCallback onRefresh;
  final VoidCallback? onClose;
  final DiffSyntaxHighlighter? highlighter;

  @override
  State<ReviewPanel> createState() => _ReviewPanelState();
}

class _ReviewPanelState extends State<ReviewPanel> {
  ReviewViewMode _mode = ReviewViewMode.unified;
  String _filter = '';
  bool _hideViewed = false;
  final Set<String> _collapsed = {};
  final Set<String> _viewed = {};
  late final DiffSyntaxHighlighter _highlighter;

  @override
  void initState() {
    super.initState();
    _highlighter = widget.highlighter ?? DiffSyntaxHighlighter();
  }

  @override
  Widget build(BuildContext context) {
    final diff = widget.diff;
    final allFiles = diff?.files ?? const <ReviewFileDiff>[];
    final q = _filter.trim().toLowerCase();
    final files = allFiles.where((f) {
      if (_hideViewed && _viewed.contains(f.path)) return false;
      if (q.isNotEmpty && !f.path.toLowerCase().contains(q)) return false;
      return true;
    }).toList();

    final allCollapsed =
        files.isNotEmpty && files.every((f) => _collapsed.contains(f.path));

    return Container(
      color: NekomataColors.canvas,
      child: Column(
        children: [
          _buildHeader(diff, allFiles, files, allCollapsed),
          const Divider(height: 1),
          if (allFiles.isNotEmpty) _buildFilterBar(allFiles),
          Expanded(child: _buildBody(diff, allFiles, files)),
        ],
      ),
    );
  }

  Widget _buildHeader(
    ReviewDiffResult? diff,
    List<ReviewFileDiff> allFiles,
    List<ReviewFileDiff> visibleFiles,
    bool allCollapsed,
  ) {
    return Container(
      height: 50,
      padding: const EdgeInsets.symmetric(horizontal: 12),
      color: NekomataColors.canvas,
      child: Row(
        children: [
          const Icon(
            Icons.rate_review_outlined,
            size: 16,
            color: NekomataColors.textSecondary,
          ),
          const SizedBox(width: 7),
          const Text(
            'Review',
            style: TextStyle(
              fontSize: 13.5,
              fontWeight: FontWeight.w600,
              color: NekomataColors.textPrimary,
            ),
          ),
          if (allFiles.isNotEmpty) ...[
            const SizedBox(width: 6),
            Container(
              padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 1),
              decoration: BoxDecoration(
                color: NekomataColors.sidebarHover,
                borderRadius: BorderRadius.circular(999),
              ),
              child: Text(
                '${allFiles.length}',
                style: const TextStyle(
                  fontSize: 11,
                  fontWeight: FontWeight.w600,
                  color: NekomataColors.textSecondary,
                ),
              ),
            ),
          ],
          if (diff != null && (diff.additions > 0 || diff.deletions > 0)) ...[
            const SizedBox(width: 8),
            Text(
              '+${diff.additions}',
              style: const TextStyle(
                fontSize: 11.5,
                fontWeight: FontWeight.w600,
                fontFamily: 'monospace',
                color: NekomataColors.statusGreen,
              ),
            ),
            const SizedBox(width: 4),
            Text(
              '-${diff.deletions}',
              style: const TextStyle(
                fontSize: 11.5,
                fontWeight: FontWeight.w600,
                fontFamily: 'monospace',
                color: NekomataColors.statusRed,
              ),
            ),
          ],
          if (diff != null && diff.branch.isNotEmpty) ...[
            const SizedBox(width: 8),
            Expanded(
              child: Align(
                alignment: Alignment.centerLeft,
                child: Container(
                  padding: const EdgeInsets.symmetric(
                    horizontal: 6,
                    vertical: 2,
                  ),
                  decoration: BoxDecoration(
                    color: NekomataColors.surfaceSubtle,
                    border: Border.all(color: NekomataColors.border),
                    borderRadius: BorderRadius.circular(6),
                  ),
                  child: Row(
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      const Icon(
                        Icons.account_tree_outlined,
                        size: 11,
                        color: NekomataColors.textMuted,
                      ),
                      const SizedBox(width: 4),
                      Flexible(
                        child: Text(
                          diff.branch,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: const TextStyle(
                            fontSize: 11,
                            color: NekomataColors.textSecondary,
                          ),
                        ),
                      ),
                    ],
                  ),
                ),
              ),
            ),
          ] else
            const Spacer(),
          const SizedBox(width: 4),
          _ViewModeToggle(
            mode: _mode,
            onChanged: (m) => setState(() => _mode = m),
          ),
          const SizedBox(width: 4),
          if (visibleFiles.isNotEmpty)
            IconButton(
              key: const ValueKey('review-toggle-all'),
              tooltip: allCollapsed ? '全部展开' : '全部折叠',
              icon: Icon(
                allCollapsed ? Icons.unfold_more : Icons.unfold_less,
                size: 18,
              ),
              constraints: const BoxConstraints(minWidth: 28, minHeight: 28),
              padding: const EdgeInsets.all(4),
              visualDensity: VisualDensity.compact,
              onPressed: () {
                setState(() {
                  if (allCollapsed) {
                    for (final f in visibleFiles) {
                      _collapsed.remove(f.path);
                    }
                  } else {
                    for (final f in visibleFiles) {
                      _collapsed.add(f.path);
                    }
                  }
                });
              },
            ),
          IconButton(
            key: const ValueKey('review-refresh'),
            tooltip: '刷新变更',
            icon: widget.loading
                ? const SizedBox(
                    width: 14,
                    height: 14,
                    child: CircularProgressIndicator(strokeWidth: 1.8),
                  )
                : const Icon(Icons.refresh, size: 18),
            constraints: const BoxConstraints(minWidth: 28, minHeight: 28),
            padding: const EdgeInsets.all(4),
            visualDensity: VisualDensity.compact,
            onPressed: widget.loading ? null : widget.onRefresh,
          ),
          if (widget.onClose != null)
            IconButton(
              key: const ValueKey('review-close'),
              tooltip: '关闭 Review 面板',
              icon: const Icon(Icons.close, size: 18),
              constraints: const BoxConstraints(minWidth: 28, minHeight: 28),
              padding: const EdgeInsets.all(4),
              visualDensity: VisualDensity.compact,
              onPressed: widget.onClose,
            ),
        ],
      ),
    );
  }

  Widget _buildFilterBar(List<ReviewFileDiff> allFiles) {
    final viewedCount = allFiles.where((f) => _viewed.contains(f.path)).length;
    return Container(
      padding: const EdgeInsets.fromLTRB(12, 8, 12, 8),
      decoration: const BoxDecoration(
        color: NekomataColors.surfaceSubtle,
        border: Border(bottom: BorderSide(color: NekomataColors.borderSubtle)),
      ),
      child: Row(
        children: [
          Expanded(
            child: SizedBox(
              height: 30,
              child: TextField(
                key: const ValueKey('review-filter-input'),
                onChanged: (v) => setState(() => _filter = v),
                style: const TextStyle(fontSize: 12),
                decoration: InputDecoration(
                  hintText: '筛选变更文件...',
                  hintStyle: const TextStyle(
                    fontSize: 12,
                    color: NekomataColors.textHint,
                  ),
                  prefixIcon: const Icon(
                    Icons.search,
                    size: 15,
                    color: NekomataColors.textHint,
                  ),
                  prefixIconConstraints: const BoxConstraints(
                    minWidth: 30,
                    minHeight: 30,
                  ),
                  contentPadding: const EdgeInsets.symmetric(
                    horizontal: 8,
                    vertical: 0,
                  ),
                  filled: true,
                  fillColor: NekomataColors.canvas,
                  border: OutlineInputBorder(
                    borderRadius: BorderRadius.circular(8),
                    borderSide: const BorderSide(color: NekomataColors.border),
                  ),
                  enabledBorder: OutlineInputBorder(
                    borderRadius: BorderRadius.circular(8),
                    borderSide: const BorderSide(color: NekomataColors.border),
                  ),
                ),
              ),
            ),
          ),
          if (viewedCount > 0) ...[
            const SizedBox(width: 8),
            FilterChip(
              label: Text(
                '已读 $viewedCount/${allFiles.length}',
                style: const TextStyle(fontSize: 11),
              ),
              selected: _hideViewed,
              onSelected: (v) => setState(() => _hideViewed = v),
              visualDensity: VisualDensity.compact,
              padding: const EdgeInsets.symmetric(horizontal: 4),
              showCheckmark: false,
            ),
          ],
        ],
      ),
    );
  }

  Widget _buildBody(
    ReviewDiffResult? diff,
    List<ReviewFileDiff> allFiles,
    List<ReviewFileDiff> files,
  ) {
    if (widget.loading && diff == null) {
      return const Center(
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            CircularProgressIndicator(strokeWidth: 2),
            SizedBox(height: 10),
            Text(
              '正在检查工作区变更...',
              style: TextStyle(fontSize: 12.5, color: NekomataColors.textMuted),
            ),
          ],
        ),
      );
    }
    if (widget.error != null && diff == null) {
      return Center(
        child: Padding(
          padding: const EdgeInsets.all(24),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            children: [
              const Icon(
                Icons.error_outline,
                size: 28,
                color: NekomataColors.statusRed,
              ),
              const SizedBox(height: 8),
              Text(
                widget.error!,
                textAlign: TextAlign.center,
                style: const TextStyle(
                  fontSize: 12.5,
                  color: NekomataColors.textSecondary,
                ),
              ),
              const SizedBox(height: 12),
              OutlinedButton.icon(
                onPressed: widget.onRefresh,
                icon: const Icon(Icons.refresh, size: 15),
                label: const Text('重试'),
              ),
            ],
          ),
        ),
      );
    }
    if (diff != null && !diff.supportsDiff) {
      return const _ReviewEmptyState(
        icon: Icons.folder_off_outlined,
        title: '当前工作区不是 Git 仓库',
        subtitle: '初始化 Git 后即可在此审查文件变更与 Diff。',
      );
    }
    if (allFiles.isEmpty) {
      return _ReviewEmptyState(
        icon: Icons.check_circle_outline,
        title: '工作区干净',
        subtitle: '暂无未提交的文件变更。',
        action: TextButton.icon(
          onPressed: widget.onRefresh,
          icon: const Icon(Icons.refresh, size: 15),
          label: const Text('刷新'),
        ),
      );
    }
    if (files.isEmpty) {
      return const _ReviewEmptyState(
        icon: Icons.filter_list_off,
        title: '没有匹配的文件',
        subtitle: '调整筛选条件或取消隐藏已读文件。',
      );
    }

    return ListView.separated(
      padding: const EdgeInsets.all(12),
      itemCount: files.length,
      separatorBuilder: (_, _) => const SizedBox(height: 10),
      itemBuilder: (context, index) {
        final file = files[index];
        final expanded = !_collapsed.contains(file.path);
        final viewed = _viewed.contains(file.path);
        return _FileDiffCard(
          key: ValueKey('review-file-${file.path}'),
          file: file,
          mode: _mode,
          expanded: expanded,
          viewed: viewed,
          highlighter: _highlighter,
          onToggleExpand: () {
            setState(() {
              if (expanded) {
                _collapsed.add(file.path);
              } else {
                _collapsed.remove(file.path);
              }
            });
          },
          onToggleViewed: () {
            setState(() {
              if (viewed) {
                _viewed.remove(file.path);
              } else {
                _viewed.add(file.path);
                _collapsed.add(file.path);
              }
            });
          },
        );
      },
    );
  }
}

class _ViewModeToggle extends StatelessWidget {
  const _ViewModeToggle({required this.mode, required this.onChanged});

  final ReviewViewMode mode;
  final ValueChanged<ReviewViewMode> onChanged;

  @override
  Widget build(BuildContext context) {
    return Container(
      padding: const EdgeInsets.all(2),
      decoration: BoxDecoration(
        color: NekomataColors.sidebar,
        borderRadius: BorderRadius.circular(8),
        border: Border.all(color: NekomataColors.border),
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          _seg(
            key: const ValueKey('review-mode-unified'),
            label: 'Unified',
            selected: mode == ReviewViewMode.unified,
            onTap: () => onChanged(ReviewViewMode.unified),
          ),
          _seg(
            key: const ValueKey('review-mode-split'),
            label: 'Split',
            selected: mode == ReviewViewMode.split,
            onTap: () => onChanged(ReviewViewMode.split),
          ),
        ],
      ),
    );
  }

  Widget _seg({
    required Key key,
    required String label,
    required bool selected,
    required VoidCallback onTap,
  }) {
    return InkWell(
      key: key,
      onTap: onTap,
      borderRadius: BorderRadius.circular(6),
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 3),
        decoration: BoxDecoration(
          color: selected ? NekomataColors.canvas : Colors.transparent,
          borderRadius: BorderRadius.circular(6),
          boxShadow: selected
              ? const [
                  BoxShadow(
                    color: Color(0x12000000),
                    blurRadius: 2,
                    offset: Offset(0, 1),
                  ),
                ]
              : null,
        ),
        child: Text(
          label,
          style: TextStyle(
            fontSize: 11,
            fontWeight: selected ? FontWeight.w600 : FontWeight.w500,
            color: selected
                ? NekomataColors.textPrimary
                : NekomataColors.textMuted,
          ),
        ),
      ),
    );
  }
}

class _FileDiffCard extends StatelessWidget {
  const _FileDiffCard({
    super.key,
    required this.file,
    required this.mode,
    required this.expanded,
    required this.viewed,
    required this.highlighter,
    required this.onToggleExpand,
    required this.onToggleViewed,
  });

  final ReviewFileDiff file;
  final ReviewViewMode mode;
  final bool expanded;
  final bool viewed;
  final DiffSyntaxHighlighter highlighter;
  final VoidCallback onToggleExpand;
  final VoidCallback onToggleViewed;

  @override
  Widget build(BuildContext context) {
    return Container(
      decoration: BoxDecoration(
        color: NekomataColors.canvas,
        borderRadius: BorderRadius.circular(10),
        border: Border.all(
          color: viewed ? NekomataColors.borderSubtle : NekomataColors.border,
        ),
      ),
      clipBehavior: Clip.antiAlias,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          _buildCardHeader(context),
          if (expanded) ...[
            const Divider(height: 1),
            if (file.isBinary)
              const Padding(
                padding: EdgeInsets.symmetric(horizontal: 12, vertical: 14),
                child: Text(
                  '二进制文件已变更（不显示文本 Diff）',
                  style: TextStyle(
                    fontSize: 12,
                    color: NekomataColors.textMuted,
                  ),
                ),
              )
            else if (file.hunks.isEmpty)
              const Padding(
                padding: EdgeInsets.symmetric(horizontal: 12, vertical: 14),
                child: Text(
                  '无文本行变更',
                  style: TextStyle(
                    fontSize: 12,
                    color: NekomataColors.textMuted,
                  ),
                ),
              )
            else
              _HunkListView(
                file: file,
                mode: mode,
                highlighter: highlighter,
              ),
          ],
        ],
      ),
    );
  }

  Widget _buildCardHeader(BuildContext context) {
    return InkWell(
      onTap: onToggleExpand,
      child: Container(
        padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 8),
        color: NekomataColors.surfaceSubtle,
        child: Row(
          children: [
            Icon(
              expanded
                  ? Icons.keyboard_arrow_down
                  : Icons.keyboard_arrow_right,
              size: 17,
              color: NekomataColors.textMuted,
            ),
            const SizedBox(width: 4),
            _StatusBadge(status: file.status),
            const SizedBox(width: 8),
            Expanded(
              child: Row(
                children: [
                  Flexible(
                    child: Text(
                      file.fileName,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 12.5,
                        fontWeight: FontWeight.w600,
                        color: viewed
                            ? NekomataColors.textMuted
                            : NekomataColors.textPrimary,
                      ),
                    ),
                  ),
                  if (file.directory.isNotEmpty) ...[
                    const SizedBox(width: 6),
                    Flexible(
                      child: Text(
                        file.directory,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: const TextStyle(
                          fontSize: 11.5,
                          color: NekomataColors.textHint,
                        ),
                      ),
                    ),
                  ],
                ],
              ),
            ),
            const SizedBox(width: 6),
            if (file.additions > 0)
              Text(
                '+${file.additions}',
                style: const TextStyle(
                  fontSize: 11,
                  fontWeight: FontWeight.w600,
                  fontFamily: 'monospace',
                  color: NekomataColors.statusGreen,
                ),
              ),
            if (file.additions > 0 && file.deletions > 0)
              const SizedBox(width: 4),
            if (file.deletions > 0)
              Text(
                '-${file.deletions}',
                style: const TextStyle(
                  fontSize: 11,
                  fontWeight: FontWeight.w600,
                  fontFamily: 'monospace',
                  color: NekomataColors.statusRed,
                ),
              ),
            const SizedBox(width: 6),
            Tooltip(
              message: '复制路径',
              child: InkWell(
                onTap: () {
                  Clipboard.setData(ClipboardData(text: file.path));
                  ScaffoldMessenger.of(context).showSnackBar(
                    SnackBar(
                      content: Text('已复制路径: ${file.path}'),
                      duration: const Duration(seconds: 1),
                    ),
                  );
                },
                borderRadius: BorderRadius.circular(4),
                child: const Padding(
                  padding: EdgeInsets.all(4),
                  child: Icon(
                    Icons.copy_outlined,
                    size: 13.5,
                    color: NekomataColors.textHint,
                  ),
                ),
              ),
            ),
            Tooltip(
              message: viewed ? '标记为未读' : '标记为已读',
              child: InkWell(
                key: ValueKey('review-viewed-${file.path}'),
                onTap: onToggleViewed,
                borderRadius: BorderRadius.circular(4),
                child: Padding(
                  padding: const EdgeInsets.all(4),
                  child: Icon(
                    viewed
                        ? Icons.check_circle
                        : Icons.check_circle_outline,
                    size: 14.5,
                    color: viewed
                        ? NekomataColors.statusGreen
                        : NekomataColors.textHint,
                  ),
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }
}

class _StatusBadge extends StatelessWidget {
  const _StatusBadge({required this.status});

  final DiffFileStatus status;

  @override
  Widget build(BuildContext context) {
    final (label, color, bg) = switch (status) {
      DiffFileStatus.modified => (
        'M',
        NekomataColors.statusAmber,
        NekomataColors.statusAmberBg,
      ),
      DiffFileStatus.added => (
        'A',
        NekomataColors.statusGreen,
        const Color(0xFFDCFCE7),
      ),
      DiffFileStatus.untracked => (
        'U',
        NekomataColors.statusGreen,
        const Color(0xFFDCFCE7),
      ),
      DiffFileStatus.deleted => (
        'D',
        NekomataColors.statusRed,
        NekomataColors.statusRedBg,
      ),
      DiffFileStatus.renamed => (
        'R',
        NekomataColors.primary,
        NekomataColors.primarySoft,
      ),
    };
    return Container(
      width: 18,
      height: 18,
      alignment: Alignment.center,
      decoration: BoxDecoration(
        color: bg,
        borderRadius: BorderRadius.circular(4),
      ),
      child: Text(
        label,
        style: TextStyle(
          fontSize: 10.5,
          fontWeight: FontWeight.w700,
          fontFamily: 'monospace',
          color: color,
        ),
      ),
    );
  }
}

class _HunkListView extends StatefulWidget {
  const _HunkListView({
    required this.file,
    required this.mode,
    required this.highlighter,
  });

  final ReviewFileDiff file;
  final ReviewViewMode mode;
  final DiffSyntaxHighlighter highlighter;

  @override
  State<_HunkListView> createState() => _HunkListViewState();
}

class _HunkListViewState extends State<_HunkListView> {
  static const _codeStyle = TextStyle(
    fontFamily: 'monospace',
    fontSize: 12,
    height: 1.5,
    color: NekomataColors.textPrimary,
  );
  static const int _initialMaxLines = 400;

  List<List<TextSpan>>? _highlightedByHunk;
  int _highlightEpoch = 0;
  bool _showAllLines = false;

  @override
  void initState() {
    super.initState();
    _highlightAll();
  }

  @override
  void didUpdateWidget(covariant _HunkListView oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.file.rawDiff != widget.file.rawDiff ||
        oldWidget.file.path != widget.file.path) {
      _showAllLines = false;
      _highlightAll();
    }
  }

  @override
  void dispose() {
    _highlightEpoch++;
    super.dispose();
  }

  Future<void> _highlightAll() async {
    final epoch = ++_highlightEpoch;
    final lang = languageForPath(widget.file.path);
    final hunks = widget.file.hunks;
    final results = <List<TextSpan>>[];
    for (var i = 0; i < hunks.length; i++) {
      if (!mounted || epoch != _highlightEpoch) return;
      if (i > 0) {
        // Yield between hunks so large multi-hunk diffs don't drop UI frames.
        await Future<void>.delayed(Duration.zero);
        if (!mounted || epoch != _highlightEpoch) return;
      }
      final h = hunks[i];
      final spans = await widget.highlighter.highlightLines(
        language: lang,
        lines: h.lines.map((l) => l.content).toList(growable: false),
        baseStyle: _codeStyle,
      );
      results.add(spans);
    }
    if (!mounted || epoch != _highlightEpoch) return;
    setState(() => _highlightedByHunk = results);
  }

  static double _estimateMaxLineTextWidth(List<DiffHunk> hunks, int maxLines) {
    var maxUnits = 0;
    var seen = 0;
    for (final h in hunks) {
      for (final l in h.lines) {
        final s = l.content;
        var units = 0;
        for (var i = 0; i < s.length; i++) {
          units += s.codeUnitAt(i) > 127 ? 2 : 1;
        }
        if (units > maxUnits) maxUnits = units;
        seen++;
        if (seen >= maxLines) break;
      }
      if (seen >= maxLines) break;
    }
    return maxUnits * 7.8;
  }

  @override
  Widget build(BuildContext context) {
    final hunks = widget.file.hunks;
    var totalLines = 0;
    for (final h in hunks) {
      totalLines += h.lines.length;
    }
    final limitLines = _showAllLines ? totalLines : _initialMaxLines;
    final truncated = !_showAllLines && totalLines > _initialMaxLines;

    final maxTextWidth = _estimateMaxLineTextWidth(hunks, limitLines);
    final estimatedWidth = widget.mode == ReviewViewMode.unified
        ? 114.0 + maxTextWidth
        : (72.0 + maxTextWidth) * 2 + 1.0;

    final children = <Widget>[];
    var remaining = limitLines;
    for (var hi = 0; hi < hunks.length && remaining > 0; hi++) {
      final h = hunks[hi];
      final spans = _highlightedByHunk != null && hi < _highlightedByHunk!.length
          ? _highlightedByHunk![hi]
          : null;
      final takeCount = h.lines.length <= remaining ? h.lines.length : remaining;
      final effectiveHunk = takeCount == h.lines.length
          ? h
          : DiffHunk(
              header: h.header,
              oldStart: h.oldStart,
              oldCount: h.oldCount,
              newStart: h.newStart,
              newCount: h.newCount,
              lines: h.lines.sublist(0, takeCount),
            );
      children.add(_HunkHeaderBar(header: h.header));
      if (widget.mode == ReviewViewMode.unified) {
        children.addAll(_buildUnifiedLines(effectiveHunk, spans));
      } else {
        children.addAll(_buildSplitLines(effectiveHunk, spans));
      }
      remaining -= takeCount;
    }

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        LayoutBuilder(
          builder: (context, constraints) {
            final viewportWidth = math.max(360.0, constraints.maxWidth);
            final contentWidth = math.max(viewportWidth, estimatedWidth);
            return SingleChildScrollView(
              scrollDirection: Axis.horizontal,
              child: SizedBox(
                width: contentWidth,
                child: Column(
                  crossAxisAlignment: CrossAxisAlignment.stretch,
                  children: children,
                ),
              ),
            );
          },
        ),
        if (truncated)
          InkWell(
            onTap: () => setState(() => _showAllLines = true),
            child: Container(
              padding: const EdgeInsets.symmetric(vertical: 8, horizontal: 12),
              color: NekomataColors.surfaceSubtle,
              alignment: Alignment.center,
              child: Text(
                '显示全部 $totalLines 行（已折叠剩余 ${totalLines - _initialMaxLines} 行）',
                style: const TextStyle(
                  fontSize: 11.5,
                  fontWeight: FontWeight.w500,
                  color: NekomataColors.primary,
                ),
              ),
            ),
          ),
      ],
    );
  }

  List<Widget> _buildUnifiedLines(DiffHunk hunk, List<TextSpan>? spans) {
    final out = <Widget>[];
    for (var i = 0; i < hunk.lines.length; i++) {
      final line = hunk.lines[i];
      final span = spans != null && i < spans.length
          ? spans[i]
          : TextSpan(text: line.content, style: _codeStyle);
      out.add(_UnifiedDiffRow(line: line, span: span));
    }
    return out;
  }

  List<Widget> _buildSplitLines(DiffHunk hunk, List<TextSpan>? spans) {
    final rows = <Widget>[];
    final lines = hunk.lines;
    var i = 0;
    while (i < lines.length) {
      if (lines[i].kind == DiffLineKind.context) {
        final span = spans != null && i < spans.length
            ? spans[i]
            : TextSpan(text: lines[i].content, style: _codeStyle);
        rows.add(
          _SplitDiffRow(
            left: lines[i],
            leftSpan: span,
            right: lines[i],
            rightSpan: span,
          ),
        );
        i++;
        continue;
      }
      final dels = <(DiffLine, TextSpan)>[];
      final adds = <(DiffLine, TextSpan)>[];
      while (i < lines.length && lines[i].kind != DiffLineKind.context) {
        final span = spans != null && i < spans.length
            ? spans[i]
            : TextSpan(text: lines[i].content, style: _codeStyle);
        if (lines[i].kind == DiffLineKind.deletion) {
          dels.add((lines[i], span));
        } else {
          adds.add((lines[i], span));
        }
        i++;
      }
      final count = math.max(dels.length, adds.length);
      for (var k = 0; k < count; k++) {
        rows.add(
          _SplitDiffRow(
            left: k < dels.length ? dels[k].$1 : null,
            leftSpan: k < dels.length ? dels[k].$2 : null,
            right: k < adds.length ? adds[k].$1 : null,
            rightSpan: k < adds.length ? adds[k].$2 : null,
          ),
        );
      }
    }
    return rows;
  }
}

class _HunkHeaderBar extends StatelessWidget {
  const _HunkHeaderBar({required this.header});

  final String header;

  @override
  Widget build(BuildContext context) {
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 4),
      color: const Color(0xFFF3F6FA),
      child: Text(
        header,
        style: const TextStyle(
          fontFamily: 'monospace',
          fontSize: 11,
          color: NekomataColors.textMuted,
        ),
      ),
    );
  }
}

class _UnifiedDiffRow extends StatelessWidget {
  const _UnifiedDiffRow({required this.line, required this.span});

  final DiffLine line;
  final TextSpan span;

  @override
  Widget build(BuildContext context) {
    final (bg, gutterBg, prefix, prefixColor) = switch (line.kind) {
      DiffLineKind.addition => (
        const Color(0xFFE6FFEC),
        const Color(0xFFCCFFD8),
        '+',
        NekomataColors.statusGreen,
      ),
      DiffLineKind.deletion => (
        const Color(0xFFFFEBE9),
        const Color(0xFFFFD7D5),
        '-',
        NekomataColors.statusRed,
      ),
      DiffLineKind.context => (
        Colors.transparent,
        Colors.transparent,
        ' ',
        NekomataColors.textHint,
      ),
    };

    return Container(
      color: bg,
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Container(
            color: gutterBg,
            padding: const EdgeInsets.symmetric(horizontal: 6),
            child: Row(
              children: [
                _LineNum(line.oldLine),
                const SizedBox(width: 6),
                _LineNum(line.newLine),
              ],
            ),
          ),
          SizedBox(
            width: 18,
            child: Text(
              prefix,
              textAlign: TextAlign.center,
              style: TextStyle(
                fontFamily: 'monospace',
                fontSize: 12,
                height: 1.5,
                fontWeight: FontWeight.w600,
                color: prefixColor,
              ),
            ),
          ),
          Padding(
            padding: const EdgeInsets.only(right: 12),
            child: Text.rich(span, softWrap: false),
          ),
        ],
      ),
    );
  }
}

class _SplitDiffRow extends StatelessWidget {
  const _SplitDiffRow({
    this.left,
    this.leftSpan,
    this.right,
    this.rightSpan,
  });

  final DiffLine? left;
  final TextSpan? leftSpan;
  final DiffLine? right;
  final TextSpan? rightSpan;

  @override
  Widget build(BuildContext context) {
    return Row(
      crossAxisAlignment: CrossAxisAlignment.start,
      children: [
        Expanded(
          child: _SplitCell(
            line: left,
            span: leftSpan,
            isLeft: true,
          ),
        ),
        const VerticalDivider(width: 1),
        Expanded(
          child: _SplitCell(
            line: right,
            span: rightSpan,
            isLeft: false,
          ),
        ),
      ],
    );
  }
}

class _SplitCell extends StatelessWidget {
  const _SplitCell({this.line, this.span, required this.isLeft});

  final DiffLine? line;
  final TextSpan? span;
  final bool isLeft;

  @override
  Widget build(BuildContext context) {
    if (line == null) {
      return Container(
        height: 18,
        color: const Color(0xFFF6F7F9),
      );
    }
    final (bg, gutterBg, prefix, prefixColor) = switch (line!.kind) {
      DiffLineKind.addition => (
        const Color(0xFFE6FFEC),
        const Color(0xFFCCFFD8),
        '+',
        NekomataColors.statusGreen,
      ),
      DiffLineKind.deletion => (
        const Color(0xFFFFEBE9),
        const Color(0xFFFFD7D5),
        '-',
        NekomataColors.statusRed,
      ),
      DiffLineKind.context => (
        Colors.transparent,
        Colors.transparent,
        ' ',
        NekomataColors.textHint,
      ),
    };
    final num = isLeft ? line!.oldLine : line!.newLine;
    return Container(
      color: bg,
      child: Row(
        crossAxisAlignment: CrossAxisAlignment.start,
        children: [
          Container(
            color: gutterBg,
            padding: const EdgeInsets.symmetric(horizontal: 6),
            child: _LineNum(num),
          ),
          SizedBox(
            width: 16,
            child: Text(
              prefix,
              textAlign: TextAlign.center,
              style: TextStyle(
                fontFamily: 'monospace',
                fontSize: 12,
                height: 1.5,
                fontWeight: FontWeight.w600,
                color: prefixColor,
              ),
            ),
          ),
          Padding(
            padding: const EdgeInsets.only(right: 10),
            child: Text.rich(
              span ?? TextSpan(text: line!.content),
              softWrap: false,
            ),
          ),
        ],
      ),
    );
  }
}

class _LineNum extends StatelessWidget {
  const _LineNum(this.num);

  final int? num;

  @override
  Widget build(BuildContext context) {
    return SizedBox(
      width: 30,
      child: Text(
        num == null ? '' : '$num',
        textAlign: TextAlign.right,
        style: const TextStyle(
          fontFamily: 'monospace',
          fontSize: 11,
          height: 1.63,
          color: NekomataColors.textHint,
        ),
      ),
    );
  }
}

class _ReviewEmptyState extends StatelessWidget {
  const _ReviewEmptyState({
    required this.icon,
    required this.title,
    required this.subtitle,
    this.action,
  });

  final IconData icon;
  final String title;
  final String subtitle;
  final Widget? action;

  @override
  Widget build(BuildContext context) {
    return Center(
      child: Padding(
        padding: const EdgeInsets.all(24),
        child: Column(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(icon, size: 32, color: NekomataColors.textHint),
            const SizedBox(height: 10),
            Text(
              title,
              style: const TextStyle(
                fontSize: 13.5,
                fontWeight: FontWeight.w600,
                color: NekomataColors.textPrimary,
              ),
            ),
            const SizedBox(height: 4),
            Text(
              subtitle,
              textAlign: TextAlign.center,
              style: const TextStyle(
                fontSize: 12,
                color: NekomataColors.textMuted,
              ),
            ),
            if (action != null) ...[const SizedBox(height: 10), action!],
          ],
        ),
      ),
    );
  }
}
