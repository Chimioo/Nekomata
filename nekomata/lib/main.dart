import 'dart:async';
import 'dart:typed_data';

import 'package:flutter/material.dart';
import 'package:url_launcher/url_launcher.dart';

import 'app_sandbox.dart';
import 'codex_shell.dart';
import 'mcp_app_view.dart';
import 'mentions.dart';
import 'nmp_client.dart';

void main() {
  runApp(const NekomataApp());
}

class NekomataApp extends StatelessWidget {
  const NekomataApp({super.key});

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      title: 'Nekomata',
      debugShowCheckedModeBanner: false,
      theme: ThemeData(
        colorScheme: ColorScheme.fromSeed(seedColor: const Color(0xFF6C5CE7)),
        useMaterial3: true,
      ),
      home: const EndpointPage(),
    );
  }
}

class EndpointPage extends StatefulWidget {
  const EndpointPage({super.key});

  @override
  State<EndpointPage> createState() => _EndpointPageState();
}

class _EndpointPageState extends State<EndpointPage> {
  final _host = TextEditingController(text: '127.0.0.1');
  final _port = TextEditingController(text: '7788');
  final _noiseLocal = TextEditingController();
  final _noisePeer = TextEditingController();
  final _bootstrap = TextEditingController();
  String _noiseMode = 'off';
  bool _ws = false;
  bool _busy = false;
  String _status = 'disconnected';
  String? _error;

  Future<bool> _openUrl(Uri url) async {
    try {
      return await launchUrl(url, mode: LaunchMode.externalApplication);
    } catch (_) {
      return false;
    }
  }

  @override
  void dispose() {
    _host.dispose();
    _port.dispose();
    _noiseLocal.dispose();
    _noisePeer.dispose();
    _bootstrap.dispose();
    super.dispose();
  }

  Uint8List? _parseKey(TextEditingController c, String label) {
    final t = c.text.trim();
    if (t.isEmpty) return null;
    try {
      return NmpClient.parseNoiseKey(t);
    } catch (_) {
      throw FormatException('$label: want 32 raw bytes, base64 or hex');
    }
  }

