import 'package:flutter/material.dart';

import 'nmp_client.dart';
import 'settings_page.dart';

/// Groups threads by their `project_id` (missing → 'default'), preserving
/// first-seen order for stable Codex-style folders.
Map<String, List<Map<String, dynamic>>> groupThreadsByProject(
    List<Map<String, dynamic>> threads) {
  final groups = <String, List<Map<String, dynamic>>>{};
  for (final t in threads) {
    final key = (t['project_id']?.toString() ?? '').isEmpty
        ? 'default'
        : t['project_id'].toString();
    groups.putIfAbsent(key, () => []).add(t);
  }
  return groups;
}

/// Filters threads by title substring (case-insensitive); empty query keeps all.
List<Map<String, dynamic>> filterThreads(
    List<Map<String, dynamic>> threads, String query) {
  final q = query.trim().toLowerCase();
  if (q.isEmpty) return threads;
  return threads
      .where((t) => (t['title']?.toString() ?? '').toLowerCase().contains(q))
      .toList();
}

/// Codex-style desktop shell: slim icon rail, project-folder sidebar with
/// search, and the selected chat. Wide screens show a fixed sidebar;
/// narrow screens use a drawer. Navigation pushes [SettingsPage].
class CodexShell extends StatefulWidget {
  const CodexShell({
    super.key,
    required this.client,
    this.openUrl,
    required this.chatBuilder,
  });

  final NmpClientBase client;
  final Future<bool> Function(Uri url)? openUrl;

  /// Builds the chat view for [thread]; [initialMessage], when non-null,
  /// is sent automatically after the thread opens (used by the empty-state
  /// composer). Kept as a callback so this file never imports the chat view.
  final Widget Function(BuildContext context, Map<String, dynamic> thread,
      {String? initialMessage}) chatBuilder;

  @override
  State<CodexShell> createState() => _CodexShellState();
}

class _CodexShellState extends State<CodexShell> {
  List<Map<String, dynamic>> _threads = [];
  bool _loading = true;
  String? _error;
  String _query = '';
  String? _selectedId;
  String _selectedProject = 'default';
  String? _pendingMessage;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    setState(() {
      _loading = true;
      _error = null;
    });
    try {
      final res = await widget.client.request('thread/list', {'limit': 200});
      final list = ((res['threads'] as List?) ?? [])
          .map((e) => (e as Map).cast<String, dynamic>())
          .toList();
      if (!mounted) return;
      setState(() {
        _threads = list;
        // Drop selection if the thread vanished server-side.
        if (_selectedId != null && !_threads.any((t) => t['id']?.toString() == _selectedId)) {
          _selectedId = null;
        }
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  void _select(Map<String, dynamic> th) {
    setState(() {
      _selectedId = th['id']?.toString();
      final pid = th['project_id']?.toString() ?? '';
      _selectedProject = pid.isEmpty ? 'default' : pid;
      _pendingMessage = null;
    });
  }

  Future<void> _createThread({String? message}) async {
    try {
      final th = await widget.client.request('thread/create', {
        'project_id': _selectedProject,
        'title': 'New thread',
      });
      await _load();
      if (!mounted) return;
      setState(() {
        _selectedId = th['id']?.toString();
        _pendingMessage = message;
      });
    } catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(e.toString())));
    }
  }

  void _openSettings() {
    Navigator.of(context).push(MaterialPageRoute(
      builder: (_) => SettingsPage(client: widget.client),
    ));
  }

  @override
  Widget build(BuildContext context) {
    final wide = MediaQuery.sizeOf(context).width >= 900;
    final sidebar = ThreadSidebar(
      threads: _threads,
      loading: _loading,
      error: _error,
      query: _query,
      onQuery: (v) => setState(() => _query = v),
      selectedId: _selectedId,
      onSelect: (th) {
        _select(th);
        if (!wide) Navigator.of(context).maybePop();
      },
      onNew: () => _createThread(),
      onRetry: _load,
      onOpenSettings: _openSettings,
      projectForNew: _selectedProject,
    );
    return Scaffold(
      appBar: wide
          ? null
          : AppBar(
              title: const Text('Nekomata'),
              actions: [
                IconButton(icon: const Icon(Icons.settings_outlined), onPressed: _openSettings, tooltip: '设置'),
              ],
            ),
      drawer: wide
          ? null
          : Drawer(
              child: SafeArea(child: sidebar),
            ),
      body: wide
          ? Row(
              children: [
                SizedBox(width: 300, child: sidebar),
                const VerticalDivider(width: 1),
                Expanded(child: _chatOrEmpty()),
              ],
            )
          : _chatOrEmpty(),
    );
  }

