import 'dart:async';

import 'package:flutter/foundation.dart';
import 'package:flutter/material.dart';
import 'package:flutter/rendering.dart';
import 'package:flutter/scheduler.dart';
import 'package:flutter/services.dart';
import 'package:gpt_markdown/gpt_markdown.dart';
import 'package:url_launcher/url_launcher.dart';

import '../../app_sandbox.dart';
import '../../codex_shell.dart';
import '../../composer_autocomplete.dart';
import '../../mcp_app_view.dart';
import '../../mentions.dart';
import '../../nmp_client.dart';
import '../../tool_activity.dart';
import '../../ui_tokens.dart';
import '../review/review_scope.dart';
import 'dialogs.dart';
import 'smooth_grow_box.dart';
import 'stream_speed.dart';
import 'thinking_block.dart';

class ChatPage extends StatefulWidget {
  const ChatPage({
    super.key,
    required this.client,
    required this.thread,
    this.openUrl,
    this.initialMessage,
    this.onCreateThread,
    this.emptyHeader,
  });
  final NmpClientBase client;
  final Map<String, dynamic> thread;

  /// Opens a URL in the system browser. Defaults to url_launcher's external
  /// application mode; tests inject a fake.
  final Future<bool> Function(Uri url)? openUrl;

  /// Optional first message, sent automatically after the thread opens.
  /// Used by the empty-state composer so a new chat can start inline.
  final String? initialMessage;

  /// Called when sending a message from draft mode (`thread['id']` empty).
  /// Returns the created thread map so ChatPage can attach and send smoothly
  /// without unmounting the composer.
  final Future<Map<String, dynamic>?> Function()? onCreateThread;

  /// Optional widget rendered inside the empty-state hero (e.g. workspace picker).
  final Widget? emptyHeader;

  @override
  State<ChatPage> createState() => _ChatPageState();
}

/// Immutable per-frame snapshot pushed to one active streaming bubble or
/// thinking card via its own [ValueNotifier], keeping [ChatPage] completely
/// free of per-token rebuilds.
class _StreamSnapshot {
  const _StreamSnapshot({
    required this.text,
    required this.charactersPerSecond,
    required this.tokensPerSecond,
    required this.isActive,
    required this.durationMs,
  });

  final String text;
  final double charactersPerSecond;
  final double tokensPerSecond;
  final bool isActive;
  final int? durationMs;
}

class _LiveStreamItem {
  _LiveStreamItem({
    required this.id,
    required this.kind,
    required this.startedAt,
    required double initialCps,
  }) : notifier = ValueNotifier<_StreamSnapshot>(
          _StreamSnapshot(
            text: '',
            charactersPerSecond: initialCps,
            tokensPerSecond: 0,
            isActive: true,
            durationMs: null,
          ),
        );

  final String id;
  final String kind; // 'reasoning' | 'assistant_message'
  final DateTime startedAt;
  DateTime? endedAt;
  final StringBuffer buffer = StringBuffer();
  final ValueNotifier<_StreamSnapshot> notifier;
  bool dirty = false;

  bool get isReasoning => kind == 'reasoning';
  bool get isActive => endedAt == null;

  int get elapsedMs =>
      (endedAt ?? DateTime.now()).difference(startedAt).inMilliseconds;

  void push(double cps, double tps) {
    dirty = false;
    notifier.value = _StreamSnapshot(
      text: buffer.toString(),
      charactersPerSecond: cps,
      tokensPerSecond: tps,
      isActive: isActive,
      durationMs: isActive ? null : elapsedMs,
    );
  }

  void markFinished(double cps, double tps) {
    if (endedAt != null) return;
    endedAt = DateTime.now();
    push(cps, tps);
  }

  void dispose() => notifier.dispose();
}

/// Thinking effort options surfaced in the chat composer toolbar.
const List<({String value, String label, String shortLabel, String subtitle})>
_thinkingEffortOptions = [
  (value: '', label: '自动', shortLabel: '思考', subtitle: '遵循模型默认设置'),
  (value: 'off', label: '关闭思考', shortLabel: '关闭', subtitle: '直接回复，不启用思维链'),
  (value: 'low', label: '低 · 快速思考', shortLabel: '低', subtitle: '轻量推理，响应更快'),
  (value: 'medium', label: '中 · 均衡思考', shortLabel: '中', subtitle: '兼顾速度与推理深度'),
  (value: 'high', label: '高 · 深度思考', shortLabel: '高', subtitle: '充分推理，适合复杂问题'),
  (value: 'max', label: '极高 · 最大深度', shortLabel: '极高', subtitle: '最大思考预算，攻克难题'),
];

class _ChatPageState extends State<ChatPage> with TickerProviderStateMixin {
  final _input = TextEditingController();
  final _scroll = SmoothScrollController();
  final List<Map<String, dynamic>> _items = [];
  final Set<String> _historicalIds = {};
  final Map<String, _LiveStreamItem> _streaming = {};
  // VSync-aligned delta delivery: incoming SSE deltas write into per-item
  // StringBuffers and push to each item's own ValueNotifier on the next frame
  // callback, avoiding whole-ChatPage rebuilds during streaming.
  bool _frameFlushScheduled = false;
  final _speedEstimator = StreamSpeedEstimator();
  final _reasoningSpeedEstimator = StreamSpeedEstimator(
    defaultCharsPerSecond: 72.0,
  );
  final _springScroll = SpringScrollFollower(
    omega: 7.5,
    maxOmega: 16.0,
    adaptiveGapStart: 64.0,
    adaptiveGapSpan: 200.0,
  );
  DateTime? _scrollGraceUntil;
  List<ChatEntry>? _entriesCache;
  int _entriesCacheLen = -1;
  bool _scrollScheduled = false;
  bool _autoScrollPinned = true;
  final Map<String, Map<String, dynamic>> _elicits = {};
  final Set<String> _openOAuth = {};
  final Map<String, Map<String, dynamic>> _approvals = {};
  // Quiet-by-default transcript: tool inputs/outputs and hook internals stay
  // collapsed (pi-style). The app bar menu can reveal them for everyone.
  bool _showDetails = false;
  bool _showInternal = false;
  final Set<String> _expandedItems = {};
  // Explicit user toggle overrides for reasoning blocks so live thinking
  // auto-expands during generation and silky-collapses once answering starts,
  // unless the user manually pinned a specific block open or closed.
  final Map<String, bool> _reasoningOverrides = {};
  final Map<String, int> _reasoningDurations = {};
  List<Map<String, dynamic>> _providers = [];
  String? _selectedProvider;
  String? _selectedModel;
  String _reasoningEffort = _lastReasoningEffort;
  StreamSubscription? _sub;
  bool _busy = false;
  bool _sending = false;
  bool _sentInitial = false;
  String? _error;
  // Watchdog: a turn with zero Core events for this long is treated as dead
  // (e.g. the Core restarted mid-turn). Firing resets _busy so the composer
  // never swallows taps silently again; a late server event still applies.
  Timer? _watchdog;
  static const _watchdogTimeout = Duration(seconds: 120);

  String _activeThreadId = '';
  String get _threadId => _activeThreadId;

  @override
  void initState() {
    super.initState();
    _ensureClientCache();
    _activeThreadId = widget.thread['id']?.toString() ?? '';
    _reasoningEffort = _resolveReasoningEffort(_activeThreadId);
    _sub = widget.client.events.listen(_onEvent);
    if (_threadId.isNotEmpty) {
      _openThread().then((_) {
        if (!mounted) return;
        final first = widget.initialMessage;
        if (!_sentInitial && first != null && first.trim().isNotEmpty) {
          _sentInitial = true;
          _sendText(first.trim());
        }
      });
      _loadThreadModel(_threadId);
    }
    _loadProviders();
  }

  @override
  void didUpdateWidget(covariant ChatPage oldWidget) {
    super.didUpdateWidget(oldWidget);
    final oldId = oldWidget.thread['id']?.toString() ?? '';
    final newId = widget.thread['id']?.toString() ?? '';
    if (oldId != newId && newId != _activeThreadId) {
      _activeThreadId = newId;
      _cancelWatchdog();
      _cancelStreamFlush();
      _stopScrollTicker();
      _springScroll.reset();
      _scrollGraceUntil = null;
      _autoScrollPinned = true;
      _speedEstimator.reset();
      _reasoningSpeedEstimator.reset();
      _clearStreaming();
      setState(() {
        _items.clear();
        _historicalIds.clear();
        _approvals.clear();
        _elicits.clear();
        _openOAuth.clear();
        _expandedItems.clear();
        _reasoningOverrides.clear();
        _reasoningDurations.clear();
        _invalidateEntries();
        _busy = false;
        _sending = false;
        _sentInitial = false;
        _error = null;
        _draftModel = null;
        _resolveActiveModel();
        _reasoningEffort = _resolveReasoningEffort(newId);
      });
      if (newId.isNotEmpty) {
        _loadThreadModel(newId);
        _openThread().then((_) {
          if (!mounted) return;
          final first = widget.initialMessage;
          if (!_sentInitial && first != null && first.trim().isNotEmpty) {
            _sentInitial = true;
            _sendText(first.trim());
          }
        });
      }
    } else if (!_sentInitial &&
        widget.initialMessage != null &&
        widget.initialMessage!.trim().isNotEmpty &&
        oldWidget.initialMessage != widget.initialMessage) {
      _sentInitial = true;
      _sendText(widget.initialMessage!.trim());
    }
  }

  Future<void> _loadProviders() async {
    try {
      final providersFut = widget.client.request('provider/list', {});
      final configFut = widget.client
          .request('config/read', {
            'keys': ['profiles', 'recent_models'],
          })
          .catchError((_) => <String, dynamic>{});
      final res = await providersFut;
      final cfgRes = await configFut;
      final list = ((res['providers'] as List?) ?? [])
          .map((e) => (e as Map).cast<String, dynamic>())
          .toList();
      _hydrateGlobalModelConfig(cfgRes);
      if (!mounted) return;
      setState(() {
        _providers = list;
        _resolveActiveModel();
      });
    } catch (_) {
      // Model picker stays hidden when providers fail to load.
    }
  }

  void _hydrateGlobalModelConfig(Map<String, dynamic> cfgRes) {
    final cfg = (cfgRes['config'] as Map?)?.cast<String, dynamic>();
    if (cfg == null) return;
    final profiles = (cfg['profiles'] as Map?)?.cast<String, dynamic>();
    final def = (profiles?['default'] as Map?)?.cast<String, dynamic>();
    final defPid = def?['provider']?.toString() ?? '';
    final defMid = def?['model']?.toString() ?? '';
    _configuredDefault = (defPid.isNotEmpty && defMid.isNotEmpty)
        ? [defPid, defMid]
        : null;

    final recentRaw = cfg['recent_models'] as List?;
    if (recentRaw != null) {
      for (final item in recentRaw) {
        if (item is! Map) continue;
        final pid = item['provider']?.toString() ?? '';
        final mid = item['model']?.toString() ?? '';
        if (pid.isEmpty || mid.isEmpty) continue;
        if (!_recentModels.any((e) => e[0] == pid && e[1] == mid)) {
          if (_recentModels.length < 5) {
            _recentModels.add([pid, mid]);
          }
        }
      }
    }
  }