  Future<void> _connect() async {
    setState(() {
      _busy = true;
      _error = null;
    });
    late final Uint8List? localKey;
    late final Uint8List? peerKey;
    try {
      localKey = _parseKey(_noiseLocal, 'Local static key');
      peerKey = _parseKey(_noisePeer, 'Peer static');
    } catch (e) {
      setState(() {
        _busy = false;
        _error = e.toString();
      });
      return;
    }
    final client = NmpClient(
      host: _host.text.trim(),
      port: int.tryParse(_port.text.trim()) ?? 7788,
      useWebSocket: _ws,
      noiseMode: _noiseMode == 'off' ? null : _noiseMode,
      noiseStatic: localKey,
      noisePeerStatic: peerKey,
      bootstrapToken:
          _bootstrap.text.trim().isEmpty ? null : _bootstrap.text.trim(),
    );
    try {
      await client.connect();
      if (!mounted) return;
      await Navigator.of(context).push(MaterialPageRoute(
        builder: (_) => CodexShell(
          client: client,
          openUrl: _openUrl,
          chatBuilder: (context, thread, {initialMessage}) => ChatPage(
            client: client,
            thread: thread,
            openUrl: _openUrl,
            initialMessage: initialMessage,
          ),
        ),
      ));
      setState(() => _status = 'disconnected');
    } catch (e) {
      setState(() => _error = e.toString());
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(title: const Text('Nekomata')),
      body: Center(
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 420),
          child: ListView(
            padding: const EdgeInsets.all(24),
            shrinkWrap: true,
            children: [
              const Text('Connect to a Core', style: TextStyle(fontSize: 22, fontWeight: FontWeight.w600)),
              const SizedBox(height: 8),
              Text(_status, style: TextStyle(color: Theme.of(context).colorScheme.outline)),
              const SizedBox(height: 24),
              TextField(
                controller: _host,
                decoration: const InputDecoration(labelText: 'Host', border: OutlineInputBorder()),
              ),
              const SizedBox(height: 12),
              TextField(
                controller: _port,
                keyboardType: TextInputType.number,
                decoration: const InputDecoration(labelText: 'Port', border: OutlineInputBorder()),
              ),
              const SizedBox(height: 8),
              SwitchListTile(
                value: _ws,
                onChanged: (v) => setState(() => _ws = v),
                title: const Text('Use WebSocket (/nmp)'),
                contentPadding: EdgeInsets.zero,
              ),
              const SizedBox(height: 8),
              DropdownButtonFormField<String>(
                initialValue: _noiseMode,
                decoration: const InputDecoration(
                  labelText: 'Noise E2E',
                  border: OutlineInputBorder(),
                ),
                items: const [
                  DropdownMenuItem(value: 'off', child: Text('Off')),
                  DropdownMenuItem(value: 'xx', child: Text('XX (opportunistic)')),
                  DropdownMenuItem(value: 'ik', child: Text('IK (pinned peer)')),
                ],
                onChanged: (v) => setState(() => _noiseMode = v ?? 'off'),
              ),
              if (_noiseMode != 'off') ...[
                const SizedBox(height: 12),
                TextField(
                  controller: _noiseLocal,
                  decoration: const InputDecoration(
                    labelText: 'Local static key (optional)',
                    hintText: 'base64 or hex; empty = ephemeral',
                    border: OutlineInputBorder(),
                  ),
                ),
              ],
              if (_noiseMode == 'ik') ...[
                const SizedBox(height: 12),
                TextField(
                  controller: _noisePeer,
                  decoration: const InputDecoration(
                    labelText: 'Peer static (responder noise_pub)',
                    hintText: 'base64 or hex from serve log / pair QR',
                    border: OutlineInputBorder(),
                  ),
                ),
              ],
              const SizedBox(height: 12),
              TextField(
                controller: _bootstrap,
                decoration: const InputDecoration(
                  labelText: 'Bootstrap token (optional, M5)',
                  hintText: 'per-boot token from CoreService; empty = disabled',
                  border: OutlineInputBorder(),
                ),
              ),
              const SizedBox(height: 16),
              FilledButton.icon(
                onPressed: _busy ? null : _connect,
                icon: _busy
                    ? const SizedBox(width: 18, height: 18, child: CircularProgressIndicator(strokeWidth: 2))
                    : const Icon(Icons.link),
                label: Text(_busy ? 'Connecting…' : 'Connect'),
              ),
              if (_error != null) ...[
                const SizedBox(height: 16),
                Text(_error!, style: TextStyle(color: Theme.of(context).colorScheme.error)),
              ],
            ],
          ),
        ),
      ),
    );
  }
}

class ChatPage extends StatefulWidget {
  const ChatPage({super.key, required this.client, required this.thread, this.openUrl, this.initialMessage});
  final NmpClientBase client;
  final Map<String, dynamic> thread;
  /// Opens a URL in the system browser. Defaults to url_launcher's external
  /// application mode; tests inject a fake.
  final Future<bool> Function(Uri url)? openUrl;
  /// Optional first message, sent automatically after the thread opens.
  /// Used by the empty-state composer so a new chat can start inline.
  final String? initialMessage;

  @override
  State<ChatPage> createState() => _ChatPageState();
}

class _ChatPageState extends State<ChatPage> {
  final _input = TextEditingController();
  final _scroll = ScrollController();
  final List<Map<String, dynamic>> _items = [];
  final Map<String, String> _streaming = {};
  final Set<String> _openElicits = {};
  final Set<String> _openOAuth = {};
  final Map<String, Map<String, dynamic>> _approvals = {};
  List<Map<String, dynamic>> _providers = [];
  String? _selectedProvider;
  String? _selectedModel;
  StreamSubscription? _sub;
  bool _busy = false;
  String? _error;

  String get _threadId => widget.thread['id'].toString();

