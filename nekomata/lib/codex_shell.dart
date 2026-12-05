import 'dart:async';

import 'package:file_picker/file_picker.dart';
import 'package:flutter/material.dart';

import 'composer_autocomplete.dart';
import 'features/review/diff_model.dart';
import 'features/review/review_panel.dart';
import 'features/review/review_scope.dart';
import 'nmp_client.dart';
import 'settings_page.dart';
import 'ui_tokens.dart';

/// Groups threads by their `project_id` (missing → 'default'), preserving
/// first-seen order for stable Codex-style folders.
Map<String, List<Map<String, dynamic>>> groupThreadsByProject(
  List<Map<String, dynamic>> threads,
) {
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
  List<Map<String, dynamic>> threads,
  String query,
) {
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
    this.pickDirectory,
    required this.chatBuilder,
    this.draftChatBuilder,
  });

  final NmpClientBase client;
  final Future<bool> Function(Uri url)? openUrl;
  final Future<String?> Function()? pickDirectory;

  /// Builds the chat view for [thread]; [initialMessage], when non-null,
  /// is sent automatically after the thread opens (used by the empty-state
  /// composer). Kept as a callback so this file never imports the chat view.
  final Widget Function(
    BuildContext context,
    Map<String, dynamic> thread, {
    String? initialMessage,
  })
  chatBuilder;

  /// Optional unified draft chat builder when no thread is selected, so new
  /// conversations reuse the same ChatPage composer with smooth animation.
  final Widget Function(
    BuildContext context,
    Future<Map<String, dynamic>?> Function() ensureThread,
    Widget workspacePicker,
  )?
  draftChatBuilder;

  @override
  State<CodexShell> createState() => _CodexShellState();
}

class _CodexShellState extends State<CodexShell> {
  List<Map<String, dynamic>> _threads = [];
  List<Map<String, dynamic>> _workspaces = [];
  bool _loading = true;
  String? _error;
  String _query = '';
  String? _selectedId;
  String? _activeDraftThreadId;
  int _draftNonce = 0;
  String _selectedProject = 'default';
  String? _pendingMessage;
  String _permMode = 'ask';
  bool _creating = false;
  // Parallel-session liveness: threads with a running turn and threads
  // awaiting approval. Driven by global turn/approval events so background
  // sessions show a working animation while another thread is open.
  final Set<String> _busyThreads = {};
  final Set<String> _approvalThreads = {};
  bool _showReview = false;
  double _reviewWidth = 460;
  ReviewDiffResult? _reviewDiff;
  bool _reviewLoading = false;
  String? _reviewError;
  Timer? _reviewTimer;
  StreamSubscription<Map<String, dynamic>>? _eventsSub;

  @override
  void initState() {
    super.initState();
    _eventsSub = widget.client.events.listen(_onEvent);
    _load();
  }

  @override
  void dispose() {
    _reviewTimer?.cancel();
    _eventsSub?.cancel();
    super.dispose();
  }

  /// Keeps the sidebar/title in sync when the Core renames a thread (AI
  /// auto-title, manual rename, another device) or workspace membership moves.
  void _onEvent(Map<String, dynamic> e) {
    final method = e['__method']?.toString();
    // Parallel-session liveness: global turn/approval events drive the
    // per-thread working animation, even for background sessions.
    if (method == 'turn/started') {
      final tid = e['thread_id']?.toString() ?? '';
      if (tid.isNotEmpty && mounted) {
        setState(() => _busyThreads.add(tid));
      }
      return;
    }
    if (method == 'turn/completed' || method == 'turn/failed') {
      final tid = e['thread_id']?.toString() ?? '';
      if (tid.isNotEmpty && mounted) {
        setState(() {
          _busyThreads.remove(tid);
          _approvalThreads.remove(tid);
        });
      }
      if (method == 'turn/completed') {
        _loadReviewDiff(silent: true);
      }
      return;
    }
    if (method == 'approval/request') {
      final tid = e['thread_id']?.toString() ?? '';
      if (tid.isNotEmpty && mounted) {
        setState(() => _approvalThreads.add(tid));
      }
      return;
    }
    if (method == 'thread/updated') {
      final th = (e['thread'] as Map?)?.cast<String, dynamic>();
      if (th != null) {
        final id = th['id']?.toString();
        if (id == null || id.isEmpty || !mounted) return;
        setState(() {
          final i = _threads.indexWhere((t) => t['id']?.toString() == id);
          if (i >= 0) {
            _threads[i] = th;
          } else if (_selectedId == id) {
            _threads = [..._threads, th];
          }
        });
        return;
      }
      final id = e['thread_id']?.toString();
      final title = e['title']?.toString();
      if (id == null || id.isEmpty || title == null || title.isEmpty) {
        return;
      }
      if (!mounted) return;
      setState(() {
        final i = _threads.indexWhere((t) => t['id']?.toString() == id);
        if (i >= 0) {
          _threads[i] = {..._threads[i], 'title': title};
        }
      });
      return;
    }
    if (method == 'workspace/created' || method == 'workspace/removed') {
      _loadWorkspaces();
      _loadReviewDiff(silent: true);
    }
    if (method == 'workspace/updated') {
      // Trust/permissions only: the conversation diff is unaffected.
      _loadWorkspaces();
    }
    if (method == 'approval/resolved') {
      // Trust approval clears read-only: refresh the sidebar badge at once.
      final kind = e['kind']?.toString() ?? '';
      if (kind == 'trust') {
        _loadWorkspaces();
      }
      final tid = e['thread_id']?.toString() ?? '';
      if (tid.isNotEmpty && mounted) {
        setState(() => _approvalThreads.remove(tid));
      }
      return;
    }
    if (method == 'workspace/diff_updated') {
      final wsId = e['workspace_id']?.toString() ?? 'default';
      if (wsId == _activeWorkspaceId() && mounted) {
        final evThreadId = e['thread_id']?.toString() ?? '';
        if (_selectedId != null && _selectedId!.isNotEmpty) {
          if (evThreadId == _selectedId) {
            setState(() {
              _reviewDiff = ReviewDiffResult.fromJson(e, previous: _reviewDiff);
              _reviewLoading = false;
              _reviewError = null;
            });
          } else if (evThreadId.isEmpty) {
            _loadReviewDiff(silent: true);
          }
        } else if (evThreadId.isEmpty) {
          setState(() {
            _reviewDiff = ReviewDiffResult.fromJson(e, previous: _reviewDiff);
            _reviewLoading = false;
            _reviewError = null;
          });
        }
      }
      return;
    }
    if (method == 'workspace/rolled_back') {
      _loadReviewDiff(silent: true);
    }
  }

  String _activeWorkspaceId() {
    if (_selectedId != null) {
      for (final t in _threads) {
        if (t['id']?.toString() == _selectedId) {
          final pid = t['project_id']?.toString() ?? '';
          if (pid.isNotEmpty) return pid;
          break;
        }
      }
    }
    return _selectedProject.isEmpty ? 'default' : _selectedProject;
  }

  void _toggleReview() {
    final next = !_showReview;
    setState(() => _showReview = next);
    _reviewTimer?.cancel();
    _reviewTimer = null;
    if (next) {
      _loadReviewDiff();
      // Poll slowly: diff scans the working tree on the single NMP
      // connection, so overlapping requests would starve thread/list and
      // config/read (sidebar freeze + settings spinner). The in-flight
      // guard in _loadReviewDiff drops ticks while one is running.
      _reviewTimer = Timer.periodic(const Duration(milliseconds: 5000), (_) {
        if (mounted && _showReview && !_reviewLoading) {
          _loadReviewDiff(silent: true);
        }
      });
    }
  }

  /// True while a diff request is on the wire. Silent loads skip when set,
  /// so event bursts + the poll timer can never pile overlapping
  /// workspace/diff scans onto the single NMP connection.
  bool _reviewInFlight = false;

  Future<void> _loadReviewDiff({bool silent = false}) async {
    if (!mounted) return;
    final threadId = _selectedId;
    if (threadId == null || threadId.isEmpty) {
      setState(() {
        _reviewDiff = null;
        _reviewLoading = false;
        _reviewError = null;
      });
      return;
    }
    if (_reviewInFlight) return;
    _reviewInFlight = true;
    if (!silent) {
      setState(() {
        _reviewLoading = true;
        _reviewError = null;
      });
    }
    try {
      final res = await widget.client.request('workspace/diff', {
        'workspace_id': _activeWorkspaceId(),
        'thread_id': threadId,
      });
      if (!mounted || _selectedId != threadId) return;
      setState(() {
        _reviewDiff = ReviewDiffResult.fromJson(res, previous: _reviewDiff);
        _reviewLoading = false;
        _reviewError = null;
      });
    } catch (e) {
      if (!mounted || _selectedId != threadId) return;
      setState(() {
        _reviewLoading = false;
        if (!silent) {
          _reviewError = '$e';
        }
      });
    } finally {
      _reviewInFlight = false;
    }
  }