  Future<void> _loadThreadModel(String tid) async {
    if (tid.isEmpty) return;
    try {
      final res = await widget.client.request('config/read', {
        'thread_id': tid,
        'keys': ['profiles'],
      });
      if (!mounted || _activeThreadId != tid || _userPickedThreads.contains(tid)) {
        return;
      }
      final cfg = (res['config'] as Map?)?.cast<String, dynamic>();
      final profiles = (cfg?['profiles'] as Map?)?.cast<String, dynamic>();
      final def = (profiles?['default'] as Map?)?.cast<String, dynamic>();
      final pid = def?['provider']?.toString() ?? '';
      final mid = def?['model']?.toString() ?? '';
      if (pid.isNotEmpty && mid.isNotEmpty) {
        _threadModels[tid] = [pid, mid];
        if (_providers.isNotEmpty) {
          setState(_resolveActiveModel);
        }
      }
    } catch (_) {
      // Best-effort: older Cores or test fakes may not handle thread config.
    }
  }

  bool _hasModel(String pid, String mid) {
    for (final p in _providers) {
      if (_providerId(p) == pid && _providerModels(p).contains(mid)) {
        return true;
      }
    }
    return false;
  }

  /// OpenCode model selection strategy:
  /// 1) Restore per-thread selection (or current draft selection) if valid.
  /// 2) Otherwise use configured global default (`profiles.default`).
  /// 3) Otherwise inherit the most recently used model across sessions.
  /// 4) Otherwise pick the first available provider/model.
  void _resolveActiveModel() {
    if (_providers.isEmpty) {
      _selectedProvider = null;
      _selectedModel = null;
      return;
    }
    if (_threadId.isNotEmpty) {
      final saved = _threadModels[_threadId];
      if (saved != null && _hasModel(saved[0], saved[1])) {
        _selectedProvider = saved[0];
        _selectedModel = saved[1];
        return;
      }
    } else if (_draftModel != null && _hasModel(_draftModel![0], _draftModel![1])) {
      _selectedProvider = _draftModel![0];
      _selectedModel = _draftModel![1];
      return;
    }
    final cfgDef = _configuredDefault;
    if (cfgDef != null && _hasModel(cfgDef[0], cfgDef[1])) {
      _selectedProvider = cfgDef[0];
      _selectedModel = cfgDef[1];
      return;
    }
    for (final r in _recentModels) {
      if (_hasModel(r[0], r[1])) {
        _selectedProvider = r[0];
        _selectedModel = r[1];
        return;
      }
    }
    for (final p in _providers) {
      final models = _providerModels(p);
      if (models.isNotEmpty) {
        _selectedProvider = _providerId(p);
        _selectedModel = models.first;
        return;
      }
    }
  }

  static String _providerId(Map<String, dynamic> p) {
    for (final k in ['id', 'ID', 'name']) {
      final v = p[k];
      if (v is String && v.isNotEmpty) return v;
    }
    return 'unknown';
  }

  static List<String> _providerModels(Map<String, dynamic> p) {
    for (final k in ['models', 'Models']) {
      final v = p[k];
      if (v is List) return v.map((e) => e.toString()).toList();
    }
    return const [];
  }

  String _modelLabel() {
    if (_selectedProvider == null || _selectedProvider!.isEmpty) {
      return '选择模型';
    }
    if (_selectedModel == null || _selectedModel!.isEmpty) {
      return _selectedProvider!;
    }
    return '$_selectedProvider / $_selectedModel';
  }

  static NmpClientBase? _cacheClient;
  static final List<List<String>> _recentModels = [];
  static final Map<String, List<String>> _threadModels = {};
  static List<String>? _configuredDefault;
  static final Map<String, String> _threadReasoning = {};
  static String _lastReasoningEffort = '';
  List<String>? _draftModel;
  final Set<String> _userPickedThreads = {};

  void _ensureClientCache() {
    if (identical(_cacheClient, widget.client)) return;
    _cacheClient = widget.client;
    _recentModels.clear();
    _threadModels.clear();
    _configuredDefault = null;
    _threadReasoning.clear();
    _lastReasoningEffort = '';
  }

  void _recordRecentModel(String pid, String mid) {
    if (pid.isEmpty || mid.isEmpty) return;
    _recentModels.removeWhere((e) => e[0] == pid && e[1] == mid);
    _recentModels.insert(0, [pid, mid]);
    if (_recentModels.length > 5) {
      _recentModels.removeLast();
    }
    widget.client
        .request('config/write', {
          'scope': 'global',
          'patch': {
            'recent_models': _recentModels
                .map((e) => {'provider': e[0], 'model': e[1]})
                .toList(),
          },
          'actor_note': 'nekomata-ui recent model',
        })
        .catchError((_) => <String, dynamic>{});
  }

  void _persistThreadModel(String tid, String pid, String mid) {
    if (tid.isEmpty || pid.isEmpty || mid.isEmpty) return;
    widget.client
        .request('config/write', {
          'scope': 'thread',
          'thread_id': tid,
          'patch': {
            'profiles': {
              'default': {'provider': pid, 'model': mid},
            },
          },
          'actor_note': 'nekomata-ui thread model',
        })
        .catchError((_) => <String, dynamic>{});
  }

  String _resolveReasoningEffort(String tid) {
    if (tid.isNotEmpty && _threadReasoning.containsKey(tid)) {
      return _threadReasoning[tid]!;
    }
    return _lastReasoningEffort;
  }

  void _setReasoningEffort(String effort) {
    _lastReasoningEffort = effort;
    if (_threadId.isNotEmpty) {
      _threadReasoning[_threadId] = effort;
    }
    setState(() => _reasoningEffort = effort);
  }

  Future<void> _showModelPicker() async {
    if (_providers.isEmpty) return;
    final picked = await showDialog<List<String?>?>(
      context: context,
      builder: (ctx) => _ModelSelectDialog(
        providers: _providers,
        recent: _recentModels,
        selectedProvider: _selectedProvider,
        selectedModel: _selectedModel,
        providerIdOf: _providerId,
        modelsOf: _providerModels,
      ),
    );
    if (!mounted || picked == null || picked.isEmpty) return;
    final pid = picked[0];
    final mid = picked.length > 1 ? picked[1] : null;
    if (pid != null && mid != null) {
      _recordRecentModel(pid, mid);
      if (_threadId.isNotEmpty) {
        _userPickedThreads.add(_threadId);
        _threadModels[_threadId] = [pid, mid];
        _persistThreadModel(_threadId, pid, mid);
      } else {
        _draftModel = [pid, mid];
      }
    }
    setState(() {
      _selectedProvider = pid;
      _selectedModel = mid;
    });
  }

  Future<void> _openThread() async {
    try {
      await widget.client.request('thread/attach', {
        'thread_id': _threadId,
        'after_seq': 0,
        'limit': 500,
      });
      final res = await widget.client.request('thread/read', {
        'thread_id': _threadId,
        'after_seq': 0,
        'limit': 1000,
      });
      final list = (res['items'] as List? ?? [])
          .map((e) => (e as Map).cast<String, dynamic>())
          .toList();
      setState(() {
        _items
          ..clear()
          ..addAll(list);
        _historicalIds
          ..clear()
          ..addAll(list.map(_itemKey));
        _invalidateEntries();
      });
      _scrollDown();
    } catch (e) {
      setState(() => _error = e.toString());
    }
  }

  void _onEvent(Map<String, dynamic> e) {
    final method = e['__method']?.toString();
    final tid = e['thread_id']?.toString();
    if (tid != null && tid.isNotEmpty && tid != _threadId) return;
    switch (method) {
      case 'item/delta':
        final id = e['item_id']?.toString();
        final delta = e['delta']?.toString();
        final kind = e['kind']?.toString() ?? 'assistant_message';
        if (id != null && delta != null) {
          final isReasoning = kind == 'reasoning';
          final estimator = isReasoning
              ? _reasoningSpeedEstimator
              : _speedEstimator;
          estimator.addDelta(delta);

          // As soon as answer text begins arriving, freeze any live thinking
          // cards in this turn so their timer stops and they smoothly collapse.
          if (!isReasoning) {
            for (final live in _streaming.values) {
              if (live.isReasoning && live.isActive) {
                live.markFinished(
                  _reasoningSpeedEstimator.revealCharsPerSecond,
                  _reasoningSpeedEstimator.tokensPerSecond,
                );
                _reasoningDurations[live.id] = live.elapsedMs;
              }
            }
          }

          final existing = _streaming[id];
          if (existing == null) {
            final live = _LiveStreamItem(
              id: id,
              kind: kind,
              startedAt: DateTime.now(),
              initialCps: estimator.revealCharsPerSecond,
            );
            live.buffer.write(delta);
            live.push(
              estimator.revealCharsPerSecond,
              estimator.tokensPerSecond,
            );
            setState(() {
              _streaming[id] = live;
            });
          } else {
            existing.buffer.write(delta);
            existing.dirty = true;
            _scheduleFrameFlush();
          }
          if (_autoScrollPinned) _startScrollTicker();
          _pokeWatchdog();
          // Recover a missed turn/started (e.g. the turn began while this
          // thread was in the background): any live item means working.
          if (!_busy && mounted) {
            setState(() => _busy = true);
            _armWatchdog();
          }
        }
        break;
      case 'item/completed':
        final item = (e['item'] as Map?)?.cast<String, dynamic>();
        if (item != null) {
          final id = item['id']?.toString() ?? '';
          final kind = chatItemKind(item);
          final finished = _streaming.remove(id);
          if (finished != null) {
            if (kind == 'reasoning') {
              _reasoningDurations[id] = finished.elapsedMs;
            }
            finished.dispose();
          }
          setState(() {
            _items.add(item);
            _invalidateEntries();
            // Same missed-started recovery for tool-only turns without deltas.
            if (!_busy) _busy = true;
          });
          _pokeWatchdog();
          _armWatchdog();
          _scrollGraceUntil = DateTime.now().add(
            const Duration(milliseconds: 700),
          );
          if (_autoScrollPinned) {
            _startScrollTicker();
          }
        }
        break;
      case 'turn/started':
        _speedEstimator.reset();
        _reasoningSpeedEstimator.reset();
        _scrollGraceUntil = null;
        _autoScrollPinned = true;
        setState(() => _busy = true);
        _armWatchdog();
        break;
      case 'turn/completed':
        _cancelStreamFlush();
        _speedEstimator.reset();
        _reasoningSpeedEstimator.reset();
        _clearStreaming();
        _scrollGraceUntil = DateTime.now().add(
          const Duration(milliseconds: 700),
        );
        setState(() {
          _busy = false;
        });
        _cancelWatchdog();
        if (_autoScrollPinned) _startScrollTicker();
        break;
      case 'turn/failed':
        _cancelStreamFlush();
        _speedEstimator.reset();
        _reasoningSpeedEstimator.reset();
        _clearStreaming();
        setState(() {
          _busy = false;
        });
        _cancelWatchdog();
        if (mounted) {
          final reason = e['reason']?.toString() ?? '';
          if (reason.isNotEmpty) {
            ScaffoldMessenger.of(context).showSnackBar(
              SnackBar(content: Text('生成失败：$reason')),
            );
          }
        }
        break;
      case 'approval/request':
        if (tid == null || tid.isEmpty || tid == _threadId) {
          final id = e['approval_id']?.toString();
          if (id != null) {
            setState(() => _approvals[id] = Map<String, dynamic>.from(e));
            _scrollDown();
          }
        }
        break;
      case 'approval/resolved':
        final id = e['approval_id']?.toString();
        if (id != null && _approvals.containsKey(id)) {
          setState(() => _approvals.remove(id));
        }
        break;
      case 'notification/message':
        if (mounted) {
          ScaffoldMessenger.of(
            context,
          ).showSnackBar(SnackBar(content: Text(e['text']?.toString() ?? '')));
        }
        break;
      case 'elicit/request':
        final elicitId = e['elicit_id']?.toString();
        if (elicitId != null) {
          setState(() => _elicits[elicitId] = Map<String, dynamic>.from(e));
          _scrollDown();
        }
        break;
      case 'mcp/oauth':
        final server = e['server']?.toString();
        final authUrl = e['auth_url']?.toString();
        if (server != null && authUrl != null && _openOAuth.add(server)) {
          _showOAuth(server, authUrl, e['fallback_code']?.toString() ?? '');
        }
        break;
      case 'mcp/app':
        final item = appChatItem(e);
        setState(() {
          _items.add(item);
          _invalidateEntries();
        });
        _scrollDown();
        break;
    }
  }