  @override
  void initState() {
    super.initState();
    _sub = widget.client.events.listen(_onEvent);
    _openThread().then((_) {
      if (!mounted) return;
      final first = widget.initialMessage;
      if (first != null && first.trim().isNotEmpty) {
        _sendText(first.trim());
      }
    });
    _loadProviders();
  }

  Future<void> _loadProviders() async {
    try {
      final res = await widget.client.request('provider/list', {});
      final list = ((res['providers'] as List?) ?? [])
          .map((e) => (e as Map).cast<String, dynamic>())
          .toList();
      if (!mounted) return;
      setState(() => _providers = list);
    } catch (_) {
      // Model picker stays hidden; sends fall back to server defaults.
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
      return _providers.isEmpty ? 'Default model' : 'Default model · tap to select';
    }
    if (_selectedModel == null || _selectedModel!.isEmpty) return _selectedProvider!;
    return '$_selectedProvider / $_selectedModel';
  }

  Future<void> _showModelPicker() async {
    if (_providers.isEmpty) return;
    final picked = await showModalBottomSheet<List<String?>?>(
      context: context,
      showDragHandle: true,
      builder: (ctx) => SafeArea(
        child: ListView(
          shrinkWrap: true,
          children: [
            ListTile(
              leading: const Icon(Icons.smart_toy_outlined),
              title: const Text('Default model'),
              subtitle: const Text('Follow server default'),
              trailing: _selectedProvider == null ? const Icon(Icons.check) : null,
              onTap: () => Navigator.pop(ctx, null),
            ),
            const Divider(height: 1),
            for (final p in _providers)
              for (final m in _providerModels(p))
                ListTile(
                  leading: const Icon(Icons.memory_outlined),
                  title: Text(m),
                  subtitle: Text(_providerId(p)),
                  trailing: (_selectedProvider == _providerId(p) && _selectedModel == m)
                      ? const Icon(Icons.check)
                      : null,
                  onTap: () => Navigator.pop(ctx, [_providerId(p), m]),
                ),
          ],
        ),
      ),
    );
    if (!mounted) return;
    if (picked == null) {
      setState(() {
        _selectedProvider = null;
        _selectedModel = null;
      });
    } else if (picked.isNotEmpty) {
      setState(() {
        _selectedProvider = picked[0];
        _selectedModel = picked.length > 1 ? picked[1] : null;
      });
    }
  }