  Future<void> _loadWorkspaces() async {
    try {
      final res = await widget.client.request('workspace/list', {});
      final list = ((res['workspaces'] as List?) ?? [])
          .map((e) => (e as Map).cast<String, dynamic>())
          .toList();
      if (!mounted) return;
      setState(() => _workspaces = list);
      // Keep selection valid when workspaces change.
      if (!_workspaces.any((w) => w['id']?.toString() == _selectedProject) &&
          _workspaces.isNotEmpty) {
        // Don't force-switch while a thread is selected; the thread's own
        // project stays authoritative.
        if (_selectedId == null) {
          _selectedProject = _workspaces.first['id']?.toString() ?? 'default';
        }
      }
    } catch (_) {
      // Older Cores lack workspace/list: fall back to thread-derived projects.
      if (!mounted) return;
      setState(() => _workspaces = []);
    }
  }

  Future<void> _createWorkspace() async {
    final nameCtrl = TextEditingController();
    final branchCtrl = TextEditingController();
    final baseCtrl = TextEditingController();
    final pathCtrl = TextEditingController();
    var addExisting = false;
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => StatefulBuilder(
        builder: (ctx, setD) => AlertDialog(
          title: const Text('添加工作区'),
          content: SizedBox(
            width: 440,
            child: SingleChildScrollView(
              child: Column(
                mainAxisSize: MainAxisSize.min,
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  SegmentedButton<bool>(
                    key: const ValueKey('workspace-mode'),
                    segments: const [
                      ButtonSegment(
                        value: false,
                        icon: Icon(Icons.account_tree_outlined, size: 16),
                        label: Text('新建隔离副本'),
                      ),
                      ButtonSegment(
                        value: true,
                        icon: Icon(Icons.folder_open_outlined, size: 16),
                        label: Text('添加现有目录'),
                      ),
                    ],
                    selected: {addExisting},
                    onSelectionChanged: (v) =>
                        setD(() => addExisting = v.first),
                  ),
                  const SizedBox(height: 12),
                  if (addExisting) ...[
                    Row(
                      crossAxisAlignment: CrossAxisAlignment.end,
                      children: [
                        Expanded(
                          child: TextField(
                            key: const ValueKey('workspace-path'),
                            controller: pathCtrl,
                            autofocus: true,
                            decoration: const InputDecoration(
                              labelText: '目录路径',
                              hintText: r'例如 C:\Project\other',
                            ),
                          ),
                        ),
                        const SizedBox(width: 8),
                        OutlinedButton.icon(
                          onPressed: () async {
                            final picker =
                                widget.pickDirectory ??
                                () async {
                                  final uri = await FilePicker.pickDirectory(
                                    dialogTitle: '选择工作区目录',
                                  );
                                  return uri?.toFilePath();
                                };
                            final picked = await picker();
                            if (picked != null && picked.isNotEmpty) {
                              pathCtrl.text = picked;
                              if (nameCtrl.text.trim().isEmpty) {
                                final parts = picked
                                    .split(RegExp(r'[/\\]+'))
                                    .where((s) => s.isNotEmpty)
                                    .toList();
                                if (parts.isNotEmpty) {
                                  nameCtrl.text = parts.last;
                                }
                              }
                            }
                          },
                          icon: const Icon(Icons.folder_open, size: 16),
                          label: const Text('选择目录'),
                        ),
                      ],
                    ),
                    const SizedBox(height: 8),
                    TextField(
                      key: const ValueKey('workspace-name'),
                      controller: nameCtrl,
                      decoration: const InputDecoration(
                        labelText: '名称 (可选)',
                        hintText: '留空则使用目录名',
                      ),
                    ),
                    const SizedBox(height: 10),
                    Text(
                      '只登记现有目录，不会移动或删除文件；首次使用时仍需信任该工作区。',
                      style: TextStyle(
                        fontSize: 12,
                        color: Theme.of(ctx).colorScheme.outline,
                      ),
                    ),
                  ] else ...[
                    TextField(
                      key: const ValueKey('workspace-name'),
                      controller: nameCtrl,
                      autofocus: true,
                      decoration: const InputDecoration(
                        labelText: '名称 (如 login)',
                        hintText: '[A-Za-z0-9_-]+',
                      ),
                    ),
                    const SizedBox(height: 8),
                    TextField(
                      controller: branchCtrl,
                      decoration: const InputDecoration(
                        labelText: '分支 (可选，空=detached)',
                        hintText: '留空则 git worktree --detach',
                      ),
                    ),
                    const SizedBox(height: 8),
                    TextField(
                      controller: baseCtrl,
                      decoration: const InputDecoration(
                        labelText: '基点 (可选，默认 HEAD)',
                      ),
                    ),
                  ],
                ],
              ),
            ),
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(ctx, false),
              child: const Text('取消'),
            ),
            FilledButton(
              onPressed: () => Navigator.pop(ctx, true),
              child: Text(addExisting ? '添加' : '创建'),
            ),
          ],
        ),
      ),
    );
    if (ok != true) return;
    final name = nameCtrl.text.trim();
    final path = pathCtrl.text.trim();
    if (addExisting && path.isEmpty) {
      if (!mounted) return;
      ScaffoldMessenger.of(context)
          .showSnackBar(const SnackBar(content: Text('请填写要添加的目录路径')));
      return;
    }
    if (!addExisting && name.isEmpty) return;
    try {
      final res = addExisting
          ? await widget.client.request('workspace/add', {
              'name': name,
              'path': path,
            })
          : await widget.client.request('workspace/create', {
              'name': name,
              'branch': branchCtrl.text.trim(),
              'base': baseCtrl.text.trim(),
            });
      final ws = (res['workspace'] as Map?)?.cast<String, dynamic>() ?? {};
      await _loadWorkspaces();
      if (!mounted) return;
      final id = ws['id']?.toString() ?? name;
      setState(() => _selectedProject = id);
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('工作区 $id ${addExisting ? '已添加' : '已创建'}')),
      );
    } catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('添加工作区失败：$e')));
    }
  }

  Future<void> _autoTitle(String threadId) async {
    try {
      final res = await widget.client.request('thread/autotitle', {
        'thread_id': threadId,
        'force': true,
      });
      final th = (res['thread'] as Map?)?.cast<String, dynamic>();
      final title = res['title']?.toString() ?? th?['title']?.toString();
      if (!mounted) return;
      if (th != null) {
        setState(() {
          final i = _threads.indexWhere((t) => t['id']?.toString() == threadId);
          if (i >= 0) {
            _threads[i] = th;
          }
        });
      }
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text(title == null ? '标题已更新' : '标题：$title')),
      );
    } catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('生成标题失败：$e')));
    }
  }

  Future<void> _removeWorkspace(String id) async {
    if (id == 'default') {
      ScaffoldMessenger.of(context)
          .showSnackBar(const SnackBar(content: Text('默认工作区不可删除')));
      return;
    }
    var force = false;
    Map<String, dynamic>? ws;
    for (final w in _workspaces) {
      if (w['id']?.toString() == id) {
        ws = w;
        break;
      }
    }
    final linked = ws?['linked'] == true;
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => StatefulBuilder(
        builder: (ctx, setD) => AlertDialog(
          title: Text('${linked ? '移除' : '删除'}工作区 $id？'),
          content: Column(
            mainAxisSize: MainAxisSize.min,
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Text(
                linked
                    ? '仅从工作区列表移除，不会删除磁盘上的目录和文件。'
                    : '将删除隔离目录 (git worktree remove)。',
              ),
              CheckboxListTile(
                value: force,
                contentPadding: EdgeInsets.zero,
                controlAffinity: ListTileControlAffinity.leading,
                title: Text(linked ? '同时处理关联会话' : '强制删除 (含未提交改动/关联会话)'),
                onChanged: (v) => setD(() => force = v ?? false),
              ),
            ],
          ),
          actions: [
            TextButton(
              onPressed: () => Navigator.pop(ctx, false),
              child: const Text('取消'),
            ),
            FilledButton(
              onPressed: () => Navigator.pop(ctx, true),
              child: Text(linked ? '移除' : '删除'),
            ),
          ],
        ),
      ),
    );
    if (ok != true) return;
    try {
      await widget.client.request('workspace/remove', {
        'id': id,
        'force': force,
      });
      await _loadWorkspaces();
      await _load();
    } catch (e) {
      if (!mounted) return;
      final msg = e.toString();
      // Server refuses when threads remain. Offer one-tap force retry so a
      // stale/huge workspace that freezes diff scans can still be dropped.
      if (!force &&
          (msg.contains('workspace has threads') ||
              msg.contains('retry with force'))) {
        ScaffoldMessenger.of(context).showSnackBar(
          SnackBar(
            content: Text('该工作区还有会话，先勾选强制再删，或点这里强制删除：$msg'),
            action: SnackBarAction(
              label: '强制删除',
              onPressed: () => _removeWorkspaceForced(id),
            ),
          ),
        );
        return;
      }
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('删除失败：$e')));
    }
  }

  Future<void> _removeWorkspaceForced(String id) async {
    try {
      await widget.client.request('workspace/remove', {
        'id': id,
        'force': true,
      });
      await _loadWorkspaces();
      await _load();
      if (!mounted) return;
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('工作区 $id 已强制删除')));
    } catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('删除失败：$e')));
    }
  }

  Future<void> _moveThread(String threadId, String targetId) async {
    try {
      await widget.client.request('thread/move', {
        'thread_id': threadId,
        'workspace_id': targetId,
      });
      await _load();
      if (!mounted) return;
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('已搬移到 $targetId')));
    } catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('搬移失败：$e')));
    }
  }

  void _pickMoveTarget(String threadId) {
    final ids = _workspaces.isNotEmpty
        ? _workspaces.map((w) => w['id'].toString()).toList()
        : groupThreadsByProject(_threads).keys.toList();
    showDialog(
      context: context,
      builder: (ctx) => SimpleDialog(
        title: const Text('搬移到工作区'),
        children: [
          for (final id in ids)
            SimpleDialogOption(
              onPressed: () {
                Navigator.pop(ctx);
                _moveThread(threadId, id);
              },
              child: Text(id),
            ),
        ],
      ),
    );
  }

  Future<void> _load() async {
    setState(() {
      _loading = true;
      _error = null;
    });
    // Workspaces first (best-effort): old Cores fall back to thread projects.
    await _loadWorkspaces();
    try {
      final res = await widget.client.request('thread/list', {'limit': 200});
      final list = ((res['threads'] as List?) ?? [])
          .map((e) => (e as Map).cast<String, dynamic>())
          .toList();
      // Best-effort composer hints (never blocks the thread list).
      String permMode = 'ask';
      try {
        final cfg = await widget.client.request('config/read', {
          'keys': ['permissions'],
        });
        final c = (cfg['config'] as Map?)?.cast<String, dynamic>() ?? {};
        final perms = (c['permissions'] as Map?)?.cast<String, dynamic>() ?? {};
        permMode = perms['mode']?.toString() ?? 'ask';
      } catch (_) {}
      if (!mounted) return;
      setState(() {
        _threads = list;
        _permMode = permMode;
        // Drop selection if the thread vanished server-side.
        if (_selectedId != null &&
            !_threads.any((t) => t['id']?.toString() == _selectedId)) {
          _selectedId = null;
        }
      });
      _loadReviewDiff(silent: true);
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  void _select(Map<String, dynamic> th) {
    setState(() {
      _activeDraftThreadId = null;
      _selectedId = th['id']?.toString();
      final pid = th['project_id']?.toString() ?? '';
      final next = pid.isEmpty ? 'default' : pid;
      // Stale project_ids (pre-workspace DB rows) must not poison the target
      // for new threads: fall back to default when workspaces are known.
      if (_workspaces.isNotEmpty &&
          !_workspaces.any((w) => w['id']?.toString() == next)) {
        _selectedProject = 'default';
      } else {
        _selectedProject = next;
      }
      _pendingMessage = null;
    });
    _loadReviewDiff(silent: true);
  }

  void _startNewDraft() {
    if (_selectedId == null &&
        _activeDraftThreadId == null &&
        _pendingMessage == null) {
      return;
    }
    setState(() {
      _draftNonce++;
      _activeDraftThreadId = null;
      _selectedId = null;
      _pendingMessage = null;
      _reviewDiff = null;
      _reviewError = null;
    });
  }

  Future<Map<String, dynamic>?> _ensureDraftThread() async {
    if (_creating) return null;
    _creating = true;
    var target = _selectedProject;
    if (_workspaces.isNotEmpty &&
        !_workspaces.any((w) => w['id']?.toString() == target)) {
      target = 'default';
      _selectedProject = target;
    }
    try {
      final th = await widget.client.request('thread/create', {
        'project_id': target,
        'title': 'New thread',
      });
      final newId = th['id']?.toString();
      if (newId == null || newId.isEmpty) {
        throw StateError('Core 返回了空 thread id');
      }
      await _load();
      if (!mounted) return null;
      final created = Map<String, dynamic>.from(th);
      setState(() {
        if (!_threads.any((t) => t['id']?.toString() == newId)) {
          _threads = [..._threads, created];
        }
        _activeDraftThreadId = newId;
        _selectedId = newId;
        _pendingMessage = null;
      });
      _loadReviewDiff(silent: true);
      return created;
    } catch (e) {
      if (!mounted) return null;
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text(e.toString())));
      return null;
    } finally {
      _creating = false;
    }
  }

  Future<bool> _createThread({String? message}) async {
    if (_creating) return false;
    _creating = true;
    var target = _selectedProject;
    if (_workspaces.isNotEmpty &&
        !_workspaces.any((w) => w['id']?.toString() == target)) {
      target = 'default';
      _selectedProject = target;
    }
    try {
      final th = await widget.client.request('thread/create', {
        'project_id': target,
        'title': 'New thread',
      });
      final newId = th['id']?.toString();
      if (newId == null || newId.isEmpty) {
        throw StateError('Core 返回了空 thread id');
      }
      await _load();
      if (!mounted) return false;
      setState(() {
        // _load 之后仍做一次本地兜底：即使列表因过滤/竞态暂时不含新
        // thread，也要让聊天页挂载并把 pending 消息真正发出去，
        // 而不是停留在空态把消息丢掉（发送无反应的根因之一）。
        if (!_threads.any((t) => t['id']?.toString() == newId)) {
          _threads = [..._threads, Map<String, dynamic>.from(th)];
        }
        _selectedId = newId;
        _pendingMessage = message;
      });
      _loadReviewDiff(silent: true);
      return true;
    } catch (e) {
      if (!mounted) return false;
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text(e.toString())));
      return false;
    } finally {
      _creating = false;
    }
  }

  void _openSettings() {
    Navigator.of(context).push(
      MaterialPageRoute(builder: (_) => SettingsPage(client: widget.client)),
    );
  }

  @override
  Widget build(BuildContext context) {
    final wide = MediaQuery.sizeOf(context).width >= 900;
    final sidebar = ThreadSidebar(
      threads: _threads,
      workspaces: _workspaces,
      loading: _loading,
      error: _error,
      query: _query,
      onQuery: (v) => setState(() => _query = v),
      selectedId: _selectedId,
      busyThreadIds: _busyThreads,
      approvalThreadIds: _approvalThreads,
      onSelect: (th) {
        _select(th);
        if (!wide) Navigator.of(context).maybePop();
      },
      onNew: _startNewDraft,
      onRetry: _load,
      onOpenSettings: _openSettings,
      projectForNew: _selectedProject,
      selectedProject: _selectedProject,
      onPickProject: (p) => setState(() => _selectedProject = p),
      onNewWorkspace: _createWorkspace,
      onRemoveWorkspace: _removeWorkspace,
      onMoveThread: _pickMoveTarget,
      onAutoTitle: _autoTitle,
    );
    return Scaffold(
      backgroundColor: Theme.of(context).scaffoldBackgroundColor,
      appBar: wide
          ? null
          : AppBar(
              title: const Text('Nekomata'),
              actions: [
                IconButton(
                  icon: const Icon(Icons.settings_outlined),
                  onPressed: _openSettings,
                  tooltip: '设置',
                ),
              ],
            ),
      drawer: wide ? null : Drawer(child: SafeArea(child: sidebar)),
      body: ReviewPanelScope(
        isOpen: _showReview,
        diff: _reviewDiff,
        loading: _reviewLoading,
        onToggle: _toggleReview,
        onRefresh: _loadReviewDiff,
        child: wide
            ? Row(
                children: [
                  _iconRail(),
                  SizedBox(width: 280, child: sidebar),
                  const VerticalDivider(width: 1),
                  Expanded(child: _chatOrEmpty()),
                  if (_showReview) ...[
                    _ReviewResizeHandle(
                      onDrag: (dx) => setState(() {
                        _reviewWidth = (_reviewWidth - dx).clamp(320.0, 760.0);
                      }),
                    ),
                    SizedBox(
                      width: _reviewWidth,
                      child: ReviewPanel(
                        diff: _reviewDiff,
                        loading: _reviewLoading,
                        error: _reviewError,
                        onRefresh: _loadReviewDiff,
                        onClose: () => setState(() => _showReview = false),
                      ),
                    ),
                  ],
                ],
              )
            : (_showReview
                  ? ReviewPanel(
                      diff: _reviewDiff,
                      loading: _reviewLoading,
                      error: _reviewError,
                      onRefresh: _loadReviewDiff,
                      onClose: () => setState(() => _showReview = false),
                    )
                  : _chatOrEmpty()),
      ),
    );
  }

  /// Slim icon rail matching the reference desktop shell: dark rounded home
  /// button at top, clean outline actions, and a muted bottom avatar badge.
  Widget _iconRail() {
    final isHome = _selectedId == null;
    return Container(
      width: 52,
      decoration: const BoxDecoration(
        color: NekomataColors.sidebar,
        border: Border(right: BorderSide(color: NekomataColors.borderSubtle)),
      ),
      child: SafeArea(
        child: Column(
          children: [
            const SizedBox(height: 10),
            Tooltip(
              message: '主页',
              child: InkWell(
                onTap: _startNewDraft,
                borderRadius: BorderRadius.circular(10),
                child: AnimatedContainer(
                  duration: const Duration(milliseconds: 160),
                  curve: Curves.easeOutCubic,
                  width: 34,
                  height: 34,
                  decoration: BoxDecoration(
                    color: isHome
                        ? NekomataColors.textPrimary
                        : Colors.transparent,
                    borderRadius: BorderRadius.circular(10),
                  ),
                  child: Icon(
                    isHome ? Icons.home_rounded : Icons.home_outlined,
                    size: 19,
                    color: isHome ? Colors.white : NekomataColors.textSecondary,
                  ),
                ),
              ),
            ),
            const SizedBox(height: 6),
            IconButton(
              icon: const Icon(Icons.edit_square, size: 19),
              tooltip: '新聊天',
              onPressed: _startNewDraft,
            ),
            IconButton(
              key: const ValueKey('rail-review-toggle'),
              icon: Badge(
                isLabelVisible:
                    _reviewDiff != null && _reviewDiff!.files.isNotEmpty,
                label: Text(
                  '${_reviewDiff?.files.length ?? 0}',
                  style: const TextStyle(fontSize: 9.5),
                ),
                backgroundColor: _showReview
                    ? NekomataColors.primary
                    : NekomataColors.textSecondary,
                child: Icon(
                  Icons.rate_review_outlined,
                  size: 19,
                  color: _showReview ? NekomataColors.primary : null,
                ),
              ),
              tooltip: _showReview ? '收起 Review' : '打开 Review',
              onPressed: _toggleReview,
            ),
            IconButton(
              icon: const Icon(Icons.tune_outlined, size: 19),
              tooltip: '设置',
              onPressed: _openSettings,
            ),
            const Spacer(),
            const Tooltip(
              message: 'Nekomata',
              child: _RailAvatar(),
            ),
            const SizedBox(height: 12),
          ],
        ),
      ),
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
    final Widget content;
    if (th == null && widget.draftChatBuilder != null) {
      final projects = _workspaces.isNotEmpty
          ? _workspaces.map((w) => w['id'].toString()).toList()
          : groupThreadsByProject(_threads).keys.toList();
      final picker = _WorkspaceChip(
        projects: projects,
        selected: _selectedProject,
        labelPrefix: _workspaces.isNotEmpty ? '工作区' : '项目',
        onPick: (p) => setState(() => _selectedProject = p),
        onNewWorkspace: _createWorkspace,
      );
      content = KeyedSubtree(
        key: ValueKey('unified-draft-chat-$_draftNonce'),
        child: widget.draftChatBuilder!(context, _ensureDraftThread, picker),
      );
    } else if (th != null &&
        _activeDraftThreadId == th['id']?.toString() &&
        widget.draftChatBuilder != null) {
      content = KeyedSubtree(
        key: ValueKey('unified-draft-chat-$_draftNonce'),
        child: widget.draftChatBuilder!(
          context,
          _ensureDraftThread,
          const SizedBox.shrink(),
        ),
      );
    } else if (th == null) {
      final projects = _workspaces.isNotEmpty
          ? _workspaces.map((w) => w['id'].toString()).toList()
          : groupThreadsByProject(_threads).keys.toList();
      content = CodexEmptyState(
        key: const ValueKey('codex-empty-state'),
        hasThreads: _threads.isNotEmpty,
        onNew: _startNewDraft,
        onSubmit: (text) => _createThread(message: text),
        projects: projects,
        selectedProject: _selectedProject,
        onPickProject: (p) => setState(() => _selectedProject = p),
        onNewWorkspace: _createWorkspace,
        onOpenSettings: _openSettings,
        modelLabel: null,
        permissionMode: _permMode,
        projectsLabel: _workspaces.isNotEmpty ? '工作区' : '项目',
      );
    } else {
      content = KeyedSubtree(
        key: ValueKey('thread-view-${th['id']}'),
        child: widget.chatBuilder(context, th, initialMessage: _pendingMessage),
      );
    }
    return AnimatedSwitcher(
      duration: const Duration(milliseconds: 260),
      switchInCurve: Curves.easeOutCubic,
      switchOutCurve: Curves.easeInCubic,
      transitionBuilder: (child, anim) => FadeTransition(
        opacity: anim,
        child: SlideTransition(
          position: Tween<Offset>(
            begin: const Offset(0, 0.02),
            end: Offset.zero,
          ).animate(anim),
          child: child,
        ),
      ),
      child: content,
    );
  }
}