  Widget _chatOrEmpty() {
    Map<String, dynamic>? th;
    for (final t in _threads) {
      if (t['id']?.toString() == _selectedId) {
        th = t;
        break;
      }
    }
    if (th == null) {
      return CodexEmptyState(
        hasThreads: _threads.isNotEmpty,
        onNew: () => _createThread(),
        onSubmit: (text) => _createThread(message: text),
      );
    }
    return widget.chatBuilder(context, th, initialMessage: _pendingMessage);
  }
}

/// Left pane: search, new-chat button, project folders, recent threads,
/// connection footer with settings entry.
class ThreadSidebar extends StatelessWidget {
  const ThreadSidebar({
    super.key,
    required this.threads,
    required this.loading,
    required this.error,
    required this.query,
    required this.onQuery,
    required this.selectedId,
    required this.onSelect,
    required this.onNew,
    required this.onRetry,
    required this.onOpenSettings,
    required this.projectForNew,
  });

  final List<Map<String, dynamic>> threads;
  final bool loading;
  final String? error;
  final String query;
  final ValueChanged<String> onQuery;
  final String? selectedId;
  final ValueChanged<Map<String, dynamic>> onSelect;
  final VoidCallback onNew;
  final VoidCallback onRetry;
  final VoidCallback onOpenSettings;
  final String projectForNew;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final visible = filterThreads(threads, query);
    final groups = groupThreadsByProject(visible);
    final recent = visible.take(8).toList();
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        Padding(
          padding: const EdgeInsets.fromLTRB(12, 12, 12, 4),
          child: FilledButton.icon(
            onPressed: onNew,
            icon: const Icon(Icons.add),
            label: const Text('新聊天'),
          ),
        ),
        Padding(
          padding: const EdgeInsets.fromLTRB(12, 4, 12, 4),
          child: TextField(
            decoration: const InputDecoration(
              hintText: '搜索聊天',
              prefixIcon: Icon(Icons.search, size: 20),
              border: OutlineInputBorder(),
              isDense: true,
            ),
            onChanged: onQuery,
          ),
        ),
        Expanded(
          child: loading
              ? const Center(child: CircularProgressIndicator())
              : error != null
                  ? Center(
                      child: Column(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          Text(error!, textAlign: TextAlign.center),
                          TextButton(onPressed: onRetry, child: const Text('重试')),
                        ],
                      ),
                    )
                  : visible.isEmpty
                      ? const Center(child: Text('没有匹配的对话'))
                      : ListView(
                          children: [
                            Padding(
                              padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
                              child: Text('项目',
                                  style: Theme.of(context)
                                      .textTheme
                                      .labelLarge
                                      ?.copyWith(color: scheme.outline)),
                            ),
                            for (final entry in groups.entries)
                              ExpansionTile(
                                key: ValueKey('project-${entry.key}'),
                                initiallyExpanded: true,
                                leading: const Icon(Icons.folder_outlined, size: 20),
                                title: Text(entry.key, maxLines: 1, overflow: TextOverflow.ellipsis),
                                children: [
                                  for (final t in entry.value) _threadTile(context, t),
                                ],
                              ),
                            Padding(
                              padding: const EdgeInsets.fromLTRB(16, 8, 16, 0),
                              child: Text('最近',
                                  style: Theme.of(context)
                                      .textTheme
                                      .labelLarge
                                      ?.copyWith(color: scheme.outline)),
                            ),
                            for (final t in recent)
                              _threadTile(context, t, keySuffix: '-recent'),
                          ],
                        ),
        ),
        const Divider(height: 1),
        ListTile(
          dense: true,
          leading: Icon(Icons.circle, size: 10, color: scheme.primary),
          title: const Text('已连接', style: TextStyle(fontSize: 13)),
          subtitle: Text('项目：$projectForNew', style: const TextStyle(fontSize: 12)),
          trailing: IconButton(
            icon: const Icon(Icons.settings_outlined),
            tooltip: '设置',
            onPressed: onOpenSettings,
          ),
        ),
      ],
    );
  }

  Widget _threadTile(BuildContext context, Map<String, dynamic> t, {String keySuffix = ''}) {
    final id = t['id']?.toString() ?? '';
    final selected = id.isNotEmpty && id == selectedId;
    return ListTile(
      key: ValueKey('thread-$id$keySuffix'),
      dense: true,
      selected: selected,
      selectedTileColor: Theme.of(context).colorScheme.secondaryContainer.withValues(alpha: 0.5),
      leading: const Icon(Icons.chat_bubble_outline, size: 20),
      title: Text(
        (t['title']?.toString().isNotEmpty ?? false) ? t['title'].toString() : '未命名对话',
        maxLines: 1,
        overflow: TextOverflow.ellipsis,
      ),
      subtitle: Text('seq ${t['last_seq'] ?? '-'}'),
      onTap: () => onSelect(t),
    );
  }
}