  Future<void> _openThread() async {
    try {
      await widget.client.request('thread/attach', {'thread_id': _threadId, 'after_seq': 0, 'limit': 500});
      final res = await widget.client.request('thread/read', {'thread_id': _threadId, 'after_seq': 0, 'limit': 1000});
      final list = (res['items'] as List? ?? [])
          .map((e) => (e as Map).cast<String, dynamic>())
          .toList();
      setState(() => _items
        ..clear()
        ..addAll(list));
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
        if (id != null && delta != null) {
          setState(() => _streaming[id] = (_streaming[id] ?? '') + delta);
          _scrollDown();
        }
        break;
      case 'item/completed':
        final item = (e['item'] as Map?)?.cast<String, dynamic>();
        if (item != null) {
          setState(() {
            _streaming.remove(item['id']);
            _items.add(item);
          });
          _scrollDown();
        }
        break;
      case 'turn/started':
        setState(() => _busy = true);
        break;
      case 'turn/completed':
      case 'turn/failed':
        setState(() {
          _busy = false;
          _streaming.clear();
        });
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
          ScaffoldMessenger.of(context).showSnackBar(
            SnackBar(content: Text(e['text']?.toString() ?? '')),
          );
        }
        break;
      case 'elicit/request':
        final elicitId = e['elicit_id']?.toString();
        if (elicitId != null && _openElicits.add(elicitId)) {
          _showElicit(elicitId, e);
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
        setState(() => _items.add(item));
        _scrollDown();
        break;
    }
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
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text('Approval failed: $e')));
      await _openThread();
    }
  }

  Future<void> _send() async {
    final text = _input.text.trim();
    if (text.isEmpty || _busy) return;
    _input.clear();
    await _sendText(text);
  }

  /// Sends one chat message (slash commands, @-mentions and the selected
  /// model all apply here), shared by the composer and the empty-state entry.
  Future<void> _sendText(String text) async {
    if (text.isEmpty || _busy) return;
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
    try {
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
      final params = <String, dynamic>{'thread_id': _threadId, 'message': message};
      if (_selectedProvider != null && _selectedProvider!.isNotEmpty) {
        params['provider_id'] = _selectedProvider!;
      }
      if (_selectedModel != null && _selectedModel!.isNotEmpty) {
        params['model'] = _selectedModel!;
      }
      await widget.client.request('turn/start', params);
      setState(() => _busy = true);
    } catch (e) {
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(e.toString())));
    }
    _scrollDown();
  }

  /// Resolves one @-mention (delegates to the shared, tested resolver).
  Future<String?> _resolveMention(String token) => resolveMention(widget.client, token);

  void _showHelp() {
    if (!mounted) return;
    showDialog(
      context: context,
      builder: (_) => const AlertDialog(
        title: Text('Commands'),
        content: SelectableText('/help — this list\n/interrupt — stop the current turn\n/doctor — Core self-check report\n/compact [focus] — compress history now'),
      ),
    );
  }

  Future<void> _runCompact(String focus) async {
    try {
      final res = await widget.client.request('turn/compact', {'thread_id': _threadId, 'focus': focus});
      final item = (res['item'] as Map?)?.cast<String, dynamic>();
      final payload = (item?['payload'] as Map?)?.cast<String, dynamic>() ?? <String, dynamic>{};
      final covers = payload['covers']?.toString() ?? '';
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('Compacted $covers (${payload['variant'] ?? 'summary'})')),
      );
      await _openThread();
    } catch (e) {
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(e.toString())));
    }
  }

  Future<void> _showDoctor() async {
    Map<String, dynamic> res;
    try {
      res = await widget.client.request('system/doctor', {});
    } catch (e) {
      if (mounted) ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text(e.toString())));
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
                          c['status'] == 'ok' ? Icons.check_circle : Icons.warning,
                          size: 20,
                        ),
                        title: Text(c['name']?.toString() ?? '?'),
                        subtitle: Text(c['detail']?.toString() ?? ''),
                      ),
                  ],
                ),
        ),
        actions: [TextButton(onPressed: () => Navigator.pop(context), child: const Text('Close'))],
      ),
    );
  }

  Future<void> _interrupt() async {
    try {
      await widget.client.request('turn/interrupt', {'thread_id': _threadId});
    } catch (_) {}
  }

  Future<void> _showElicit(String elicitId, Map<String, dynamic> e) async {
    try {
      final schema = (e['schema'] as Map?)?.cast<String, dynamic>() ?? <String, dynamic>{};
      final options = ((schema['options'] as List?) ?? [])
          .map((x) => x.toString())
          .toList();
      final answer = await showDialog<String>(
        context: context,
        barrierDismissible: false,
        builder: (_) => ElicitDialog(
          prompt: e['prompt']?.toString() ?? 'Input needed',
          options: options,
        ),
      );
      await widget.client.request('elicit/respond', {
        'elicit_id': elicitId,
        'result': {'answer': answer ?? ''},
      });
    } catch (_) {
      // Connection lost mid-elicit; the turn will surface the failure.
    } finally {
      _openElicits.remove(elicitId);
    }
  }

  Future<void> _showOAuth(String server, String authUrl, String code) async {
    final open = widget.openUrl ??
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
              final res = await widget.client.request('mcp/oauthCallback', {'server': server});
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

  void _scrollDown() {
    WidgetsBinding.instance.addPostFrameCallback((_) {
      if (_scroll.hasClients) {
        _scroll.animateTo(_scroll.position.maxScrollExtent,
            duration: const Duration(milliseconds: 180), curve: Curves.easeOut);
      }
    });
  }

  @override
  void dispose() {
    _sub?.cancel();
    _input.dispose();
    _scroll.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final waiting = _approvals.isNotEmpty;
    return Scaffold(
      appBar: AppBar(
        title: Text(widget.thread['title']?.toString() ?? 'Thread'),
        actions: [
          Padding(
            padding: const EdgeInsets.only(right: 4),
            child: Center(child: CodexStatusPill(busy: _busy, waitingApproval: waiting)),
          ),
          if (_busy)
            IconButton(onPressed: _interrupt, icon: const Icon(Icons.stop_circle_outlined), tooltip: 'Interrupt'),
        ],
      ),
      body: Column(
        children: [
          if (_error != null)
            MaterialBanner(content: Text(_error!), actions: [
              TextButton(onPressed: () => setState(() => _error = null), child: const Text('Dismiss')),
            ]),
          Expanded(
            child: ListView.builder(
              controller: _scroll,
              padding: const EdgeInsets.all(12),
              itemCount: _items.length + _streaming.length,
              itemBuilder: (context, i) {
                if (i >= _items.length) {
                  final entry = _streaming.entries.elementAt(i - _items.length);
                  return _Bubble(
                    kind: 'assistant_message',
                    text: entry.value,
                    pending: true,
                  );
                }
                return _buildItem(_items[i]);
              },
            ),
          ),
          SafeArea(
            top: false,
            child: Padding(
              padding: const EdgeInsets.fromLTRB(8, 0, 8, 8),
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
                          : (req is Map ? req.toString() : req?.toString() ?? '');
                      return CodexApprovalCard(
                        approvalId: id,
                        title: tool.isNotEmpty ? tool : (kind.isNotEmpty ? kind : 'Approve action?'),
                        summary: detail,
                        onDecide: _respondApproval,
                      );
                    }),
                  Row(
                    children: [
                      Expanded(
                        child: TextField(
                          controller: _input,
                          minLines: 1,
                          maxLines: 5,
                          decoration: InputDecoration(
                            hintText: _busy
                                ? 'Agent is working…'
                                : 'Message Nekomata · @mention resources · / for commands',
                            border: const OutlineInputBorder(),
                            isDense: true,
                          ),
                          onSubmitted: (_) => _send(),
                        ),
                      ),
                      const SizedBox(width: 8),
                      IconButton.filled(
                        onPressed: _busy ? _interrupt : _send,
                        tooltip: _busy ? 'Stop' : 'Send',
                        icon: Icon(_busy ? Icons.stop : Icons.send),
                      ),
                    ],
                  ),
                  const SizedBox(height: 4),
                  Row(
                    children: [
                      TextButton.icon(
                        onPressed: _providers.isEmpty ? null : _showModelPicker,
                        icon: const Icon(Icons.smart_toy_outlined, size: 18),
                        label: Text(
                          _modelLabel(),
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                        ),
                        style: TextButton.styleFrom(
                          padding: const EdgeInsets.symmetric(horizontal: 8),
                          minimumSize: Size.zero,
                          tapTargetSize: MaterialTapTargetSize.shrinkWrap,
                        ),
                      ),
                      const Spacer(),
                      if (_selectedProvider != null)
                        TextButton(
                          onPressed: () => setState(() {
                            _selectedProvider = null;
                            _selectedModel = null;
                          }),
                          child: const Text('Default model'),
                        ),
                    ],
                  ),
                ],
              ),
            ),
          ),
        ],
      ),
    );
  }

  Widget _buildItem(Map<String, dynamic> item) {
    final kind = item['kind']?.toString() ?? 'unknown';
    final payload = (item['payload'] as Map?)?.cast<String, dynamic>() ?? <String, dynamic>{};
    switch (kind) {
      case 'user_message':
        return _Bubble(kind: kind, text: payload['text']?.toString() ?? '', mine: true);
      case 'assistant_message':
        return _Bubble(kind: kind, text: payload['text']?.toString() ?? '');
      case 'steering':
        return _Bubble(kind: kind, text: '↪ ${payload['text']}', mine: true);
      case 'reasoning':
        return _CollapsibleCard(title: 'Reasoning', child: Text(payload['text']?.toString() ?? ''));
      case 'tool_call':
        return _CollapsibleCard(
          title: 'Tool call · ${payload['name']}',
          child: SelectableText(payload['args_json']?.toString() ?? ''),
        );
      case 'tool_result':
        final ok = payload['ok'] == true;
        final body = ok ? (payload['text']?.toString() ?? '') : (payload['error']?.toString() ?? 'failed');
        return _CollapsibleCard(
          title: '${ok ? '✓' : '✗'} ${payload['name']}',
          child: SelectableText(body),
        );
      case 'notice':
        return Padding(
          padding: const EdgeInsets.symmetric(vertical: 4),
          child: Text(payload['text']?.toString() ?? '',
              textAlign: TextAlign.center,
              style: TextStyle(color: Theme.of(context).colorScheme.outline, fontSize: 12)),
        );
      case 'compaction':
        return _CollapsibleCard(
          title: 'Compacted history (${payload['variant'] ?? 'summary'})',
          child: SelectableText(payload['summary']?.toString() ?? ''),
        );
      case 'turn_stats':
        final tokens = payload['tokens'] as Map? ?? {};
        return Padding(
          padding: const EdgeInsets.symmetric(vertical: 4),
          child: Text(
            'tokens in ${tokens['in']} · out ${tokens['out']} · steps ${payload['steps']}',
            textAlign: TextAlign.center,
            style: TextStyle(color: Theme.of(context).colorScheme.outline, fontSize: 11),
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
          onOpen: () => Navigator.of(context).push(MaterialPageRoute(
            builder: (_) => McpAppScreen(client: widget.client, app: advert),
          )),
        );
      case 'mcp_app_blocked':
        return AppWarningCard(
          reasons: ((payload['reasons'] as List?) ?? []).map((x) => x.toString()).toList(),
          rawUri: payload['uri']?.toString() ?? '',
        );
      case 'environment_context':
      case 'memory_injection':
      case 'hook_injection':
      case 'system_reminder':
        return const SizedBox.shrink();
      default:
        return _CollapsibleCard(title: kind, child: SelectableText(payload.toString()));
    }
  }
}