  /// Schedules a VSync-aligned frame callback to push dirty streaming buffers
  /// directly into each active item's isolated [ValueNotifier] — zero rebuilds
  /// of [ChatPage], [AppBar], historical items, or the composer.
  void _scheduleFrameFlush() {
    if (_frameFlushScheduled) return;
    _frameFlushScheduled = true;
    SchedulerBinding.instance.scheduleFrameCallback((_) {
      _frameFlushScheduled = false;
      if (!mounted) return;
      for (final live in _streaming.values) {
        if (!live.dirty) continue;
        final est = live.isReasoning
            ? _reasoningSpeedEstimator
            : _speedEstimator;
        live.push(est.revealCharsPerSecond, est.tokensPerSecond);
      }
      if (_autoScrollPinned) _startScrollTicker();
    });
  }

  void _cancelStreamFlush() {
    _frameFlushScheduled = false;
  }

  void _clearStreaming() {
    for (final live in _streaming.values) {
      live.dispose();
    }
    _streaming.clear();
  }

  void _invalidateEntries() {
    _entriesCache = null;
    _entriesCacheLen = -1;
  }

  List<ChatEntry> _chatEntries() {
    final cached = _entriesCache;
    if (cached != null && _entriesCacheLen == _items.length) return cached;
    final entries = buildChatEntries(_items);
    _entriesCache = entries;
    _entriesCacheLen = _items.length;
    return entries;
  }