/// Left pane: search, new-chat button, project folders, recent threads,
/// connection footer. Settings lives in the icon rail (wide) / AppBar
/// (narrow); the sidebar itself shows no settings gear.
class ThreadSidebar extends StatelessWidget {
  const ThreadSidebar({
    super.key,
    required this.threads,
    this.workspaces = const [],
    required this.loading,
    required this.error,
    required this.query,
    required this.onQuery,
    required this.selectedId,
    this.busyThreadIds = const {},
    this.approvalThreadIds = const {},
    required this.onSelect,
    required this.onNew,
    required this.onRetry,
    required this.onOpenSettings,
    required this.projectForNew,
    this.selectedProject,
    this.onPickProject,
    this.onNewWorkspace,
    this.onRemoveWorkspace,
    this.onMoveThread,
    this.onAutoTitle,
  });

  final List<Map<String, dynamic>> threads;

  /// Workspaces from workspace/list (id/name/path/trusted). Empty = legacy
  /// project grouping from thread project_ids.
  final List<Map<String, dynamic>> workspaces;
  final bool loading;
  final String? error;
  final String query;
  final ValueChanged<String> onQuery;
  final String? selectedId;

  /// Threads with a running turn (working animation) and threads awaiting
  /// approval. Driven by global turn/approval events for parallel sessions.
  final Set<String> busyThreadIds;
  final Set<String> approvalThreadIds;