class _Bubble extends StatelessWidget {
  const _Bubble({required this.kind, required this.text, this.mine = false, this.pending = false});
  final String kind;
  final String text;
  final bool mine;
  final bool pending;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Align(
      alignment: mine ? Alignment.centerRight : Alignment.centerLeft,
      child: Container(
        margin: const EdgeInsets.symmetric(vertical: 4),
        padding: const EdgeInsets.symmetric(horizontal: 14, vertical: 10),
        constraints: const BoxConstraints(maxWidth: 620),
        decoration: BoxDecoration(
          color: mine ? scheme.primaryContainer : scheme.surfaceContainerHighest,
          borderRadius: BorderRadius.circular(16),
        ),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            Flexible(child: SelectableText(text)),
            if (pending) ...[
              const SizedBox(width: 8),
              const SizedBox(width: 12, height: 12, child: CircularProgressIndicator(strokeWidth: 2)),
            ],
          ],
        ),
      ),
    );
  }
}

class _CollapsibleCard extends StatelessWidget {
  const _CollapsibleCard({required this.title, required this.child});
  final String title;
  final Widget child;

  @override
  Widget build(BuildContext context) {
    return Card(
      margin: const EdgeInsets.symmetric(vertical: 4),
      child: ExpansionTile(
        title: Text(title, maxLines: 1, overflow: TextOverflow.ellipsis, style: const TextStyle(fontSize: 13)),
        tilePadding: const EdgeInsets.symmetric(horizontal: 12),
        childrenPadding: const EdgeInsets.fromLTRB(12, 0, 12, 12),
        children: [Align(alignment: Alignment.centerLeft, child: child)],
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
  final cmd = (space < 0 ? t.substring(1) : t.substring(1, space)).toLowerCase();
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
class ElicitDialog extends StatefulWidget {
  const ElicitDialog({super.key, required this.prompt, required this.options});
  final String prompt;
  final List<String> options;

  @override
  State<ElicitDialog> createState() => _ElicitDialogState();
}

class _ElicitDialogState extends State<ElicitDialog> {
  final _answer = TextEditingController();

  @override
  void dispose() {
    _answer.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: const Text('Input needed'),
      content: SizedBox(
        width: 320,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            SelectableText(widget.prompt),
            if (widget.options.isNotEmpty) ...[
              const SizedBox(height: 12),
              for (final o in widget.options)
                Padding(
                  padding: const EdgeInsets.only(bottom: 8),
                  child: OutlinedButton(
                    onPressed: () => Navigator.pop(context, o),
                    child: Text(o),
                  ),
                ),
            ],
            TextField(
              controller: _answer,
              decoration: const InputDecoration(labelText: 'Answer', border: OutlineInputBorder()),
              onSubmitted: (v) => Navigator.pop(context, v),
            ),
          ],
        ),
      ),
      actions: [
        TextButton(onPressed: () => Navigator.pop(context), child: const Text('Cancel')),
        FilledButton(onPressed: () => Navigator.pop(context, _answer.text), child: const Text('Send')),
      ],
    );
  }
}

/// Device-code login (Plan 09 §6 fallback): the Core already emitted
/// mcp/oauth{auth_url, fallback_code}; the user completes authorization on
/// any device and taps Check until the Core reports complete. [onOpen]
/// launches the system browser (injectable for tests); clipboard copy needs
/// no plugin since all strings render as [SelectableText].
class OAuthDialog extends StatefulWidget {
  const OAuthDialog({
    super.key,
    required this.server,
    required this.authUrl,
    required this.code,
    required this.onCheck,
    required this.onOpen,
  });
  final String server;
  final String authUrl;
  final String code;
  final Future<bool> Function() onCheck;
  final Future<bool> Function() onOpen;