  Future<void> _respondApproval(String id, bool allow) async {
    setState(() => _approvals.remove(id));
    try {
      await widget.client.request('approval/respond', {
        'approval_id': id,
        'decision': allow ? 'allow' : 'deny',
      });
    } catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('Approval failed: $e')));
      await _openThread();
    }
  }

  Future<void> _send() async {
    if (_sending) return;
    final text = _input.text.trim();
    if (text.isEmpty) return;
    if (_busy) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          const SnackBar(content: Text('Agent 正在工作中，点击停止按钮可中断后再发送')),
        );
      }
      return;
    }
    _input.clear();
    await _sendText(text, restoreInput: true);
  }

  /// Sends one chat message (slash commands, @-mentions and the selected
  /// model all apply here), shared by the composer and the empty-state entry.
  /// Every early return surfaces a SnackBar instead of silently swallowing
  /// the tap; turn/start failures restore the cleared composer text.
  Future<void> _sendText(String text, {bool restoreInput = false}) async {
    if (text.isEmpty) return;
    if (_sending) return;
    if (_busy) {
      if (mounted) {
        ScaffoldMessenger.of(context).showSnackBar(
          const SnackBar(content: Text('Agent 正在工作中，点击停止按钮可中断后再发送')),
        );
      }
      return;
    }
    final cmd = parseSlash(text);
    switch (cmd.kind) {
      case SlashKind.none:
        break;
      case SlashKind.help:
        _showHelp();
        return;
      case SlashKind.interrupt:
        await _interrupt();
        return;
      case SlashKind.doctor:
        await _showDoctor();
        return;
      case SlashKind.compact:
        await _runCompact(cmd.arg);
        return;
      case SlashKind.unknown:
        if (mounted) {
          ScaffoldMessenger.of(context).showSnackBar(
            SnackBar(content: Text('Unknown command /${cmd.arg} — try /help')),
          );
        }
        return;
    }
    setState(() => _sending = true);
    try {
      if (_threadId.isEmpty && widget.onCreateThread != null) {
        final created = await widget.onCreateThread!();
        final newId = created?['id']?.toString() ?? '';
        if (newId.isEmpty) {
          throw StateError('创建对话失败');
        }
        _activeThreadId = newId;
        if (_selectedProvider != null && _selectedModel != null) {
          _threadModels[newId] = [_selectedProvider!, _selectedModel!];
        }
        if (_reasoningEffort.isNotEmpty) {
          _threadReasoning[newId] = _reasoningEffort;
        }
        await _openThread();
      }
      var message = text;
      if (text.contains('@')) {
        final expanded = await expandMentions(text, _resolveMention);
        message = expanded.text;
        if (expanded.missing.isNotEmpty && mounted) {
          ScaffoldMessenger.of(context).showSnackBar(
            SnackBar(
              content: Text(
                'Could not resolve: ${expanded.missing.map((u) => '@$u').join(', ')} (sent without them)',
              ),
            ),
          );
        }
      }
      final params = <String, dynamic>{
        'thread_id': _threadId,
        'message': message,
      };
      if (_selectedProvider != null && _selectedProvider!.isNotEmpty) {
        params['provider_id'] = _selectedProvider!;
      }
      if (_selectedModel != null && _selectedModel!.isNotEmpty) {
        params['model'] = _selectedModel!;
      }
      if (_selectedProvider != null &&
          _selectedProvider!.isNotEmpty &&
          _selectedModel != null &&
          _selectedModel!.isNotEmpty) {
        _recordRecentModel(_selectedProvider!, _selectedModel!);
        _persistThreadModel(_threadId, _selectedProvider!, _selectedModel!);
      }
      if (_reasoningEffort.isNotEmpty) {
        params['reasoning_effort'] = _reasoningEffort;
      }
      await widget.client.request('turn/start', params);
      if (!mounted) return;
      setState(() => _busy = true);
      // Arm immediately: if turn/started is lost (reconnect race) the
      // watchdog still frees the composer instead of wedging it on Working.
      _armWatchdog();
    } catch (e) {
      if (mounted) {
        if (restoreInput && _input.text.trim().isEmpty) {
          _input.text = text;
          _input.selection = TextSelection.collapsed(
            offset: _input.text.length,
          );
        }
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text('发送失败：$e')));
      }
    } finally {
      if (mounted) {
        setState(() => _sending = false);
      } else {
        _sending = false;
      }
    }
    _scrollDown();
  }

  /// Resolves one @-mention (delegates to the shared, tested resolver).
  Future<String?> _resolveMention(String token) =>
      resolveMention(widget.client, token);

  void _showHelp() {
    if (!mounted) return;
    showDialog(
      context: context,
      builder: (_) => const AlertDialog(
        title: Text('Commands'),
        content: SelectableText(
          '/help — this list\n/interrupt — stop the current turn\n/doctor — Core self-check report\n/compact [focus] — compress history now',
        ),
      ),
    );
  }

  Future<void> _runCompact(String focus) async {
    try {
      final res = await widget.client.request('turn/compact', {
        'thread_id': _threadId,
        'focus': focus,
      });
      final item = (res['item'] as Map?)?.cast<String, dynamic>();
      final payload =
          (item?['payload'] as Map?)?.cast<String, dynamic>() ??
          <String, dynamic>{};
      final covers = payload['covers']?.toString() ?? '';
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
          content: Text(
            'Compacted $covers (${payload['variant'] ?? 'summary'})',
          ),
        ),
      );
      await _openThread();
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text(e.toString())));
      }
    }
  }

  Future<void> _showDoctor() async {
    Map<String, dynamic> res;
    try {
      res = await widget.client.request('system/doctor', {});
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text(e.toString())));
      }
      return;
    }
    if (!mounted) return;
    final checks = (res['checks'] as List? ?? [])
        .map((e) => (e as Map).cast<String, dynamic>())
        .toList();
    showDialog(
      context: context,
      builder: (_) => AlertDialog(
        title: const Text('Core self-check'),
        content: SizedBox(
          width: 320,
          child: checks.isEmpty
              ? const Text('No checks reported.')
              : Column(
                  mainAxisSize: MainAxisSize.min,
                  children: [
                    for (final c in checks)
                      ListTile(
                        dense: true,
                        contentPadding: EdgeInsets.zero,
                        leading: Icon(
                          c['status'] == 'ok'
                              ? Icons.check_circle
                              : Icons.warning,
                          size: 20,
                        ),
                        title: Text(c['name']?.toString() ?? '?'),
                        subtitle: Text(c['detail']?.toString() ?? ''),
                      ),
                  ],
                ),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(context),
            child: const Text('Close'),
          ),
        ],
      ),
    );
  }

  Future<void> _interrupt() async {
    try {
      await widget.client.request('turn/interrupt', {'thread_id': _threadId});
    } catch (_) {
      // The interrupt never reached the Core (e.g. the connection died with
      // a turn marked running). Reset locally so the composer works again;
      // a late server event will simply re-apply state if a turn is alive.
      if (mounted) {
        setState(() => _busy = false);
        _cancelWatchdog();
        ScaffoldMessenger.of(context).showSnackBar(
          const SnackBar(content: Text('中断请求失败，连接可能已断开：已重置发送状态，请返回重连后重试')),
        );
      }
    }
  }

  /// Restarts the no-progress watchdog (call on every turn event).
  void _pokeWatchdog() {
    if (!_busy) {
      _cancelWatchdog();
      return;
    }
    _armWatchdog();
  }

  void _armWatchdog() {
    _cancelWatchdog();
    _watchdog = Timer(_watchdogTimeout, () {
      if (!mounted || !_busy) return;
      setState(() => _busy = false);
      ScaffoldMessenger.of(context).showSnackBar(
        const SnackBar(content: Text('长时间没有收到 Core 进展，已重置发送状态；如仍无响应请返回重连')),
      );
    });
  }

  void _cancelWatchdog() {
    _watchdog?.cancel();
    _watchdog = null;
  }

  Future<void> _respondElicit(String elicitId, String answer) async {
    setState(() => _elicits.remove(elicitId));
    try {
      await widget.client.request('elicit/respond', {
        'elicit_id': elicitId,
        'result': {'answer': answer},
      });
    } catch (e) {
      if (mounted) {
        ScaffoldMessenger.of(context)
            .showSnackBar(SnackBar(content: Text('提交回答失败：$e')));
      }
    }
  }

  Future<void> _showOAuth(String server, String authUrl, String code) async {
    final open =
        widget.openUrl ??
        (Uri url) => launchUrl(url, mode: LaunchMode.externalApplication);
    try {
      await showDialog<void>(
        context: context,
        barrierDismissible: false,
        builder: (_) => OAuthDialog(
          server: server,
          authUrl: authUrl,
          code: code,
          onCheck: () async {
            try {
              final res = await widget.client.request('mcp/oauthCallback', {
                'server': server,
              });
              return res['status']?.toString() == 'complete';
            } catch (_) {
              return false;
            }
          },
          onOpen: () async {
            final uri = Uri.tryParse(authUrl);
            if (uri == null || !uri.hasScheme) return false;
            try {
              return await open(uri);
            } catch (_) {
              return false;
            }
          },
        ),
      );
    } finally {
      _openOAuth.remove(server);
    }
  }

  /// Opens a Markdown link from a rendered assistant message (same
  /// system-browser path as OAuth: injectable opener, copy fallback text).
  Future<void> _openMdLink(String url) async {
    final uri = Uri.tryParse(url);
    if (uri == null || !uri.hasScheme) {
      if (!mounted) return;
      ScaffoldMessenger.of(context)
          .showSnackBar(const SnackBar(content: Text('链接不可用，长按复制后在浏览器打开')));
      return;
    }
    final open =
        widget.openUrl ??
        (u) => launchUrl(u, mode: LaunchMode.externalApplication);
    bool ok = false;
    try {
      ok = await open(uri);
    } catch (_) {
      ok = false;
    }
    if (!mounted || ok) return;
    ScaffoldMessenger.of(context)
        .showSnackBar(const SnackBar(content: Text('无法打开浏览器，长按复制链接后手动打开')));
  }

  void _scrollDown({bool jump = false, bool onlyIfNearBottom = false}) {
    // Coalesce multiple calls in the same frame (several events can arrive
    // between paints) into one post-frame scroll.
    if (_scrollScheduled) return;
    _scrollScheduled = true;
    WidgetsBinding.instance.addPostFrameCallback((_) {
      _scrollScheduled = false;
      if (!mounted || !_scroll.hasClients) return;
      final pos = _scroll.position;
      if (onlyIfNearBottom && (pos.maxScrollExtent - pos.pixels) > 120) {
        return;
      }
      final target = pos.maxScrollExtent;
      if (jump) {
        _scroll.jumpTo(target);
      } else {
        _scroll.animateTo(
          target,
          duration: const Duration(milliseconds: 180),
          curve: Curves.easeOut,
        );
      }
    });
  }

  bool get _shouldAutoFollowMetrics =>
      _busy ||
      _streaming.isNotEmpty ||
      (_scrollGraceUntil != null &&
          DateTime.now().isBefore(_scrollGraceUntil!));

  void _startScrollTicker() {
    if (!mounted || !_autoScrollPinned) return;
    _scroll.startSpringFollow(
      vsync: this,
      spring: _springScroll,
      keepAlive: () => mounted && _autoScrollPinned && _streaming.isNotEmpty,
      onUserInterrupt: () {
        if (mounted && _autoScrollPinned) {
          setState(() => _autoScrollPinned = false);
        }
      },
      idleFramesBeforeStop: 8,
    );
  }

  void _stopScrollTicker() {
    _scroll.stopSpringFollow();
    _springScroll.reset();
  }

  @override
  void dispose() {
    _cancelWatchdog();
    _cancelStreamFlush();
    _clearStreaming();
    _scroll.stopSpringFollow();
    _sub?.cancel();
    _input.dispose();
    _scroll.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final waiting = _approvals.isNotEmpty;
    final entries = _chatEntries();
    return Scaffold(
      appBar: AppBar(
        toolbarHeight: 50,
        bottom: const PreferredSize(
          preferredSize: Size.fromHeight(1),
          child: Divider(height: 1),
        ),
        title: Row(
          children: [
            const Icon(
              Icons.chat_bubble_outline,
              size: 16,
              color: NekomataColors.textMuted,
            ),
            const SizedBox(width: 8),
            Expanded(
              child: Text(
                widget.thread['title']?.toString() ?? 'Thread',
                maxLines: 1,
                overflow: TextOverflow.ellipsis,
                style: const TextStyle(
                  fontSize: 14,
                  fontWeight: FontWeight.w600,
                  color: NekomataColors.textPrimary,
                ),
              ),
            ),
          ],
        ),
        actions: [
          Padding(
            padding: const EdgeInsets.only(right: 2),
            child: Center(
              child: CodexStatusPill(busy: _busy, waitingApproval: waiting),
            ),
          ),
          if (ReviewPanelScope.maybeOf(context) case final reviewScope?)
            _ReviewToggleButton(scope: reviewScope),
          IconButton(
            key: const ValueKey('toggle-tool-details'),
            tooltip: _showDetails ? '收起工具详情 (Ctrl+O)' : '展开工具详情 (Ctrl+O)',
            onPressed: () => setState(() => _showDetails = !_showDetails),
            icon: Icon(
              _showDetails ? Icons.unfold_less : Icons.unfold_more,
              size: 20,
            ),
          ),
          if (_busy)
            IconButton(
              onPressed: _interrupt,
              icon: const Icon(Icons.stop_circle_outlined),
              tooltip: 'Interrupt',
            ),
          PopupMenuButton<String>(
            key: const ValueKey('chat-view-menu'),
            tooltip: '显示选项',
            icon: const Icon(Icons.more_horiz, size: 20),
            onSelected: (value) => setState(() {
              if (value == 'tools') _showDetails = !_showDetails;
              if (value == 'internal') _showInternal = !_showInternal;
            }),
            itemBuilder: (_) => [
              CheckedPopupMenuItem(
                key: const ValueKey('menu-tool-details'),
                value: 'tools',
                checked: _showDetails,
                child: const Text('展开工具详情'),
              ),
              CheckedPopupMenuItem(
                key: const ValueKey('menu-internal-events'),
                value: 'internal',
                checked: _showInternal,
                child: const Text('显示 Hook / 内部事件'),
              ),
            ],
          ),
          const SizedBox(width: 6),
        ],
      ),
      body: CallbackShortcuts(
        bindings: {
          const SingleActivator(LogicalKeyboardKey.keyO, control: true): () =>
              setState(() => _showDetails = !_showDetails),
        },
        child: Column(
          children: [
            if (_error != null)
              MaterialBanner(
                content: Text(_error!),
                actions: [
                  TextButton(
                    onPressed: () => setState(() => _error = null),
                    child: const Text('Dismiss'),
                  ),
                ],
              ),
            Expanded(
              child: AnimatedSwitcher(
                duration: const Duration(milliseconds: 280),
                switchInCurve: Curves.easeOutCubic,
                switchOutCurve: Curves.easeInCubic,
                transitionBuilder: (child, anim) => FadeTransition(
                  opacity: anim,
                  child: SlideTransition(
                    position: Tween<Offset>(
                      begin: const Offset(0, 0.03),
                      end: Offset.zero,
                    ).animate(anim),
                    child: child,
                  ),
                ),
                child: (_threadId.isEmpty &&
                        entries.isEmpty &&
                        _streaming.isEmpty)
                    ? Center(
                        key: const ValueKey('chat-empty-hero'),
                        child: Padding(
                          padding: const EdgeInsets.symmetric(horizontal: 24),
                          child: Column(
                            mainAxisSize: MainAxisSize.min,
                            children: [
                              Container(
                                width: 46,
                                height: 46,
                                decoration: BoxDecoration(
                                  color: NekomataColors.canvas,
                                  borderRadius: BorderRadius.circular(14),
                                  border: Border.all(
                                    color: NekomataColors.border,
                                  ),
                                ),
                                child: const Icon(
                                  Icons.auto_awesome_outlined,
                                  size: 22,
                                  color: NekomataColors.textPrimary,
                                ),
                              ),
                              const SizedBox(height: 16),
                              const Text(
                                '我们要做什么？',
                                style: TextStyle(
                                  fontSize: 28,
                                  fontWeight: FontWeight.w700,
                                  letterSpacing: -0.6,
                                  color: NekomataColors.textPrimary,
                                ),
                              ),
                              if (widget.emptyHeader != null) ...[
                                const SizedBox(height: 10),
                                widget.emptyHeader!,
                              ],
                            ],
                          ),
                        ),
                      )
                    : Center(
                        key: const ValueKey('chat-transcript'),
                        child: ConstrainedBox(
                          constraints: const BoxConstraints(maxWidth: 860),
                          child: Stack(
                            children: [
                              NotificationListener<ScrollMetricsNotification>(
                                onNotification: (n) {
                                  if (_autoScrollPinned &&
                                      _shouldAutoFollowMetrics &&
                                      (n.metrics.maxScrollExtent -
                                              n.metrics.pixels) >
                                          0.5) {
                                    _startScrollTicker();
                                  }
                                  return false;
                                },
                                child: NotificationListener<ScrollNotification>(
                                  onNotification: (n) {
                                    if (n is ScrollUpdateNotification &&
                                        n.dragDetails != null) {
                                      final dist =
                                          n.metrics.maxScrollExtent -
                                          n.metrics.pixels;
                                      if (((n.scrollDelta ?? 0) < 0 ||
                                              dist > 60) &&
                                          _autoScrollPinned) {
                                        setState(
                                          () => _autoScrollPinned = false,
                                        );
                                        _stopScrollTicker();
                                      } else if ((n.scrollDelta ?? 0) > 0 &&
                                          dist <= 16 &&
                                          !_autoScrollPinned) {
                                        setState(
                                          () => _autoScrollPinned = true,
                                        );
                                        if (_shouldAutoFollowMetrics) {
                                          _startScrollTicker();
                                        }
                                      }
                                    } else if (n is ScrollUpdateNotification &&
                                        (n.scrollDelta ?? 0) > 0 &&
                                        (n.metrics.maxScrollExtent -
                                                n.metrics.pixels) <=
                                            16 &&
                                        !_autoScrollPinned &&
                                        !_scroll.isSpringFollowing) {
                                      setState(() => _autoScrollPinned = true);
                                      if (_shouldAutoFollowMetrics) {
                                        _startScrollTicker();
                                      }
                                    }
                                    return false;
                                  },
                                  child: ListView.builder(
                                    controller: _scroll,
                                    scrollCacheExtent:
                                        const ScrollCacheExtent.pixels(1000),
                                    padding: const EdgeInsets.fromLTRB(
                                      20,
                                      12,
                                      20,
                                      28,
                                    ),
                                    itemCount:
                                        entries.length +
                                        _streaming.length +
                                        (_showWaitingIndicator ? 1 : 0),
                                    itemBuilder: (context, i) {
                                      if (i < entries.length) {
                                        return _buildEntry(entries[i]);
                                      }
                                      final streamIdx = i - entries.length;
                                      if (streamIdx < _streaming.length) {
                                        final stream = _streaming.values
                                            .elementAt(streamIdx);
                                        if (stream.isReasoning) {
                                          return _ThinkingEntry(
                                            key: ValueKey(
                                              'thinking-${stream.id}',
                                            ),
                                            streamNotifier: stream.notifier,
                                            startedAt: stream.startedAt,
                                            manualExpanded:
                                                _reasoningOverrides[stream.id],
                                            forceExpandAll: _showDetails,
                                            onToggle: (currentlyExpanded) {
                                              setState(() {
                                                _reasoningOverrides[stream.id] =
                                                    !currentlyExpanded;
                                              });
                                            },
                                            onLinkTap: _openMdLink,
                                          );
                                        }
                                        return _Bubble(
                                          key: ValueKey('msg-${stream.id}'),
                                          kind: 'assistant_message',
                                          text: stream.notifier.value.text,
                                          pending: true,
                                          streamNotifier: stream.notifier,
                                          onLinkTap: _openMdLink,
                                        );
                                      }
                                      return WaitingResponseRow(
                                        thinkingMode:
                                            _reasoningEffort.isNotEmpty &&
                                            _reasoningEffort != 'off',
                                      );
                                    },
                                  ),
                                ),
                              ),
                              Positioned(
                                bottom: 0,
                                left: 0,
                                right: 0,
                                height: 16,
                                child: IgnorePointer(
                                  child: DecoratedBox(
                                    decoration: BoxDecoration(
                                      gradient: LinearGradient(
                                        begin: Alignment.topCenter,
                                        end: Alignment.bottomCenter,
                                        colors: [
                                          NekomataColors.canvas.withValues(
                                            alpha: 0.0,
                                          ),
                                          NekomataColors.canvas,
                                        ],
                                      ),
                                    ),
                                  ),
                                ),
                              ),
                              Positioned(
                                bottom: 10,
                                left: 0,
                                right: 0,
                                child: Center(
                                  child: IgnorePointer(
                                    ignoring:
                                        _autoScrollPinned ||
                                        (!_busy && _streaming.isEmpty),
                                    child: AnimatedOpacity(
                                      opacity:
                                          !_autoScrollPinned &&
                                              (_busy || _streaming.isNotEmpty)
                                          ? 1.0
                                          : 0.0,
                                      duration: const Duration(
                                        milliseconds: 180,
                                      ),
                                      curve: Curves.easeOutCubic,
                                      child: Material(
                                        elevation: 2,
                                        shadowColor: Colors.black.withValues(
                                          alpha: 0.12,
                                        ),
                                        color: NekomataColors.canvas,
                                        shape: StadiumBorder(
                                          side: const BorderSide(
                                            color: NekomataColors.border,
                                          ),
                                        ),
                                        child: InkWell(
                                          onTap: () {
                                            setState(
                                              () => _autoScrollPinned = true,
                                            );
                                            _startScrollTicker();
                                          },
                                          customBorder: const StadiumBorder(),
                                          child: const Padding(
                                            padding: EdgeInsets.symmetric(
                                              horizontal: 12,
                                              vertical: 6,
                                            ),
                                            child: Row(
                                              mainAxisSize: MainAxisSize.min,
                                              children: [
                                                Icon(
                                                  Icons.arrow_downward,
                                                  size: 14,
                                                  color: NekomataColors
                                                      .textSecondary,
                                                ),
                                                SizedBox(width: 4),
                                                Text(
                                                  '回到底部',
                                                  style: TextStyle(
                                                    fontSize: 12,
                                                    fontWeight: FontWeight.w500,
                                                    color: NekomataColors
                                                        .textSecondary,
                                                  ),
                                                ),
                                              ],
                                            ),
                                          ),
                                        ),
                                      ),
                                    ),
                                  ),
                                ),
                              ),
                            ],
                          ),
                        ),
                      ),
              ),
            ),
            SafeArea(
              top: false,
              child: Center(
                child: ConstrainedBox(
                  constraints: const BoxConstraints(maxWidth: 860),
                  child: Padding(
                    padding: const EdgeInsets.fromLTRB(16, 0, 16, 14),
                    child: Column(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        if (_approvals.isNotEmpty)
                          ..._approvals.values.map((a) {
                            final id = a['approval_id']?.toString() ?? '';
                            final tool = a['tool']?.toString() ?? '';
                            final kind = a['kind']?.toString() ?? '';
                            final summary = a['summary']?.toString() ?? '';
                            final req = a['request'];
                            final detail = summary.isNotEmpty
                                ? summary
                                : (req is Map
                                      ? req.toString()
                                      : req?.toString() ?? '');
                            return CodexApprovalCard(
                              approvalId: id,
                              title: kind == 'trust'
                                  ? '信任此工作区'
                                  : (tool.isNotEmpty
                                        ? tool
                                        : (kind.isNotEmpty
                                              ? kind
                                              : 'Approve action?')),
                              summary: detail,
                              onDecide: _respondApproval,
                            );
                          }),
                        if (_elicits.isNotEmpty)
                          ..._elicits.entries.map((entry) {
                            final id = entry.key;
                            final e = entry.value;
                            final schema =
                                (e['schema'] as Map?)
                                    ?.cast<String, dynamic>() ??
                                <String, dynamic>{};
                            final options = ((schema['options'] as List?) ?? [])
                                .map((x) => x.toString())
                                .toList();
                            return _QuestionDock(
                              key: ValueKey('question-dock-$id'),
                              prompt: e['prompt']?.toString() ?? '需要你的确认',
                              options: options,
                              onSubmit: (ans) => _respondElicit(id, ans),
                            );
                          }),
                        _Composer(
                          client: widget.client,
                          input: _input,
                          busy: _busy,
                          sending: _sending,
                          providersReady: _providers.isNotEmpty,
                          modelLabel: _modelLabel(),
                          reasoningEffort: _reasoningEffort,
                          onPickReasoning: _setReasoningEffort,
                          onPickModel: _showModelPicker,
                          onSend: _send,
                          onStop: _interrupt,
                        ),
                      ],
                    ),
                  ),
                ),
              ),
            ),
          ],
        ),
      ),
    );
  }

  bool get _showWaitingIndicator =>
      _busy &&
      _streaming.isEmpty &&
      _approvals.isEmpty &&
      _elicits.isEmpty;

  String _itemKey(Map<String, dynamic> item) {
    final payload = chatItemPayload(item);
    final raw = payload['call_id'] ?? item['id'] ?? item['seq'];
    return raw?.toString() ?? '${item.hashCode}';
  }

  void _toggleItem(String id) {
    setState(() {
      if (!_expandedItems.remove(id)) _expandedItems.add(id);
    });
  }

  bool _isExpanded(String id) => _showDetails || _expandedItems.contains(id);

  Widget _toolRow(
    String id,
    String tool,
    String argsJson,
    Map<String, dynamic>? result,
  ) {
    return ToolActivityRow(
      key: ValueKey('tool-activity-$id'),
      activityId: id,
      tool: tool,
      argsJson: argsJson,
      result: result,
      expanded: _isExpanded(id),
      onToggle: () => _toggleItem(id),
    );
  }

  Widget _infoRow(
    String id,
    String title,
    IconData icon,
    String summary,
    Widget child, {
    Color? tone,
  }) {
    return CollapsibleInfoRow(
      key: ValueKey('info-$id'),
      title: title,
      icon: icon,
      summary: summary,
      tone: tone,
      expanded: _isExpanded(id),
      onToggle: () => _toggleItem(id),
      child: child,
    );
  }

  Widget _buildEntry(ChatEntry entry) {
    final item = entry.item;
    final kind = chatItemKind(item);
    final payload = chatItemPayload(item);
    final id = _itemKey(item);
    final animate = !_historicalIds.contains(id);
    switch (kind) {
      case 'user_message':
        return _Bubble(
          kind: kind,
          text: payload['text']?.toString() ?? '',
          mine: true,
          animateEntrance: animate,
        );
      case 'assistant_message':
        return _Bubble(
          key: ValueKey('msg-$id'),
          kind: kind,
          text: payload['text']?.toString() ?? '',
          animateEntrance: animate,
          onLinkTap: _openMdLink,
        );
      case 'steering':
        return _Bubble(
          kind: kind,
          text: '↪ ${payload['text']}',
          mine: true,
          animateEntrance: animate,
        );
      case 'reasoning':
        final rawDur = payload['duration_ms'];
        final durMs = rawDur is num
            ? rawDur.toInt()
            : (int.tryParse('$rawDur') ?? _reasoningDurations[id]);
        return _ThinkingEntry(
          key: ValueKey('thinking-$id'),
          text: payload['text']?.toString() ?? '',
          durationMs: durMs,
          manualExpanded: _reasoningOverrides[id],
          forceExpandAll: _showDetails,
          animateEntrance: animate,
          onToggle: (currentlyExpanded) {
            setState(() {
              _reasoningOverrides[id] = !currentlyExpanded;
            });
          },
          onLinkTap: _openMdLink,
        );
      case 'tool_call':
        return _toolRow(
          id,
          payload['name']?.toString() ?? 'tool',
          payload['args_json']?.toString() ?? '',
          entry.result == null ? null : chatItemPayload(entry.result!),
        );
      case 'tool_result':
        return _toolRow(id, payload['name']?.toString() ?? 'tool', '', payload);
      case 'notice':
        return Padding(
          padding: const EdgeInsets.symmetric(vertical: 4),
          child: Text(
            payload['text']?.toString() ?? '',
            textAlign: TextAlign.center,
            style: TextStyle(
              color: Theme.of(context).colorScheme.outline,
              fontSize: 11.5,
            ),
          ),
        );
      case 'compaction':
        return _infoRow(
          id,
          'History compacted',
          Icons.compress_outlined,
          payload['variant']?.toString() ?? 'summary',
          SelectableText(payload['summary']?.toString() ?? ''),
        );
      case 'skill_used':
        return _infoRow(
          id,
          'Skill · ${payload['skill'] ?? 'skill'}',
          Icons.auto_awesome_outlined,
          payload['path']?.toString() ?? '',
          SelectableText(payload['path']?.toString() ?? ''),
        );
      case 'turn_stats':
        final tokens = payload['tokens'] as Map? ?? const {};
        final reasoningTok = tokens['reasoning'];
        final hasReasoningTok =
            reasoningTok is num && reasoningTok.toInt() > 0;
        return Padding(
          padding: const EdgeInsets.symmetric(vertical: 5),
          child: Text(
            '${formatTokenCount(tokens['in'])} in · '
            '${formatTokenCount(tokens['out'])} out · '
            '${hasReasoningTok ? '${formatTokenCount(reasoningTok)} 思考 · ' : ''}'
            '${payload['steps'] ?? 0} steps',
            textAlign: TextAlign.center,
            style: TextStyle(
              color: Theme.of(context).colorScheme.outline,
              fontSize: 10.5,
            ),
          ),
        );
      case 'mcp_app_valid':
        final advert = AppAdvert(
          server: payload['server']?.toString() ?? '',
          uri: payload['uri']?.toString() ?? '',
          mime: payload['mime']?.toString() ?? '',
          sha256: payload['sha256']?.toString() ?? '',
          size: (payload['size'] as num? ?? 0).toInt(),
          csp: payload['csp']?.toString() ?? '',
        );
        return McpAppCard(
          app: advert,
          onOpen: () => Navigator.of(context).push(
            MaterialPageRoute(
              builder: (_) => McpAppScreen(client: widget.client, app: advert),
            ),
          ),
        );
      case 'mcp_app_blocked':
        return AppWarningCard(
          reasons: ((payload['reasons'] as List?) ?? [])
              .map((x) => x.toString())
              .toList(),
          rawUri: payload['uri']?.toString() ?? '',
        );
      case 'hook_injection':
        if (!_showInternal) return const SizedBox.shrink();
        return _infoRow(
          id,
          'Hook · ${payload['hook'] ?? 'hook'}',
          Icons.bolt_outlined,
          payload['event']?.toString() ?? 'injection',
          SelectableText(payload['text']?.toString() ?? ''),
          tone: Theme.of(context).colorScheme.tertiary,
        );
      case 'hook_run':
        if (!_showInternal) return const SizedBox.shrink();
        return _infoRow(
          id,
          'Hook · ${payload['hook'] ?? 'hook'}',
          Icons.bolt_outlined,
          [
            payload['event']?.toString() ?? '',
            payload['decision']?.toString() ?? '',
          ].where((e) => e.isNotEmpty).join(' · '),
          SelectableText(
            payload['error']?.toString() ??
                payload['stderr']?.toString() ??
                payload.toString(),
          ),
          tone: Theme.of(context).colorScheme.tertiary,
        );
      case 'approval_record':
        if (!_showInternal) return const SizedBox.shrink();
        return _infoRow(
          id,
          'Approval · ${payload['tool'] ?? 'action'}',
          Icons.verified_user_outlined,
          payload['decision']?.toString() ?? '',
          SelectableText(payload.toString()),
        );
      case 'checkpoint':
      case 'branch_marker':
        if (!_showInternal) return const SizedBox.shrink();
        return _infoRow(
          id,
          kind,
          Icons.bookmark_border,
          '',
          SelectableText(payload.toString()),
        );
      case 'environment_context':
      case 'memory_injection':
      case 'system_reminder':
        return const SizedBox.shrink();
      default:
        return _infoRow(
          id,
          kind,
          Icons.notes_outlined,
          '',
          SelectableText(payload.toString()),
        );
    }
  }
}