  final ValueChanged<Map<String, dynamic>> onSelect;
  final VoidCallback onNew;
  final VoidCallback onRetry;
  final VoidCallback onOpenSettings;
  final String projectForNew;

  /// Project used for the next created thread (defaults to [projectForNew]).
  final String? selectedProject;

  /// Switches the target project for new threads; absent = header is static.
  final ValueChanged<String>? onPickProject;

  /// Creates an isolated worktree (opencode worktree_create).
  final VoidCallback? onNewWorkspace;

  /// Removes a workspace by id (opencode worktree_remove).
  final ValueChanged<String>? onRemoveWorkspace;

  /// Moves a thread into another workspace (opencode session_move).
  final ValueChanged<String>? onMoveThread;

  /// Asks the Core to regenerate a thread title from the conversation
  /// (thread/autotitle, force=true).
  final ValueChanged<String>? onAutoTitle;

  void _showProjects(BuildContext context) {
    final ids = workspaces.isNotEmpty
        ? workspaces.map((w) => w['id'].toString()).toList()
        : groupThreadsByProject(threads).keys.toList();
    if (ids.isEmpty) {
      ScaffoldMessenger.of(context)
          .showSnackBar(const SnackBar(content: Text('还没有项目，先创建一个聊天')));
      return;
    }
    showDialog(
      context: context,
      builder: (ctx) => SimpleDialog(
        title: const Text('选择工作区'),
        children: [
          for (final p in ids)
            SimpleDialogOption(
              onPressed: () {
                Navigator.pop(ctx);
                onPickProject?.call(p);
              },
              child: Text(p),
            ),
          if (onNewWorkspace != null)
            SimpleDialogOption(
              onPressed: () {
                Navigator.pop(ctx);
                onNewWorkspace!.call();
              },
              child: const Text('+ 添加工作区…'),
            ),
        ],
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final visible = filterThreads(threads, query);
    final groups = groupThreadsByProject(visible);
    final recent = visible.take(8).toList();
    final currentProject = selectedProject ?? projectForNew;
    Map<String, dynamic>? currentWs;
    for (final w in workspaces) {
      if (w['id']?.toString() == currentProject) {
        currentWs = w;
        break;
      }
    }
    return Material(
      color: NekomataColors.sidebar,
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(12, 10, 6, 4),
            child: Row(
              children: [
                Expanded(
                  child: InkWell(
                    onTap: onPickProject == null
                        ? null
                        : () => _showProjects(context),
                    borderRadius: BorderRadius.circular(8),
                    child: const Padding(
                      padding: EdgeInsets.symmetric(vertical: 6, horizontal: 6),
                      child: Row(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          Text(
                            'Nekomata',
                            style: TextStyle(
                              fontSize: 16,
                              fontWeight: FontWeight.w700,
                              letterSpacing: -0.2,
                              color: NekomataColors.textPrimary,
                            ),
                          ),
                          SizedBox(width: 2),
                          Icon(
                            Icons.keyboard_arrow_down,
                            size: 18,
                            color: NekomataColors.textMuted,
                          ),
                        ],
                      ),
                    ),
                  ),
                ),
                IconButton(
                  icon: const Icon(Icons.refresh_outlined, size: 18),
                  tooltip: '刷新',
                  visualDensity: VisualDensity.compact,
                  onPressed: onRetry,
                ),
              ],
            ),
          ),
          Padding(
            padding: const EdgeInsets.fromLTRB(10, 2, 10, 4),
            child: InkWell(
              onTap: onNew,
              borderRadius: BorderRadius.circular(8),
              hoverColor: NekomataColors.sidebarHover,
              child: const Padding(
                padding: EdgeInsets.symmetric(horizontal: 10, vertical: 8),
                child: Row(
                  children: [
                    Icon(
                      Icons.edit_square,
                      size: 17,
                      color: NekomataColors.textSecondary,
                    ),
                    SizedBox(width: 9),
                    Text(
                      '新聊天',
                      style: TextStyle(
                        fontSize: 13,
                        fontWeight: FontWeight.w500,
                        color: NekomataColors.textPrimary,
                      ),
                    ),
                  ],
                ),
              ),
            ),
          ),
          Padding(
            padding: const EdgeInsets.fromLTRB(10, 2, 10, 6),
            child: TextField(
              style: const TextStyle(
                fontSize: 12.5,
                color: NekomataColors.textPrimary,
              ),
              decoration: InputDecoration(
                hintText: '搜索聊天',
                hintStyle: const TextStyle(
                  fontSize: 12.5,
                  color: NekomataColors.textHint,
                ),
                prefixIcon: const Icon(
                  Icons.search,
                  size: 16,
                  color: NekomataColors.textHint,
                ),
                prefixIconConstraints: const BoxConstraints(
                  minWidth: 34,
                  minHeight: 32,
                ),
                contentPadding: const EdgeInsets.symmetric(
                  horizontal: 10,
                  vertical: 7,
                ),
                border: OutlineInputBorder(
                  borderRadius: BorderRadius.circular(8),
                  borderSide: const BorderSide(color: NekomataColors.border),
                ),
                enabledBorder: OutlineInputBorder(
                  borderRadius: BorderRadius.circular(8),
                  borderSide: const BorderSide(color: NekomataColors.border),
                ),
                focusedBorder: OutlineInputBorder(
                  borderRadius: BorderRadius.circular(8),
                  borderSide: const BorderSide(
                    color: NekomataColors.composerFocusBorder,
                  ),
                ),
                isDense: true,
                filled: true,
                fillColor: NekomataColors.canvas,
              ),
              onChanged: onQuery,
            ),
          ),
          Expanded(
            child: loading
                ? const Center(
                    child: SizedBox(
                      width: 20,
                      height: 20,
                      child: CircularProgressIndicator(strokeWidth: 2),
                    ),
                  )
                : error != null
                ? Center(
                    child: Padding(
                      padding: const EdgeInsets.all(16),
                      child: Column(
                        mainAxisSize: MainAxisSize.min,
                        children: [
                          Text(
                            error!,
                            textAlign: TextAlign.center,
                            style: const TextStyle(
                              fontSize: 12.5,
                              color: NekomataColors.textSecondary,
                            ),
                          ),
                          const SizedBox(height: 8),
                          TextButton(
                            onPressed: onRetry,
                            child: const Text('重试'),
                          ),
                        ],
                      ),
                    ),
                  )
                : visible.isEmpty && workspaces.isEmpty
                ? const Center(
                    child: Text(
                      '没有匹配的对话',
                      style: TextStyle(
                        fontSize: 12.5,
                        color: NekomataColors.textMuted,
                      ),
                    ),
                  )
                : ListView(
                    padding: const EdgeInsets.only(bottom: 10),
                    children: [
                      Padding(
                        padding: const EdgeInsets.fromLTRB(16, 8, 10, 2),
                        child: Row(
                          children: [
                            Expanded(
                              child: Text(
                                workspaces.isNotEmpty ? '工作区' : '项目',
                                style: const TextStyle(
                                  fontSize: 11.5,
                                  fontWeight: FontWeight.w500,
                                  color: NekomataColors.textMuted,
                                ),
                              ),
                            ),
                            if (onNewWorkspace != null)
                              IconButton(
                                icon: const Icon(Icons.add, size: 16),
                                tooltip: '添加工作区',
                                visualDensity: VisualDensity.compact,
                                padding: EdgeInsets.zero,
                                constraints: const BoxConstraints(
                                  minWidth: 26,
                                  minHeight: 26,
                                ),
                                onPressed: onNewWorkspace,
                              ),
                          ],
                        ),
                      ),
                      if (workspaces.isNotEmpty)
                        for (final ws in workspaces)
                          _workspaceTile(context, ws, groups),
                      if (workspaces.isEmpty)
                        for (final entry in groups.entries)
                          _CollapsibleFolder(
                            key: ValueKey('project-${entry.key}'),
                            title: entry.key,
                            icon: Icons.folder_outlined,
                            initiallyExpanded: true,
                            children: [
                              for (final t in entry.value)
                                _threadTile(context, t),
                            ],
                          ),
                      const Padding(
                        padding: EdgeInsets.fromLTRB(16, 12, 16, 4),
                        child: Text(
                          '最近',
                          style: TextStyle(
                            fontSize: 11.5,
                            fontWeight: FontWeight.w500,
                            color: NekomataColors.textMuted,
                          ),
                        ),
                      ),
                      for (final t in recent)
                        _threadTile(context, t, keySuffix: '-recent'),
                    ],
                  ),
          ),
          const Divider(height: 1),
          Padding(
            padding: const EdgeInsets.symmetric(horizontal: 12, vertical: 8),
            child: Row(
              children: [
                const PulseDot(
                  color: NekomataColors.statusGreen,
                  size: 8,
                  active: false,
                ),
                const SizedBox(width: 9),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      const Text(
                        '已连接',
                        style: TextStyle(
                          fontSize: 12.5,
                          fontWeight: FontWeight.w500,
                          color: NekomataColors.textPrimary,
                        ),
                      ),
                      Text(
                        workspaces.isNotEmpty
                            ? '工作区：$currentProject${currentWs != null && currentWs['trusted'] == false ? ' (只读未信任)' : ''}'
                            : '项目：$currentProject',
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: const TextStyle(
                          fontSize: 11,
                          color: NekomataColors.textMuted,
                        ),
                      ),
                    ],
                  ),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }

  Widget _workspaceTile(
    BuildContext context,
    Map<String, dynamic> ws,
    Map<String, List<Map<String, dynamic>>> groups,
  ) {
    final id = ws['id']?.toString() ?? 'default';
    final label = (ws['name']?.toString().isNotEmpty ?? false)
        ? ws['name'].toString()
        : id;
    final linked = ws['linked'] == true;
    final trusted = ws['trusted'] != false;
    final path = ws['path']?.toString() ?? '';
    final items = groups[id] ?? const [];
    final isCurrent = (selectedProject ?? projectForNew) == id;
    return _CollapsibleFolder(
      key: ValueKey('workspace-$id'),
      title: label,
      subtitle: path.isEmpty ? null : path,
      icon: id == 'default'
          ? Icons.home_outlined
          : (linked ? Icons.folder_open_outlined : Icons.folder_outlined),
      initiallyExpanded: isCurrent || id == 'default',
      badges: [
        if (linked)
          Container(
            margin: const EdgeInsets.only(left: 6),
            padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 1),
            decoration: BoxDecoration(
              color: NekomataColors.sidebarSelected,
              borderRadius: BorderRadius.circular(999),
            ),
            child: const Text(
              '目录',
              style: TextStyle(fontSize: 10, color: NekomataColors.textSecondary),
            ),
          ),
        if (!trusted)
          Container(
            margin: const EdgeInsets.only(left: 6),
            padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 1),
            decoration: BoxDecoration(
              color: NekomataColors.statusRedBg,
              borderRadius: BorderRadius.circular(999),
            ),
            child: const Text(
              '只读',
              style: TextStyle(fontSize: 10, color: NekomataColors.statusRed),
            ),
          ),
      ],
      trailing: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          if (onPickProject != null)
            IconButton(
              icon: Icon(
                Icons.check,
                size: 15,
                color: isCurrent
                    ? NekomataColors.primary
                    : NekomataColors.textMuted,
              ),
              tooltip: '在此新建聊天',
              visualDensity: VisualDensity.compact,
              padding: EdgeInsets.zero,
              constraints: const BoxConstraints(minWidth: 26, minHeight: 26),
              onPressed: () => onPickProject!(id),
            ),
          if (onRemoveWorkspace != null && id != 'default')
            IconButton(
              icon: const Icon(
                Icons.delete_outline,
                size: 15,
                color: NekomataColors.textMuted,
              ),
              tooltip: '删除工作区',
              visualDensity: VisualDensity.compact,
              padding: EdgeInsets.zero,
              constraints: const BoxConstraints(minWidth: 26, minHeight: 26),
              onPressed: () => onRemoveWorkspace!(id),
            ),
        ],
      ),
      children: [
        if (items.isEmpty)
          const Padding(
            padding: EdgeInsets.fromLTRB(32, 4, 12, 4),
            child: Text(
              '空',
              style: TextStyle(fontSize: 12, color: NekomataColors.textHint),
            ),
          ),
        for (final t in items) _threadTile(context, t),
      ],
    );
  }

  Widget _threadTile(
    BuildContext context,
    Map<String, dynamic> t, {
    String keySuffix = '',
  }) {
    final id = t['id']?.toString() ?? '';
    final selected = id.isNotEmpty && id == selectedId;
    final title = (t['title']?.toString().isNotEmpty ?? false)
        ? t['title'].toString()
        : '未命名对话';
    final working = id.isNotEmpty && busyThreadIds.contains(id);
    final awaitingApproval = id.isNotEmpty && approvalThreadIds.contains(id);
    final showActivity = working || awaitingApproval;
    return Padding(
      key: ValueKey('thread-$id$keySuffix'),
      padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 1),
      child: Material(
        color: Colors.transparent,
        child: InkWell(
          onTap: () => onSelect(t),
          borderRadius: BorderRadius.circular(8),
          hoverColor: NekomataColors.sidebarHover,
          child: AnimatedContainer(
            duration: const Duration(milliseconds: 140),
            curve: Curves.easeOutCubic,
            padding: const EdgeInsets.fromLTRB(10, 6, 4, 6),
            decoration: BoxDecoration(
              color: selected
                  ? NekomataColors.sidebarSelected
                  : Colors.transparent,
              borderRadius: BorderRadius.circular(8),
            ),
            child: Row(
              children: [
                if (showActivity)
                  Padding(
                    padding: const EdgeInsets.only(right: 7),
                    child: awaitingApproval && !working
                        ? const PulseDot(
                            color: NekomataColors.statusAmber,
                            size: 7,
                            active: true,
                          )
                        : const StreamingDots(
                            key: ValueKey('thread-working-dots'),
                            color: NekomataColors.primary,
                          ),
                  ),
                Expanded(
                  child: working
                      ? ShimmerText(
                          text: title,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                            fontSize: 13,
                            fontWeight:
                                selected ? FontWeight.w600 : FontWeight.w400,
                            color: selected
                                ? NekomataColors.textPrimary
                                : NekomataColors.textSecondary,
                          ),
                        )
                      : Text(
                          title,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: TextStyle(
                            fontSize: 13,
                            fontWeight:
                                selected ? FontWeight.w600 : FontWeight.w400,
                            color: selected
                                ? NekomataColors.textPrimary
                                : NekomataColors.textSecondary,
                          ),
                        ),
                ),
                if (onMoveThread != null || onAutoTitle != null)
                  PopupMenuButton<String>(
                    icon: const Icon(
                      Icons.more_horiz,
                      size: 16,
                      color: NekomataColors.textMuted,
                    ),
                    padding: EdgeInsets.zero,
                    constraints: const BoxConstraints(
                      minWidth: 26,
                      minHeight: 26,
                    ),
                    tooltip: '会话操作',
                    onSelected: (v) {
                      if (v == 'autotitle') onAutoTitle?.call(id);
                      if (v == 'move') onMoveThread?.call(id);
                    },
                    itemBuilder: (_) => [
                      if (onAutoTitle != null)
                        const PopupMenuItem(
                          value: 'autotitle',
                          child: Text('AI 生成标题'),
                        ),
                      if (onMoveThread != null)
                        const PopupMenuItem(
                          value: 'move',
                          child: Text('搬移到…'),
                        ),
                    ],
                  ),
              ],
            ),
          ),
        ),
      ),
    );
  }
}