  @override
  State<OAuthDialog> createState() => _OAuthDialogState();
}

class _OAuthDialogState extends State<OAuthDialog> {
  bool _checking = false;
  String? _status;

  Future<void> _check() async {
    setState(() {
      _checking = true;
      _status = null;
    });
    final done = await widget.onCheck();
    if (!mounted) return;
    setState(() => _checking = false);
    if (done) {
      Navigator.pop(context);
    } else {
      setState(() => _status = 'Still waiting — complete authorization, then check again.');
    }
  }

  Future<void> _open() async {
    setState(() {
      _checking = true;
      _status = null;
    });
    final ok = await widget.onOpen();
    if (!mounted) return;
    setState(() {
      _checking = false;
      if (!ok) _status = 'Could not open a browser — long-press to copy the URL instead.';
    });
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: Text('Authorize ${widget.server}'),
      content: SizedBox(
        width: 320,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            const Text('Open this URL on any device:'),
            const SizedBox(height: 4),
            SelectableText(widget.authUrl),
            const SizedBox(height: 12),
            const Text('Enter this code:'),
            SelectableText(widget.code, style: const TextStyle(fontSize: 22, fontWeight: FontWeight.bold)),
            if (_status != null) ...[
              const SizedBox(height: 12),
              Text(_status!),
            ],
          ],
        ),
      ),
      actions: [
        TextButton(onPressed: _checking ? null : () => Navigator.pop(context), child: const Text('Later')),
        TextButton(onPressed: _checking ? null : _open, child: const Text('Open browser')),
        FilledButton(
          onPressed: _checking ? null : _check,
          child: _checking
              ? const SizedBox(width: 16, height: 16, child: CircularProgressIndicator(strokeWidth: 2))
              : const Text('Check'),
        ),
      ],
    );
  }
}