/// Quiet composer: focus-animated card, one text field, a short toolbar,
/// and an animated send/stop button.
class _Composer extends StatefulWidget {
  const _Composer({
    required this.client,
    required this.input,
    required this.busy,
    required this.sending,
    required this.providersReady,
    required this.modelLabel,
    required this.reasoningEffort,
    required this.onPickReasoning,
    required this.onPickModel,
    required this.onSend,
    required this.onStop,
  });

  final NmpClientBase client;
  final TextEditingController input;
  final bool busy;
  final bool sending;
  final bool providersReady;
  final String modelLabel;
  final String reasoningEffort;
  final ValueChanged<String> onPickReasoning;
  final VoidCallback onPickModel;
  final VoidCallback onSend;
  final VoidCallback onStop;

  @override
  State<_Composer> createState() => _ComposerState();
}

class _ComposerState extends State<_Composer> {
  final _focus = FocusNode();
  bool _focused = false;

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
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return ComposerAutocomplete(
      controller: widget.input,
      focusNode: _focus,
      client: widget.client,
      onSubmit: widget.onSend,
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
            color: Colors.black.withValues(alpha: _focused ? 0.06 : 0.03),
            blurRadius: _focused ? 16 : 10,
            offset: const Offset(0, 3),
          ),
        ],
      ),
      padding: const EdgeInsets.fromLTRB(14, 6, 10, 8),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          TextField(
            controller: widget.input,
            focusNode: _focus,
            minLines: 1,
            maxLines: 5,
            style: const TextStyle(
              fontSize: 13.5,
              height: 1.45,
              color: NekomataColors.textPrimary,
            ),
            decoration: InputDecoration(
              hintText: widget.busy
                  ? 'Agent is working…'
                  : 'Message Nekomata · @ resources · / commands',
              hintStyle: const TextStyle(
                color: NekomataColors.textHint,
                fontSize: 13.5,
              ),
              border: InputBorder.none,
              enabledBorder: InputBorder.none,
              focusedBorder: InputBorder.none,
              filled: false,
              isDense: true,
              contentPadding: const EdgeInsets.symmetric(vertical: 8),
            ),
            onSubmitted: (_) => widget.onSend(),
          ),
          Row(
            children: [
              IconButton(
                onPressed: () => insertMentionTrigger(widget.input, _focus),
                visualDensity: VisualDensity.compact,
                icon: const Icon(Icons.alternate_email, size: 18),
                tooltip: '提及资源 (@)',
              ),
              TextButton.icon(
                onPressed: widget.providersReady ? widget.onPickModel : null,
                icon: const Icon(Icons.smart_toy_outlined, size: 15),
                label: Text(
                  widget.modelLabel,
                  maxLines: 1,
                  overflow: TextOverflow.ellipsis,
                  style: const TextStyle(fontSize: 12),
                ),
              ),
              const SizedBox(width: 4),
              _ThinkingEffortButton(
                effort: widget.reasoningEffort,
                onChanged: widget.onPickReasoning,
              ),
              const Spacer(),
              const SizedBox(width: 4),
              Tooltip(
                message: widget.sending
                    ? 'Sending…'
                    : (widget.busy ? 'Stop' : 'Send'),
                child: FilledButton(
                  onPressed: widget.sending
                      ? null
                      : (widget.busy ? widget.onStop : widget.onSend),
                  style: FilledButton.styleFrom(
                    shape: const CircleBorder(),
                    padding: const EdgeInsets.all(10),
                    minimumSize: const Size(36, 36),
                    backgroundColor: widget.busy
                        ? NekomataColors.textPrimary
                        : NekomataColors.primary,
                  ),
                  child: AnimatedSwitcher(
                    duration: const Duration(milliseconds: 150),
                    child: widget.sending
                        ? const SizedBox(
                            key: ValueKey('sending'),
                            width: 17,
                            height: 17,
                            child: CircularProgressIndicator(
                              strokeWidth: 2,
                              color: Colors.white,
                            ),
                          )
                        : Icon(
                            widget.busy ? Icons.stop : Icons.arrow_upward,
                            key: ValueKey(widget.busy ? 'stop' : 'send'),
                            size: 18,
                          ),
                  ),
                ),
              ),
            ],
          ),
        ],
      ),
      ),
    );
  }
}