/// Empty-state hero mirroring the desktop "我们要做什么？" prompt with a
/// working composer: submitting creates the thread first, then sends.
class CodexEmptyState extends StatefulWidget {
  const CodexEmptyState({super.key, required this.hasThreads, required this.onNew, required this.onSubmit});

  final bool hasThreads;
  final VoidCallback onNew;
  final ValueChanged<String> onSubmit;

  @override
  State<CodexEmptyState> createState() => _CodexEmptyStateState();
}

class _CodexEmptyStateState extends State<CodexEmptyState> {
  final _input = TextEditingController();

  @override
  void dispose() {
    _input.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return Center(
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 640),
        child: Padding(
          padding: const EdgeInsets.all(24),
          child: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Text(
                '我们要做什么？',
                textAlign: TextAlign.center,
                style: Theme.of(context).textTheme.headlineMedium?.copyWith(fontWeight: FontWeight.w600),
              ),
              const SizedBox(height: 24),
              Card(
                elevation: 2,
                shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(20)),
                child: Padding(
                  padding: const EdgeInsets.fromLTRB(16, 12, 16, 8),
                  child: Column(
                    children: [
                      TextField(
                        controller: _input,
                        minLines: 2,
                        maxLines: 5,
                        decoration: const InputDecoration(
                          hintText: '描述任务，@提及资源，/ 查看命令…',
                          border: InputBorder.none,
                        ),
                        onSubmitted: (_) => _go(),
                      ),
                      Row(
                        children: [
                          TextButton.icon(
                            onPressed: widget.onNew,
                            icon: const Icon(Icons.add, size: 18),
                            label: const Text('新聊天'),
                          ),
                          const Spacer(),
                          FilledButton(
                            onPressed: _go,
                            style: FilledButton.styleFrom(shape: const CircleBorder(), padding: const EdgeInsets.all(12)),
                            child: const Icon(Icons.arrow_upward),
                          ),
                        ],
                      ),
                    ],
                  ),
                ),
              ),
              if (widget.hasThreads)
                const Padding(
                  padding: EdgeInsets.only(top: 12),
                  child: Text('或从左侧选择一个已有对话继续', textAlign: TextAlign.center),
                ),
            ],
          ),
        ),
      ),
    );
  }

  void _go() {
    final text = _input.text.trim();
    if (text.isEmpty) return;
    _input.clear();
    widget.onSubmit(text);
  }
}

/// Small status readout used in app bars: Working / Waiting / Idle.
class CodexStatusPill extends StatelessWidget {
  const CodexStatusPill({super.key, required this.busy, required this.waitingApproval});

  final bool busy;
  final bool waitingApproval;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final String label;
    final Color dot;
    if (waitingApproval) {
      label = 'Waiting for approval';
      dot = scheme.error;
    } else if (busy) {
      label = 'Working…';
      dot = scheme.tertiary;
    } else {
      label = 'Idle';
      dot = scheme.outline;
    }
    return Container(
      key: const ValueKey('codex-status'),
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 4),
      decoration: BoxDecoration(
        color: scheme.surfaceContainerHighest,
        borderRadius: BorderRadius.circular(999),
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          Icon(Icons.circle, size: 8, color: dot),
          const SizedBox(width: 6),
          Text(label, style: Theme.of(context).textTheme.labelMedium),
        ],
      ),
    );
  }
}

/// Inline approval card (replaces the modal dialog): shows the tool/kind,
/// the summary, and Allow/Deny actions that reply via NMP.
class CodexApprovalCard extends StatelessWidget {
  const CodexApprovalCard({
    super.key,
    required this.approvalId,
    required this.title,
    required this.summary,
    required this.onDecide,
  });

  final String approvalId;
  final String title;
  final String summary;
  final void Function(String approvalId, bool allow) onDecide;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Card(
      key: ValueKey('approval-$approvalId'),
      color: scheme.tertiaryContainer,
      margin: const EdgeInsets.symmetric(vertical: 4),
      child: Padding(
        padding: const EdgeInsets.all(12),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Row(
              children: [
                Icon(Icons.gpp_maybe_outlined, size: 20, color: scheme.onTertiaryContainer),
                const SizedBox(width: 8),
                Expanded(
                  child: Text(title, style: Theme.of(context).textTheme.titleSmall),
                ),
              ],
            ),
            if (summary.isNotEmpty) ...[
              const SizedBox(height: 6),
              SelectableText(summary),
            ],
            const SizedBox(height: 8),
            Row(
              mainAxisAlignment: MainAxisAlignment.end,
              children: [
                TextButton(onPressed: () => onDecide(approvalId, false), child: const Text('Deny')),
                const SizedBox(width: 8),
                FilledButton(onPressed: () => onDecide(approvalId, true), child: const Text('Allow')),
              ],
            ),
          ],
        ),
      ),
    );
  }
}