/// Smoothly animated collapsible folder used for projects and workspaces in
/// [ThreadSidebar], replacing heavy Material [ExpansionTile] chrome.
class _CollapsibleFolder extends StatefulWidget {
  const _CollapsibleFolder({
    super.key,
    required this.title,
    required this.icon,
    required this.initiallyExpanded,
    required this.children,
    this.subtitle,
    this.badges = const [],
    this.trailing,
  });

  final String title;
  final String? subtitle;
  final IconData icon;
  final bool initiallyExpanded;
  final List<Widget> badges;
  final Widget? trailing;
  final List<Widget> children;

  @override
  State<_CollapsibleFolder> createState() => _CollapsibleFolderState();
}

class _CollapsibleFolderState extends State<_CollapsibleFolder> {
  late bool _expanded = widget.initiallyExpanded;

  @override
  Widget build(BuildContext context) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: [
        Padding(
          padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 1),
          child: InkWell(
            onTap: () => setState(() => _expanded = !_expanded),
            borderRadius: BorderRadius.circular(8),
            hoverColor: NekomataColors.sidebarHover,
            child: Padding(
              padding: const EdgeInsets.fromLTRB(8, 6, 4, 6),
              child: Row(
                children: [
                  AnimatedRotation(
                    turns: _expanded ? 0.25 : 0,
                    duration: const Duration(milliseconds: 160),
                    curve: Curves.easeOutCubic,
                    child: const Icon(
                      Icons.chevron_right,
                      size: 15,
                      color: NekomataColors.textHint,
                    ),
                  ),
                  const SizedBox(width: 4),
                  Icon(
                    widget.icon,
                    size: 16,
                    color: NekomataColors.textSecondary,
                  ),
                  const SizedBox(width: 7),
                  Expanded(
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.start,
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        Row(
                          children: [
                            Flexible(
                              child: Text(
                                widget.title,
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                                style: const TextStyle(
                                  fontSize: 13,
                                  fontWeight: FontWeight.w500,
                                  color: NekomataColors.textPrimary,
                                ),
                              ),
                            ),
                            ...widget.badges,
                          ],
                        ),
                        if (widget.subtitle != null)
                          Text(
                            widget.subtitle!,
                            maxLines: 1,
                            overflow: TextOverflow.ellipsis,
                            style: const TextStyle(
                              fontSize: 10.5,
                              color: NekomataColors.textHint,
                            ),
                          ),
                      ],
                    ),
                  ),
                  if (widget.trailing != null) widget.trailing!,
                ],
              ),
            ),
          ),
        ),
        AnimatedSize(
          duration: const Duration(milliseconds: 180),
          curve: Curves.easeOutCubic,
          alignment: Alignment.topCenter,
          child: _expanded
              ? Padding(
                  padding: const EdgeInsets.only(left: 10),
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    mainAxisSize: MainAxisSize.min,
                    children: widget.children,
                  ),
                )
              : const SizedBox.shrink(),
        ),
      ],
    );
  }
}