/// Compact toolbar pill for picking the thinking / reasoning effort level.
class _ThinkingEffortButton extends StatelessWidget {
  const _ThinkingEffortButton({
    required this.effort,
    required this.onChanged,
  });

  final String effort;
  final ValueChanged<String> onChanged;

  @override
  Widget build(BuildContext context) {
    final active = effort.isNotEmpty && effort != 'off';
    final isOff = effort == 'off';
    final opt = _thinkingEffortOptions.firstWhere(
      (o) => o.value == effort,
      orElse: () => _thinkingEffortOptions.first,
    );
    final pillLabel = active
        ? '思考 · ${opt.shortLabel}'
        : (isOff ? '思考 · 关' : '思考');

    return PopupMenuButton<String>(
      key: const ValueKey('reasoning-effort-picker'),
      tooltip: '思考强度（思维链）',
      initialValue: effort,
      onSelected: onChanged,
      offset: const Offset(0, -10),
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(12)),
      itemBuilder: (ctx) => [
        for (final o in _thinkingEffortOptions)
          PopupMenuItem<String>(
            key: ValueKey('reasoning-opt-${o.value.isEmpty ? 'auto' : o.value}'),
            value: o.value,
            height: 44,
            child: Row(
              children: [
                Icon(
                  o.value == effort
                      ? Icons.check_circle
                      : Icons.circle_outlined,
                  size: 16,
                  color: o.value == effort
                      ? NekomataColors.thinkingAccent
                      : NekomataColors.textHint,
                ),
                const SizedBox(width: 10),
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    mainAxisSize: MainAxisSize.min,
                    children: [
                      Text(
                        o.label,
                        style: TextStyle(
                          fontSize: 13,
                          fontWeight: o.value == effort
                              ? FontWeight.w600
                              : FontWeight.w500,
                          color: NekomataColors.textPrimary,
                        ),
                      ),
                      Text(
                        o.subtitle,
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
      child: AnimatedContainer(
        duration: const Duration(milliseconds: 180),
        curve: Curves.easeOutCubic,
        padding: const EdgeInsets.symmetric(horizontal: 9, vertical: 5),
        decoration: BoxDecoration(
          color: active
              ? NekomataColors.thinkingPillBg
              : Colors.transparent,
          borderRadius: BorderRadius.circular(999),
          border: Border.all(
            color: active
                ? NekomataColors.thinkingPillBorder
                : NekomataColors.borderSubtle,
          ),
        ),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            Icon(
              Icons.psychology_outlined,
              size: 14.5,
              color: active
                  ? NekomataColors.thinkingAccent
                  : (isOff
                        ? NekomataColors.textHint
                        : NekomataColors.textSecondary),
            ),
            const SizedBox(width: 4),
            Text(
              pillLabel,
              style: TextStyle(
                fontSize: 12,
                fontWeight: active ? FontWeight.w600 : FontWeight.w500,
                color: active
                    ? NekomataColors.thinkingAccent
                    : (isOff
                          ? NekomataColors.textHint
                          : NekomataColors.textSecondary),
              ),
            ),
          ],
        ),
      ),
    );
  }
}

/// Stable wrapper for a live or completed chain-of-thought block.
///
/// Subscribes directly to [streamNotifier] when streaming so reasoning tokens
/// repaint only this single card inside a [RepaintBoundary], and preserves
/// exact widget identity when [streamNotifier] becomes null on completion.
class _ThinkingEntry extends StatefulWidget {
  const _ThinkingEntry({
    super.key,
    this.text = '',
    this.durationMs,
    this.startedAt,
    this.streamNotifier,
    this.manualExpanded,
    required this.forceExpandAll,
    this.animateEntrance = true,
    required this.onToggle,
    this.onLinkTap,
  });

  final String text;
  final int? durationMs;
  final DateTime? startedAt;
  final ValueListenable<_StreamSnapshot>? streamNotifier;
  final bool? manualExpanded;
  final bool forceExpandAll;
  final bool animateEntrance;
  final ValueChanged<bool> onToggle;
  final Future<void> Function(String url)? onLinkTap;

  @override
  State<_ThinkingEntry> createState() => _ThinkingEntryState();
}

class _ThinkingEntryState extends State<_ThinkingEntry> {
  @override
  void initState() {
    super.initState();
    widget.streamNotifier?.addListener(_onStreamUpdate);
  }

  @override
  void didUpdateWidget(covariant _ThinkingEntry oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.streamNotifier != widget.streamNotifier) {
      oldWidget.streamNotifier?.removeListener(_onStreamUpdate);
      widget.streamNotifier?.addListener(_onStreamUpdate);
    }
  }

  void _onStreamUpdate() {
    if (mounted) setState(() {});
  }

  @override
  void dispose() {
    widget.streamNotifier?.removeListener(_onStreamUpdate);
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final snap = widget.streamNotifier?.value;
    final text = snap != null ? snap.text : widget.text;
    final isStreaming = snap != null ? snap.isActive : false;
    final durMs = snap != null ? snap.durationMs : widget.durationMs;
    final cps = snap != null ? snap.charactersPerSecond : 80.0;
    // Live thinking auto-expands so the user watches the chain of thought
    // unfold in real time, then gracefully collapses once answering starts
    // unless the user manually toggled it or enabled "expand all details".
    final expanded =
        widget.manualExpanded ?? (isStreaming || widget.forceExpandAll);

    return RepaintBoundary(
      child: FadeSlideIn(
        animate: widget.animateEntrance,
        offsetY: 4,
        duration: const Duration(milliseconds: 220),
        child: ThinkingBlock(
          text: text,
          isStreaming: isStreaming,
          expanded: expanded,
          durationMs: durMs,
          startedAt: isStreaming ? widget.startedAt : null,
          charactersPerSecond: cps,
          onToggle: () => widget.onToggle(expanded),
          onLinkTap: widget.onLinkTap,
        ),
      ),
    );
  }
}

class _Bubble extends StatefulWidget {
  const _Bubble({
    super.key,
    required this.kind,
    required this.text,
    this.mine = false,
    this.pending = false,
    this.animateEntrance = true,
    this.streamNotifier,
    this.onLinkTap,
  });
  final String kind;
  final String text;
  final bool mine;
  final bool pending;
  final bool animateEntrance;
  final ValueListenable<_StreamSnapshot>? streamNotifier;

  /// Opens Markdown links (assistant messages only; user text stays plain).
  final Future<void> Function(String url)? onLinkTap;

  @override
  State<_Bubble> createState() => _BubbleState();
}

class _BubbleState extends State<_Bubble> {
  @override
  void initState() {
    super.initState();
    widget.streamNotifier?.addListener(_onStreamUpdate);
  }

  @override
  void didUpdateWidget(covariant _Bubble oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.streamNotifier != widget.streamNotifier) {
      oldWidget.streamNotifier?.removeListener(_onStreamUpdate);
      widget.streamNotifier?.addListener(_onStreamUpdate);
    }
  }

  void _onStreamUpdate() {
    if (mounted) setState(() {});
  }

  @override
  void dispose() {
    widget.streamNotifier?.removeListener(_onStreamUpdate);
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final snap = widget.streamNotifier?.value;
    final text = snap != null ? snap.text : widget.text;
    final pending = snap != null ? snap.isActive : widget.pending;
    final cps = snap != null ? snap.charactersPerSecond : 80.0;
    final tps = snap != null ? snap.tokensPerSecond : 0.0;

    final Widget body;
    if (widget.mine || widget.onLinkTap == null) {
      body = SelectableText(
        text,
        style: const TextStyle(
          fontSize: 13.5,
          height: 1.55,
          color: NekomataColors.textPrimary,
        ),
      );
    } else {
      // Assistant output renders as Markdown (Docs/gpt_markdown) with
      // speed-matched blurIn reveal and growIn block entrances; vertical scroll
      // smoothing is handled by the single outer SmoothScrollController spring
      // activity without double-spring phase lag or per-frame ListView relayout.
      body = SelectionArea(
        child: GptMarkdown(
          text,
          style: const TextStyle(
            fontSize: 13.5,
            height: 1.6,
            color: NekomataColors.textPrimary,
          ),
          animation: GptMarkdownAnimation.blurIn,
          blockAnimation: GptMarkdownBlockAnimation.growIn,
          isStreaming: pending,
          charactersPerSecond: cps,
          revealFadeSeconds: 0.42,
          blockAnimationDuration: const Duration(milliseconds: 260),
          blockAnimationCurve: Curves.easeOutCubic,
          onLinkTap: (url, _) => widget.onLinkTap!(url),
        ),
      );
    }
    if (!widget.mine) {
      // Assistant text sits directly on the clean white canvas inside a
      // RepaintBoundary; the fixed-height 24px footer slot smoothly crossfades
      // from streaming speed telemetry to the copy action with 0px layout jump
      // and zero horizontal paragraph reflow on completion.
      return RepaintBoundary(
        child: FadeSlideIn(
          animate: widget.animateEntrance,
          offsetY: 4,
          child: Padding(
            padding: const EdgeInsets.fromLTRB(2, 8, 2, 6),
            child: Column(
              crossAxisAlignment: CrossAxisAlignment.stretch,
              mainAxisSize: MainAxisSize.min,
              children: [
                Align(alignment: Alignment.centerLeft, child: body),
                const SizedBox(height: 4),
                SizedBox(
                  height: 24,
                  child: Align(
                    alignment: Alignment.centerLeft,
                    child: AnimatedSwitcher(
                      duration: const Duration(milliseconds: 220),
                      switchInCurve: Curves.easeOutCubic,
                      switchOutCurve: Curves.easeInCubic,
                      child: pending
                          ? Row(
                              key: const ValueKey('stream-meta'),
                              mainAxisSize: MainAxisSize.min,
                              children: [
                                const StreamingDots(),
                                if (tps > 0) ...[
                                  const SizedBox(width: 6),
                                  Text(
                                    '${tps.toStringAsFixed(1)} tok/s',
                                    style: const TextStyle(
                                      fontSize: 11,
                                      color: NekomataColors.textHint,
                                      fontFeatures: [
                                        FontFeature.tabularFigures(),
                                      ],
                                    ),
                                  ),
                                ],
                              ],
                            )
                          : (text.trim().isNotEmpty
                                ? InkWell(
                                    key: const ValueKey('copy-action'),
                                    onTap: () {
                                      Clipboard.setData(
                                        ClipboardData(text: text),
                                      );
                                      ScaffoldMessenger.of(
                                        context,
                                      ).showSnackBar(
                                        const SnackBar(
                                          content: Text('已复制回复内容'),
                                          duration: Duration(
                                            milliseconds: 1200,
                                          ),
                                        ),
                                      );
                                    },
                                    borderRadius: BorderRadius.circular(6),
                                    child: const Padding(
                                      padding: EdgeInsets.symmetric(
                                        horizontal: 4,
                                        vertical: 3,
                                      ),
                                      child: Icon(
                                        Icons.copy_outlined,
                                        size: 14,
                                        color: NekomataColors.textHint,
                                      ),
                                    ),
                                  )
                                : const SizedBox.shrink(
                                    key: ValueKey('empty-footer'),
                                  )),
                    ),
                  ),
                ),
              ],
            ),
          ),
        ),
      );
    }
    return FadeSlideIn(
      animate: widget.animateEntrance,
      offsetY: 4,
      child: Align(
        alignment: Alignment.centerRight,
        child: Container(
          margin: const EdgeInsets.symmetric(vertical: 6),
          padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 10),
          constraints: const BoxConstraints(maxWidth: 600),
          decoration: BoxDecoration(
            color: NekomataColors.userBubble,
            borderRadius: BorderRadius.circular(14),
            border: Border.all(color: NekomataColors.userBubbleBorder),
          ),
          child: Row(
            mainAxisSize: MainAxisSize.min,
            children: [
              Flexible(child: body),
              if (pending) ...[
                const SizedBox(width: 8),
                const StreamingDots(),
              ],
            ],
          ),
        ),
      ),
    );
  }
}

/// Slash commands understood by the chat input (Plan 16 §2 subset backed by
/// NMP: /help is local, /interrupt and /doctor call the Core).
enum SlashKind { none, help, interrupt, doctor, compact, unknown }

class SlashCommand {
  const SlashCommand(this.kind, [this.arg = '']);
  final SlashKind kind;
  final String arg;
}

SlashCommand parseSlash(String text) {
  final t = text.trim();
  if (!t.startsWith('/')) return const SlashCommand(SlashKind.none);
  final space = t.indexOf(' ');
  final cmd = (space < 0 ? t.substring(1) : t.substring(1, space))
      .toLowerCase();
  final rest = space < 0 ? '' : t.substring(space + 1).trim();
  switch (cmd) {
    case 'help':
      return const SlashCommand(SlashKind.help);
    case 'interrupt':
    case 'stop':
      return const SlashCommand(SlashKind.interrupt);
    case 'doctor':
      return const SlashCommand(SlashKind.doctor);
    case 'compact':
      return SlashCommand(SlashKind.compact, rest);
    default:
      return SlashCommand(SlashKind.unknown, cmd);
  }
}

/// ask_user prompt. Options render as buttons when the elicitation schema
/// carries them; otherwise (and additionally) a free-text field is offered.
/// Cancel submits an empty answer so the turn never hangs: elicit/request
/// has no server-side expiry.


/// opencode-style searchable model selector dialog: search bar + recent models
/// + models grouped by provider. Returns `[]` for default, `[provider, model]`
/// for an explicit selection, or `null` on cancel.
class _ModelSelectDialog extends StatefulWidget {
  const _ModelSelectDialog({
    required this.providers,
    required this.recent,
    required this.selectedProvider,
    required this.selectedModel,
    required this.providerIdOf,
    required this.modelsOf,
  });

  final List<Map<String, dynamic>> providers;
  final List<List<String>> recent;
  final String? selectedProvider;
  final String? selectedModel;
  final String Function(Map<String, dynamic>) providerIdOf;
  final List<String> Function(Map<String, dynamic>) modelsOf;

  @override
  State<_ModelSelectDialog> createState() => _ModelSelectDialogState();
}

class _ModelSelectDialogState extends State<_ModelSelectDialog> {
  final _search = TextEditingController();
  String _query = '';