/// Empty-state hero mirroring the desktop "我们要做什么？" prompt with a
/// working composer: submitting creates the thread first, then sends.
class CodexEmptyState extends StatefulWidget {
  const CodexEmptyState({
    super.key,
    required this.hasThreads,
    required this.onNew,
    required this.onSubmit,
    this.projects = const [],
    this.projectsLabel = '项目',
    this.selectedProject,
    this.onPickProject,
    this.onNewWorkspace,
    this.onOpenSettings,
    this.modelLabel,
    this.permissionMode = 'ask',
  });

  final bool hasThreads;
  final VoidCallback onNew;

  /// Creates the thread then sends [text]; resolves true on success.
  /// The empty-state composer shows a spinner while pending and restores
  /// the input on failure so taps never look dead.
  final Future<bool> Function(String) onSubmit;

  /// Projects/workspaces for the picker toolbar; empty still shows a hint.
  final List<String> projects;
  final String projectsLabel;
  final String? selectedProject;
  final ValueChanged<String>? onPickProject;

  /// Opens the add-workspace dialog from the picker (optional).
  final VoidCallback? onNewWorkspace;

  /// Opens settings (used by the permission pill and the 插件 toolbar).
  final VoidCallback? onOpenSettings;

  /// Default model label (e.g. "deepseek / deepseek-chat"); null = Default.
  final String? modelLabel;