  @override
  void dispose() {
    _search.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final q = _query.trim().toLowerCase();

    final availableSet = <String>{};
    final groups = <({String providerId, List<String> models})>[];
    for (final p in widget.providers) {
      final pid = widget.providerIdOf(p);
      final allModels = widget.modelsOf(p);
      for (final m in allModels) {
        availableSet.add('$pid\x00$m');
      }
      final filtered = q.isEmpty
          ? allModels
          : allModels
                .where(
                  (m) =>
                      m.toLowerCase().contains(q) ||
                      pid.toLowerCase().contains(q),
                )
                .toList();
      if (filtered.isNotEmpty) {
        groups.add((providerId: pid, models: filtered));
      }
    }

    final recentFiltered = q.isEmpty
        ? widget.recent
              .where((r) => availableSet.contains('${r[0]}\x00${r[1]}'))
              .toList()
        : <List<String>>[];

    return Dialog(
      insetPadding: const EdgeInsets.all(20),
      shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(14)),
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 520, maxHeight: 560),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(16, 14, 16, 8),
              child: TextField(
                controller: _search,
                autofocus: true,
                decoration: InputDecoration(
                  hintText: '搜索模型或提供商...',
                  prefixIcon: const Icon(Icons.search, size: 20),
                  suffixIcon: q.isNotEmpty
                      ? IconButton(
                          icon: const Icon(Icons.close, size: 18),
                          onPressed: () {
                            _search.clear();
                            setState(() => _query = '');
                          },
                        )
                      : null,
                  isDense: true,
                  border: OutlineInputBorder(
                    borderRadius: BorderRadius.circular(10),
                  ),
                ),
                onChanged: (v) => setState(() => _query = v),
              ),
            ),
            const Divider(height: 1),
            Expanded(
              child: ListView(
                padding: const EdgeInsets.symmetric(vertical: 6),
                children: [
                  if (recentFiltered.isNotEmpty) ...[
                    Padding(
                      padding: const EdgeInsets.fromLTRB(16, 8, 16, 4),
                      child: Text(
                        '最近使用',
                        style: Theme.of(context).textTheme.labelMedium?.copyWith(
                          color: scheme.outline,
                        ),
                      ),
                    ),
                    for (final r in recentFiltered)
                      _modelTile(
                        scheme,
                        providerId: r[0],
                        modelId: r[1],
                        showProviderSubtitle: true,
                      ),
                  ],
                  if (groups.isEmpty)
                    Padding(
                      padding: const EdgeInsets.all(24),
                      child: Center(
                        child: Text(
                          '未找到匹配的模型',
                          style: TextStyle(color: scheme.outline),
                        ),
                      ),
                    )
                  else
                    for (final g in groups) ...[
                      Padding(
                        padding: const EdgeInsets.fromLTRB(16, 10, 16, 4),
                        child: Text(
                          g.providerId,
                          style: Theme.of(context).textTheme.labelMedium
                              ?.copyWith(
                                color: scheme.outline,
                                fontWeight: FontWeight.w600,
                              ),
                        ),
                      ),
                      for (final m in g.models)
                        _modelTile(
                          scheme,
                          providerId: g.providerId,
                          modelId: m,
                          showProviderSubtitle: false,
                        ),
                    ],
                ],
              ),
            ),
          ],
        ),
      ),
    );
  }

  Widget _modelTile(
    ColorScheme scheme, {
    required String providerId,
    required String modelId,
    required bool showProviderSubtitle,
  }) {
    final selected =
        widget.selectedProvider == providerId && widget.selectedModel == modelId;
    return ListTile(
      dense: true,
      leading: const Icon(Icons.memory_outlined, size: 18),
      title: Text(modelId),
      subtitle: showProviderSubtitle ? Text(providerId) : null,
      trailing: selected
          ? Icon(Icons.check, color: scheme.primary, size: 20)
          : null,
      onTap: () => Navigator.pop(context, <String?>[providerId, modelId]),
    );
  }
}


/// OpenCode-style inline question dock rendered above the composer when
/// `ask_user` (`elicit/request`) asks for user input.
class _QuestionDock extends StatefulWidget {
  const _QuestionDock({
    super.key,
    required this.prompt,
    required this.options,
    required this.onSubmit,
  });

  final String prompt;
  final List<String> options;
  final ValueChanged<String> onSubmit;

  @override
  State<_QuestionDock> createState() => _QuestionDockState();
}

class _QuestionDockState extends State<_QuestionDock> {
  final _ctrl = TextEditingController();

  @override
  void dispose() {
    _ctrl.dispose();
    super.dispose();
  }

  void _submitCustom() {
    widget.onSubmit(_ctrl.text.trim());
  }

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Container(
      margin: const EdgeInsets.only(bottom: 10),
      padding: const EdgeInsets.fromLTRB(14, 12, 14, 12),
      decoration: BoxDecoration(
        color: Colors.white,
        borderRadius: BorderRadius.circular(14),
        border: Border.all(color: NekomataColors.border),
        boxShadow: const [
          BoxShadow(
            color: Color(0x0A000000),
            blurRadius: 10,
            offset: Offset(0, 2),
          ),
        ],
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        mainAxisSize: MainAxisSize.min,
        children: [
          Row(
            children: [
              Icon(Icons.help_outline, size: 18, color: scheme.primary),
              const SizedBox(width: 8),
              Expanded(
                child: Text(
                  widget.prompt,
                  style: const TextStyle(
                    fontSize: 14,
                    fontWeight: FontWeight.w600,
                    color: NekomataColors.textPrimary,
                  ),
                ),
              ),
              TextButton(
                onPressed: () => widget.onSubmit(''),
                style: TextButton.styleFrom(
                  visualDensity: VisualDensity.compact,
                  padding: const EdgeInsets.symmetric(horizontal: 8),
                ),
                child: const Text('跳过'),
              ),
            ],
          ),
          if (widget.options.isNotEmpty) ...[
            const SizedBox(height: 8),
            for (var i = 0; i < widget.options.length; i++)
              Padding(
                padding: const EdgeInsets.only(bottom: 6),
                child: InkWell(
                  onTap: () => widget.onSubmit(widget.options[i]),
                  borderRadius: BorderRadius.circular(10),
                  child: Container(
                    padding: const EdgeInsets.symmetric(
                      horizontal: 12,
                      vertical: 9,
                    ),
                    decoration: BoxDecoration(
                      color: NekomataColors.canvas,
                      borderRadius: BorderRadius.circular(10),
                      border: Border.all(color: NekomataColors.border),
                    ),
                    child: Row(
                      children: [
                        Container(
                          width: 20,
                          height: 20,
                          alignment: Alignment.center,
                          decoration: BoxDecoration(
                            shape: BoxShape.circle,
                            border: Border.all(color: NekomataColors.border),
                          ),
                          child: Text(
                            '${i + 1}',
                            style: const TextStyle(
                              fontSize: 11,
                              color: NekomataColors.textSecondary,
                            ),
                          ),
                        ),
                        const SizedBox(width: 10),
                        Expanded(
                          child: Text(
                            widget.options[i],
                            style: const TextStyle(
                              fontSize: 13.5,
                              color: NekomataColors.textPrimary,
                            ),
                          ),
                        ),
                        const Icon(
                          Icons.chevron_right,
                          size: 16,
                          color: NekomataColors.textHint,
                        ),
                      ],
                    ),
                  ),
                ),
              ),
          ],
          const SizedBox(height: 6),
          Row(
            children: [
              Expanded(
                child: TextField(
                  controller: _ctrl,
                  autofocus: widget.options.isEmpty,
                  decoration: InputDecoration(
                    hintText: widget.options.isEmpty
                        ? '输入回答...'
                        : '或输入自定义回答...',
                    isDense: true,
                    contentPadding: const EdgeInsets.symmetric(
                      horizontal: 12,
                      vertical: 10,
                    ),
                    border: OutlineInputBorder(
                      borderRadius: BorderRadius.circular(10),
                    ),
                  ),
                  onSubmitted: (_) => _submitCustom(),
                ),
              ),
              const SizedBox(width: 8),
              FilledButton(
                onPressed: _submitCustom,
                child: const Text('提交'),
              ),
            ],
          ),
        ],
      ),
    );
  }
}

class _ReviewToggleButton extends StatelessWidget {
  const _ReviewToggleButton({required this.scope});

  final ReviewPanelScope scope;

  @override
  Widget build(BuildContext context) {
    final diff = scope.diff;
    final fileCount = diff?.files.length ?? 0;
    final adds = diff?.additions ?? 0;
    final dels = diff?.deletions ?? 0;

    return Padding(
      padding: const EdgeInsets.only(right: 4),
      child: Center(
        child: InkWell(
          key: const ValueKey('toggle-review-panel'),
          onTap: scope.onToggle,
          borderRadius: BorderRadius.circular(8),
          child: AnimatedContainer(
            duration: const Duration(milliseconds: 160),
            padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 5),
            decoration: BoxDecoration(
              color: scope.isOpen
                  ? NekomataColors.primarySoft
                  : NekomataColors.surfaceSubtle,
              borderRadius: BorderRadius.circular(8),
              border: Border.all(
                color: scope.isOpen
                    ? NekomataColors.composerFocusBorder
                    : NekomataColors.border,
              ),
            ),
            child: Row(
              mainAxisSize: MainAxisSize.min,
              children: [
                Icon(
                  Icons.rate_review_outlined,
                  size: 14.5,
                  color: scope.isOpen
                      ? NekomataColors.primary
                      : NekomataColors.textSecondary,
                ),
                const SizedBox(width: 5),
                Text(
                  'Review',
                  style: TextStyle(
                    fontSize: 11.5,
                    fontWeight: FontWeight.w600,
                    color: scope.isOpen
                        ? NekomataColors.primary
                        : NekomataColors.textPrimary,
                  ),
                ),
                if (fileCount > 0) ...[
                  const SizedBox(width: 5),
                  Container(
                    padding: const EdgeInsets.symmetric(
                      horizontal: 5,
                      vertical: 1,
                    ),
                    decoration: BoxDecoration(
                      color: scope.isOpen
                          ? NekomataColors.primary.withValues(alpha: 0.14)
                          : NekomataColors.sidebarSelected,
                      borderRadius: BorderRadius.circular(999),
                    ),
                    child: Text(
                      '$fileCount',
                      style: TextStyle(
                        fontSize: 10.5,
                        fontWeight: FontWeight.w700,
                        color: scope.isOpen
                            ? NekomataColors.primary
                            : NekomataColors.textSecondary,
                      ),
                    ),
                  ),
                ],
                if (adds > 0 || dels > 0) ...[
                  const SizedBox(width: 5),
                  Text(
                    '+$adds',
                    style: const TextStyle(
                      fontSize: 10.5,
                      fontWeight: FontWeight.w600,
                      fontFamily: 'monospace',
                      color: NekomataColors.statusGreen,
                    ),
                  ),
                  const SizedBox(width: 3),
                  Text(
                    '-$dels',
                    style: const TextStyle(
                      fontSize: 10.5,
                      fontWeight: FontWeight.w600,
                      fontFamily: 'monospace',
                      color: NekomataColors.statusRed,
                    ),
                  ),
                ],
              ],
            ),
          ),
        ),
      ),
    );
  }
}