  /// Effective permissions.mode driving the access pill.
  final String permissionMode;

  @override
  State<CodexEmptyState> createState() => _CodexEmptyStateState();
}

class _CodexEmptyStateState extends State<CodexEmptyState> {
  final _input = TextEditingController();
  final _focus = FocusNode();
  bool _focused = false;
  bool _sending = false;

  @override
  void initState() {
    super.initState();
    _focus.addListener(() {
      if (mounted && _focused != _focus.hasFocus) {
        setState(() => _focused = _focus.hasFocus);
      }
    });
  }

  @override
  void dispose() {
    _focus.dispose();
    _input.dispose();
    super.dispose();
  }

  void _pickProject() {
    final projects = widget.projects;
    if (projects.isEmpty && widget.onNewWorkspace == null) {
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('还没有${widget.projectsLabel}，先直接描述任务即可')),
      );
      return;
    }
    showDialog(
      context: context,
      builder: (ctx) => SimpleDialog(
        title: Text('选择${widget.projectsLabel}'),
        children: [
          for (final p in projects)
            SimpleDialogOption(
              onPressed: () {
                Navigator.pop(ctx);
                widget.onPickProject?.call(p);
              },
              child: Text(p),
            ),
          if (widget.onNewWorkspace != null)
            SimpleDialogOption(
              onPressed: () {
                Navigator.pop(ctx);
                widget.onNewWorkspace!.call();
              },
              child: const Text('+ 添加工作区…'),
            ),
        ],
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    final fullAccess = widget.permissionMode == 'yolo';
    return ColoredBox(
      color: NekomataColors.canvas,
      child: Center(
        child: FadeSlideIn(
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 680),
            child: Padding(
              padding: const EdgeInsets.all(28),
              child: Column(
                mainAxisSize: MainAxisSize.min,
                crossAxisAlignment: CrossAxisAlignment.stretch,
                children: [
                  Text(
                    '我们要做什么？',
                    textAlign: TextAlign.center,
                    style: Theme.of(context).textTheme.headlineSmall?.copyWith(
                      fontWeight: FontWeight.w600,
                      letterSpacing: -0.4,
                      color: NekomataColors.textPrimary,
                    ),
                  ),
                  const SizedBox(height: 6),
                  const Text(
                    '让 Nekomata 读取项目、调用工具，再把结果写回来。',
                    textAlign: TextAlign.center,
                    style: TextStyle(
                      fontSize: 13,
                      color: NekomataColors.textMuted,
                    ),
                  ),
                  const SizedBox(height: 24),
                  ComposerAutocomplete(
                    controller: _input,
                    focusNode: _focus,
                    enableMentions: false,
                    onSubmit: _go,
                    child: AnimatedContainer(
                      duration: const Duration(milliseconds: 160),
                    curve: Curves.easeOutCubic,
                    decoration: BoxDecoration(
                      color: NekomataColors.canvas,
                      borderRadius: BorderRadius.circular(16),
                      border: Border.all(
                        color: _focused
                            ? NekomataColors.composerFocusBorder
                            : NekomataColors.composerBorder,
                        width: _focused ? 1.3 : 1,
                      ),
                      boxShadow: [
                        BoxShadow(
                          color: Colors.black.withValues(
                            alpha: _focused ? 0.06 : 0.03,
                          ),
                          blurRadius: _focused ? 16 : 12,
                          offset: const Offset(0, 3),
                        ),
                      ],
                    ),
                    padding: const EdgeInsets.fromLTRB(16, 10, 10, 10),
                    child: Column(
                      children: [
                        TextField(
                          controller: _input,
                          focusNode: _focus,
                          minLines: 2,
                          maxLines: 5,
                          style: const TextStyle(
                            fontSize: 13.5,
                            height: 1.45,
                            color: NekomataColors.textPrimary,
                          ),
                          decoration: const InputDecoration(
                            hintText: '描述任务，@ 提及资源，/ 查看命令…',
                            hintStyle: TextStyle(
                              fontSize: 13.5,
                              color: NekomataColors.textHint,
                            ),
                            border: InputBorder.none,
                            enabledBorder: InputBorder.none,
                            focusedBorder: InputBorder.none,
                            filled: false,
                            contentPadding: EdgeInsets.symmetric(vertical: 4),
                          ),
                          onSubmitted: (_) => _go(),
                        ),
                        const SizedBox(height: 4),
                        Row(
                          children: [
                            TextButton.icon(
                              onPressed: widget.onNew,
                              icon: const Icon(Icons.add, size: 16),
                              label: const Text(
                                '新聊天',
                                style: TextStyle(fontSize: 12),
                              ),
                            ),
                            const SizedBox(width: 4),
                            InkWell(
                              onTap: widget.onOpenSettings,
                              borderRadius: BorderRadius.circular(999),
                              child: AnimatedContainer(
                                duration: const Duration(milliseconds: 160),
                                padding: const EdgeInsets.symmetric(
                                  horizontal: 10,
                                  vertical: 5,
                                ),
                                decoration: BoxDecoration(
                                  color: fullAccess
                                      ? NekomataColors.statusAmberBg
                                      : NekomataColors.sidebar,
                                  borderRadius: BorderRadius.circular(999),
                                  border: Border.all(
                                    color: fullAccess
                                        ? NekomataColors.statusAmberBorder
                                        : NekomataColors.border,
                                  ),
                                ),
                                child: Row(
                                  mainAxisSize: MainAxisSize.min,
                                  children: [
                                    Icon(
                                      Icons.shield_outlined,
                                      size: 12,
                                      color: fullAccess
                                          ? NekomataColors.statusAmber
                                          : NekomataColors.textMuted,
                                    ),
                                    const SizedBox(width: 5),
                                    Text(
                                      fullAccess ? '完全访问' : '标准模式',
                                      style: TextStyle(
                                        fontSize: 11.5,
                                        fontWeight: FontWeight.w500,
                                        color: fullAccess
                                            ? NekomataColors.statusAmber
                                            : NekomataColors.textSecondary,
                                      ),
                                    ),
                                  ],
                                ),
                              ),
                            ),
                            const Spacer(),
                            if (widget.modelLabel != null)
                              Padding(
                                padding: const EdgeInsets.only(right: 10),
                                child: Text(
                                  widget.modelLabel!,
                                  maxLines: 1,
                                  overflow: TextOverflow.ellipsis,
                                  style: const TextStyle(
                                    fontSize: 11.5,
                                    color: NekomataColors.textMuted,
                                  ),
                                ),
                              ),
                            FilledButton(
                              onPressed: _sending ? null : _go,
                              style: FilledButton.styleFrom(
                                shape: const CircleBorder(),
                                padding: const EdgeInsets.all(10),
                                minimumSize: const Size(36, 36),
                                backgroundColor: NekomataColors.primary,
                              ),
                              child: AnimatedSwitcher(
                                duration: const Duration(milliseconds: 150),
                                child: _sending
                                    ? const SizedBox(
                                        key: ValueKey('sending'),
                                        width: 17,
                                        height: 17,
                                        child: CircularProgressIndicator(
                                          strokeWidth: 2,
                                          color: Colors.white,
                                        ),
                                      )
                                    : const Icon(
                                        Icons.arrow_upward,
                                        key: ValueKey('send'),
                                        size: 18,
                                      ),
                              ),
                            ),
                          ],
                        ),
                      ],
                    ),
                    ),
                  ),
                  const SizedBox(height: 8),
                  Row(
                    mainAxisAlignment: MainAxisAlignment.center,
                    children: [
                      TextButton.icon(
                        onPressed: _pickProject,
                        icon: const Icon(Icons.folder_outlined, size: 15),
                        label: Text(
                          widget.selectedProject == null
                              ? '选择${widget.projectsLabel}'
                              : '${widget.projectsLabel} · ${widget.selectedProject}',
                          style: const TextStyle(fontSize: 12),
                        ),
                      ),
                    ],
                  ),
                  if (widget.hasThreads)
                    const Padding(
                      padding: EdgeInsets.only(top: 10),
                      child: Text(
                        '或从左侧选择一个已有对话继续',
                        textAlign: TextAlign.center,
                        style: TextStyle(
                          fontSize: 12,
                          color: NekomataColors.textHint,
                        ),
                      ),
                    ),
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }

  Future<void> _go() async {
    if (_sending) return;
    final text = _input.text.trim();
    if (text.isEmpty) return;
    setState(() => _sending = true);
    _input.clear();
    bool ok = false;
    try {
      ok = await widget.onSubmit(text);
    } catch (e) {
      ok = false;
      if (mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text('新建对话失败：$e')));
      }
    } finally {
      if (mounted) setState(() => _sending = false);
    }
    if (!ok && mounted && _input.text.trim().isEmpty) {
      _input.text = text;
      _input.selection = TextSelection.collapsed(offset: _input.text.length);
    }
  }
}

/// Small status readout used in app bars: Working / Waiting / Idle.
class CodexStatusPill extends StatelessWidget {
  const CodexStatusPill({
    super.key,
    required this.busy,
    required this.waitingApproval,
  });

  final bool busy;
  final bool waitingApproval;

  @override
  Widget build(BuildContext context) {
    final String label;
    final Color dot;
    final Color bg;
    final Color border;
    if (waitingApproval) {
      label = 'Waiting for approval';
      dot = NekomataColors.statusRed;
      bg = NekomataColors.statusRedBg;
      border = NekomataColors.statusRed.withValues(alpha: 0.25);
    } else if (busy) {
      label = 'Working…';
      dot = NekomataColors.statusAmber;
      bg = NekomataColors.statusAmberBg;
      border = NekomataColors.statusAmberBorder;
    } else {
      label = 'Idle';
      dot = NekomataColors.textHint;
      bg = NekomataColors.sidebar;
      border = NekomataColors.border;
    }
    return AnimatedContainer(
      key: const ValueKey('codex-status'),
      duration: const Duration(milliseconds: 200),
      curve: Curves.easeOutCubic,
      padding: const EdgeInsets.symmetric(horizontal: 10, vertical: 4),
      decoration: BoxDecoration(
        color: bg,
        borderRadius: BorderRadius.circular(999),
        border: Border.all(color: border),
      ),
      child: Row(
        mainAxisSize: MainAxisSize.min,
        children: [
          PulseDot(
            color: dot,
            size: 7,
            active: busy && !waitingApproval,
          ),
          const SizedBox(width: 6),
          AnimatedSwitcher(
            duration: const Duration(milliseconds: 160),
            child: Text(
              label,
              key: ValueKey(label),
              style: const TextStyle(
                fontSize: 11.5,
                fontWeight: FontWeight.w500,
                color: NekomataColors.textSecondary,
              ),
            ),
          ),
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
    return FadeSlideIn(
      key: ValueKey('approval-$approvalId'),
      child: Card(
        color: NekomataColors.canvas,
        elevation: 0,
        shape: RoundedRectangleBorder(
          borderRadius: BorderRadius.circular(12),
          side: const BorderSide(color: NekomataColors.statusAmberBorder),
        ),
        margin: const EdgeInsets.symmetric(vertical: 5),
        child: Padding(
          padding: const EdgeInsets.all(13),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                children: [
                  Container(
                    padding: const EdgeInsets.all(5),
                    decoration: BoxDecoration(
                      color: NekomataColors.statusAmberBg,
                      borderRadius: BorderRadius.circular(7),
                    ),
                    child: const Icon(
                      Icons.gpp_maybe_outlined,
                      size: 16,
                      color: NekomataColors.statusAmber,
                    ),
                  ),
                  const SizedBox(width: 9),
                  Expanded(
                    child: Text(
                      title,
                      style: const TextStyle(
                        fontSize: 13.5,
                        fontWeight: FontWeight.w600,
                        color: NekomataColors.textPrimary,
                      ),
                    ),
                  ),
                ],
              ),
              if (summary.isNotEmpty) ...[
                const SizedBox(height: 8),
                Container(
                  padding: const EdgeInsets.symmetric(
                    horizontal: 10,
                    vertical: 7,
                  ),
                  decoration: BoxDecoration(
                    color: NekomataColors.sidebar,
                    borderRadius: BorderRadius.circular(8),
                  ),
                  child: SelectableText(
                    summary,
                    style: const TextStyle(
                      fontSize: 12.5,
                      color: NekomataColors.textSecondary,
                      fontFamily: 'Consolas',
                      fontFamilyFallback: ['Menlo', 'monospace'],
                    ),
                  ),
                ),
              ],
              const SizedBox(height: 10),
              Row(
                mainAxisAlignment: MainAxisAlignment.end,
                children: [
                  TextButton(
                    onPressed: () => onDecide(approvalId, false),
                    child: const Text('Deny'),
                  ),
                  const SizedBox(width: 8),
                  FilledButton(
                    onPressed: () => onDecide(approvalId, true),
                    child: const Text('Allow'),
                  ),
                ],
              ),
            ],
          ),
        ),
      ),
    );
  }
}


class _WorkspaceChip extends StatelessWidget {
  const _WorkspaceChip({
    required this.projects,
    required this.selected,
    required this.labelPrefix,
    required this.onPick,
    this.onNewWorkspace,
  });

  final List<String> projects;
  final String selected;
  final String labelPrefix;
  final ValueChanged<String> onPick;
  final VoidCallback? onNewWorkspace;

  @override
  Widget build(BuildContext context) {
    final name = selected.isEmpty ? 'default' : selected;
    return ActionChip(
      avatar: const Icon(Icons.folder_outlined, size: 16),
      label: Text('$labelPrefix: $name'),
      onPressed: () {
        showDialog(
          context: context,
          builder: (ctx) => SimpleDialog(
            title: Text('选择$labelPrefix'),
            children: [
              for (final p in projects)
                SimpleDialogOption(
                  onPressed: () {
                    Navigator.pop(ctx);
                    onPick(p);
                  },
                  child: Row(
                    children: [
                      Expanded(child: Text(p)),
                      if (p == name) const Icon(Icons.check, size: 18),
                    ],
                  ),
                ),
              if (onNewWorkspace != null)
                SimpleDialogOption(
                  onPressed: () {
                    Navigator.pop(ctx);
                    onNewWorkspace!.call();
                  },
                  child: const Text('+ 添加工作区…'),
                ),
            ],
          ),
        );
      },
    );
  }
}

class _ReviewResizeHandle extends StatefulWidget {
  const _ReviewResizeHandle({required this.onDrag});

  final ValueChanged<double> onDrag;

  @override
  State<_ReviewResizeHandle> createState() => _ReviewResizeHandleState();
}

class _ReviewResizeHandleState extends State<_ReviewResizeHandle> {
  bool _hover = false;

  @override
  Widget build(BuildContext context) {
    return MouseRegion(
      cursor: SystemMouseCursors.resizeLeftRight,
      onEnter: (_) => setState(() => _hover = true),
      onExit: (_) => setState(() => _hover = false),
      child: GestureDetector(
        behavior: HitTestBehavior.translucent,
        onHorizontalDragUpdate: (d) => widget.onDrag(d.delta.dx),
        child: Container(
          width: 5,
          color: _hover
              ? NekomataColors.primary.withValues(alpha: 0.18)
              : Colors.transparent,
          alignment: Alignment.center,
          child: Container(
            width: 1,
            color: _hover ? NekomataColors.primary : NekomataColors.border,
          ),
        ),
      ),
    );
  }
}

/// Bottom rail avatar badge. Display-only: the single settings entry lives
/// in the rail tune button (wide) / AppBar (narrow).
class _RailAvatar extends StatelessWidget {
  const _RailAvatar();

  @override
  Widget build(BuildContext context) {
    return Container(
      width: 28,
      height: 28,
      decoration: BoxDecoration(
        color: NekomataColors.sidebarSelected,
        shape: BoxShape.circle,
        border: Border.all(color: NekomataColors.border),
      ),
      alignment: Alignment.center,
      child: const Text(
        'N',
        style: TextStyle(
          color: NekomataColors.textSecondary,
          fontSize: 11,
          fontWeight: FontWeight.w700,
        ),
      ),
    );
  }
}
