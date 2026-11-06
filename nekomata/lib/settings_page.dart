import 'package:flutter/material.dart';

import 'nmp_client.dart';

/// Codex-style settings (mirrors the desktop settings screen):
/// a permissions card with working toggles plus a read-only model roster.
/// Everything shown here is backed by a real NMP call; there are no
/// decorative rows.
class SettingsPage extends StatefulWidget {
  const SettingsPage({super.key, required this.client});

  final NmpClientBase client;

  @override
  State<SettingsPage> createState() => _SettingsPageState();
}

class _SettingsPageState extends State<SettingsPage> {
  bool _loading = true;
  String? _error;
  // Effective permissions mode from config/read; backend default is 'ask'.
  String _mode = 'ask';
  // Last non-yolo mode, used to restore when full access is turned off.
  String _priorMode = 'ask';
  List<Map<String, dynamic>> _providers = [];
  bool _saving = false;
  // Saved default model (profiles.default); null/empty = server fallback.
  String? _defProvider;
  String? _defModel;
  // Dropdown selections, seeded from the saved default when possible.
  String? _pickProvider;
  String? _pickModel;
  String? _modelNote;
  // Feature toggles (Windows desktop target: plain Material switches).
  bool _memoryEnabled = true;
  List<_McpServer> _mcpServers = [];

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
      final res = await widget.client.request('config/read', {
        'keys': ['permissions', 'profiles', 'memory', 'mcp'],
      });
      final cfg = (res['config'] as Map?)?.cast<String, dynamic>() ?? {};
      final perms = (cfg['permissions'] as Map?)?.cast<String, dynamic>() ?? {};
      final mode = perms['mode']?.toString() ?? 'ask';
      final profiles = (cfg['profiles'] as Map?)?.cast<String, dynamic>() ?? {};
      final def = (profiles['default'] as Map?)?.cast<String, dynamic>() ?? {};
      final memory = (cfg['memory'] as Map?)?.cast<String, dynamic>() ?? {};
      final mcp = (cfg['mcp'] as Map?)?.cast<String, dynamic>() ?? {};
      final servers = (mcp['servers'] as Map?)?.cast<String, dynamic>() ?? {};
      List<Map<String, dynamic>> providers = [];
      try {
        final pres = await widget.client.request('provider/list', {});
        providers = ((pres['providers'] as List?) ?? [])
            .map((e) => (e as Map).cast<String, dynamic>())
            .toList();
      } catch (_) {
        // Provider roster is informational; a failure must not block settings.
      }
      final statuses = <String, String>{};
      try {
        final mres = await widget.client.request('mcp/list', {});
        for (final e in ((mres['servers'] as List?) ?? [])) {
          final m = (e as Map).cast<String, dynamic>();
          final name = m['server']?.toString() ?? '';
          if (name.isNotEmpty) statuses[name] = m['status']?.toString() ?? '';
        }
      } catch (_) {
        // Status is informational; config-side enabled still toggles.
      }
      if (!mounted) return;
      final dp = def['provider']?.toString();
      final dm = def['model']?.toString();
      setState(() {
        _mode = mode.isEmpty ? 'ask' : mode;
        if (_mode != 'yolo') _priorMode = _mode;
        _providers = providers;
        _defProvider = (dp == null || dp.isEmpty) ? null : dp;
        _defModel = (dm == null || dm.isEmpty) ? null : dm;
        _memoryEnabled = memory['enabled'] as bool? ?? true;
        _mcpServers = servers.keys.map((k) {
          final s = (servers[k] as Map?)?.cast<String, dynamic>() ?? {};
          return _McpServer(
            name: k,
            enabled: s['enabled'] as bool? ?? true,
            status: statuses[k] ?? '',
          );
        }).toList()
          ..sort((a, b) => a.name.compareTo(b.name));
        _seedPicker();
        _modelNote = null;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  /// Seeds the dropdowns from the saved default when it names a known
  /// provider/model, otherwise from the first listed provider.
  void _seedPicker() {
    if (_providers.isEmpty) {
      _pickProvider = null;
      _pickModel = null;
      return;
    }
    String? provider = _pickProvider;
    if (provider == null || _modelsOf(_providerById(provider)).isEmpty) {
      provider = null;
    }
    provider ??= _defProvider != null && _providerById(_defProvider!) != null
        ? _defProvider
        : _str(_providers.first, const ['id', 'ID', 'name']);
    var models = _modelsOf(_providerById(provider));
    String? model = _pickModel;
    if (provider != _pickProvider) {
      model = (_defModel != null && models.contains(_defModel)) ? _defModel : null;
    }
    model ??= models.isNotEmpty ? models.first : null;
    _pickProvider = provider;
    _pickModel = model;
  }

  Map<String, dynamic>? _providerById(String? id) {
    if (id == null) return null;
    for (final p in _providers) {
      if (_str(p, const ['id', 'ID', 'name']) == id) return p;
    }
    return null;
  }

  Future<void> _writeMode(String mode) async {
    final prev = _mode;
    setState(() {
      _mode = mode;
      if (mode != 'yolo') _priorMode = mode;
      _saving = true;
      _error = null;
    });
    try {
      await widget.client.request('config/write', {
        'scope': 'global',
        'patch': {
          'permissions': {'mode': mode}
        },
        'actor_note': 'nekomata-ui settings',
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _mode = prev;
        _error = e.toString();
      });
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text('Save failed: $e')));
      return;
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  void _toggleDefault(bool v) {
    // Default workspace writes auto-approved; high-risk shell still asks.
    _writeMode(v ? 'auto-edit' : 'ask');
  }

  void _toggleFullAccess(bool v) {
    if (v) {
      if (_mode != 'yolo') _priorMode = _mode;
      _writeMode('yolo');
    } else {
      _writeMode(_priorMode);
    }
  }

  /// Writes an arbitrary config patch (global scope). Returns true on success.
  Future<bool> _writePatch(Map<String, dynamic> patch) async {
    setState(() {
      _saving = true;
      _error = null;
    });
    try {
      await widget.client.request('config/write', {
        'scope': 'global',
        'patch': patch,
        'actor_note': 'nekomata-ui settings',
      });
      return true;
    } catch (e) {
      if (!mounted) return false;
      setState(() => _error = e.toString());
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text('Save failed: $e')));
      return false;
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  Future<void> _testModel() async {
    final provider = _pickProvider;
    final model = _pickModel;
    if (provider == null || provider.isEmpty || model == null || model.isEmpty) {
      setState(() => _modelNote = '先选择 Provider 与模型');
      return;
    }
    setState(() {
      _saving = true;
      _modelNote = null;
    });
    try {
      final res = await widget.client.request('provider/test', {
        'provider_id': provider,
        'model': model,
      });
      if (!mounted) return;
      final family = res['family']?.toString() ?? '';
      setState(() => _modelNote = family.isEmpty ? '连接成功' : '连接成功（$family）');
    } catch (e) {
      if (!mounted) return;
      setState(() => _modelNote = '连接失败：$e');
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  Future<void> _saveDefaultModel() async {
    final provider = _pickProvider;
    final model = _pickModel;
    if (provider == null || provider.isEmpty || model == null || model.isEmpty) {
      setState(() => _modelNote = '先选择 Provider 与模型');
      return;
    }
    final ok = await _writePatch({
      'profiles': {
        'default': {'provider': provider, 'model': model}
      },
    });
    if (!mounted || !ok) return;
    setState(() {
      _defProvider = provider;
      _defModel = model;
      _modelNote = '已保存默认模型';
    });
    ScaffoldMessenger.of(context).showSnackBar(const SnackBar(content: Text('默认模型已保存')));
  }

  Future<void> _toggleMemory(bool v) async {
    final prev = _memoryEnabled;
    setState(() => _memoryEnabled = v);
    final ok = await _writePatch({
      'memory': {'enabled': v}
    });
    if (!mounted) return;
    if (!ok) {
      setState(() => _memoryEnabled = prev);
      return;
    }
    ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text(v ? '记忆已开启（下一 Turn 生效）' : '记忆已关闭（下一 Turn 生效）')));
  }

  Future<void> _toggleMcp(String name, bool v) async {
    final idx = _mcpServers.indexWhere((s) => s.name == name);
    if (idx < 0) return;
    final prev = _mcpServers[idx].enabled;
    setState(() => _mcpServers[idx] = _mcpServers[idx].copyWith(enabled: v));
    // Live effect first, persistence second: on persist failure the live
    // flip is reverted too so the two never disagree.
    try {
      await widget.client.request('mcp/setEnabled', {'server': name, 'enabled': v});
    } catch (e) {
      if (!mounted) return;
      setState(() => _mcpServers[idx] = _mcpServers[idx].copyWith(enabled: prev));
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text('切换失败：$e')));
      return;
    }
    final ok = await _writePatch({
      'mcp': {
        'servers': {
          name: {'enabled': v}
        }
      },
    });
    if (!mounted) return;
    if (!ok) {
      try {
        await widget.client.request('mcp/setEnabled', {'server': name, 'enabled': prev});
      } catch (_) {}
      if (mounted) setState(() => _mcpServers[idx] = _mcpServers[idx].copyWith(enabled: prev));
    }
  }

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Scaffold(
      appBar: AppBar(title: const Text('设置')),
      body: _loading
          ? const Center(child: CircularProgressIndicator())
          : ListView(
              padding: const EdgeInsets.all(16),
              children: [
                if (_error != null)
                  Padding(
                    padding: const EdgeInsets.only(bottom: 12),
                    child: Text(_error!, style: TextStyle(color: scheme.error)),
                  ),
                Text('权限', style: Theme.of(context).textTheme.titleMedium),
                const SizedBox(height: 8),
                Card(
                  child: Column(
                    children: [
                      SwitchListTile(
                        title: const Text('默认权限'),
                        subtitle: const Text('默认允许读写工作区文件，shell 等高风险操作仍需逐次审批（ask / auto-edit）。'),
                        value: _mode == 'auto-edit',
                        onChanged: _saving ? null : _toggleDefault,
                      ),
                      const Divider(height: 1),
                      SwitchListTile(
                        title: const Text('完整访问权限'),
                        subtitle: const Text(
                            '开启后无需批准即可执行任何操作（含网络命令），有数据丢失与泄露风险（yolo，仅审计留痕）。'),
                        value: _mode == 'yolo',
                        onChanged: _saving ? null : _toggleFullAccess,
                      ),
                      Padding(
                        padding: const EdgeInsets.fromLTRB(16, 0, 16, 12),
                        child: Align(
                          alignment: Alignment.centerLeft,
                          child: Text('当前生效：permissions.mode = $_mode',
                              style: Theme.of(context).textTheme.bodySmall?.copyWith(color: scheme.outline)),
                        ),
                      ),
                    ],
                  ),
                ),
                const SizedBox(height: 16),
                Text('模型', style: Theme.of(context).textTheme.titleMedium),
                const SizedBox(height: 8),
                Card(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.stretch,
                    children: [
                      ListTile(
                        leading: const Icon(Icons.smart_toy_outlined),
                        title: const Text('默认模型'),
                        subtitle: Text(_defProvider == null
                            ? '未设置（跟随服务端）'
                            : '$_defProvider / ${_defModel ?? ''}'),
                      ),
                      if (_providers.isNotEmpty) ...[
                        Padding(
                          padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
                          child: DropdownButtonFormField<String>(
                            // Controlled via rebuild key (value: is deprecated):
                            // a new selection rebuilds the field with it.
                            key: ValueKey('provider-$_pickProvider'),
                            initialValue: _pickProvider,
                            decoration: const InputDecoration(
                              labelText: 'Provider',
                              border: OutlineInputBorder(),
                            ),
                            items: [
                              for (final p in _providers)
                                DropdownMenuItem(
                                  value: _str(p, const ['id', 'ID', 'name']),
                                  child: Text(_str(p, const ['id', 'ID', 'name'])),
                                ),
                            ],
                            onChanged: _saving
                                ? null
                                : (v) => setState(() {
                                      _pickProvider = v;
                                      final models = _modelsOf(_providerById(v));
                                      _pickModel = models.isNotEmpty ? models.first : null;
                                      _modelNote = null;
                                    }),
                          ),
                        ),
                        Padding(
                          padding: const EdgeInsets.fromLTRB(16, 0, 16, 8),
                          child: DropdownButtonFormField<String>(
                            key: ValueKey('model-$_pickModel'),
                            initialValue: _pickModel,
                            decoration: const InputDecoration(
                              labelText: 'Model',
                              border: OutlineInputBorder(),
                            ),
                            items: [
                              for (final m in _modelsOf(_providerById(_pickProvider)))
                                DropdownMenuItem(value: m, child: Text(m)),
                            ],
                            onChanged: _saving
                                ? null
                                : (v) => setState(() {
                                      _pickModel = v;
                                      _modelNote = null;
                                    }),
                          ),
                        ),
                        Padding(
                          padding: const EdgeInsets.fromLTRB(16, 0, 16, 4),
                          child: Row(
                            children: [
                              OutlinedButton.icon(
                                onPressed: _saving ? null : _testModel,
                                icon: const Icon(Icons.bolt_outlined, size: 18),
                                label: const Text('测试连接'),
                              ),
                              const SizedBox(width: 8),
                              FilledButton.icon(
                                onPressed: _saving ? null : _saveDefaultModel,
                                icon: const Icon(Icons.save_outlined, size: 18),
                                label: const Text('保存为默认'),
                              ),
                            ],
                          ),
                        ),
                        if (_modelNote != null)
                          Padding(
                            padding: const EdgeInsets.fromLTRB(16, 0, 16, 12),
                            child: Text(_modelNote!,
                                style: Theme.of(context).textTheme.bodySmall?.copyWith(color: scheme.outline)),
                          ),
                      ],
                    ],
                  ),
                ),
                const SizedBox(height: 16),
                Text('功能开关', style: Theme.of(context).textTheme.titleMedium),
                const SizedBox(height: 8),
                Card(
                  child: Column(
                    children: [
                      SwitchListTile(
                        title: const Text('记忆'),
                        subtitle: const Text('关闭后不再读写记忆（下一 Turn 生效）。'),
                        value: _memoryEnabled,
                        onChanged: _saving ? null : _toggleMemory,
                      ),
                      const Divider(height: 1),
                      if (_mcpServers.isEmpty)
                        const ListTile(
                          leading: Icon(Icons.extension_outlined),
                          title: Text('暂无 MCP 服务器'),
                          subtitle: Text('在服务端配置 mcp.servers 后此处列出'),
                        )
                      else
                        for (final s in _mcpServers)
                          SwitchListTile(
                            title: Text(s.name),
                            subtitle: Text(s.status.isEmpty
                                ? 'MCP 工具服务'
                                : '状态：${s.status}'),
                            value: s.enabled,
                            onChanged: _saving ? null : (v) => _toggleMcp(s.name, v),
                          ),
                      const Padding(
                        padding: EdgeInsets.fromLTRB(16, 0, 16, 12),
                        child: Align(
                          alignment: Alignment.centerLeft,
                          child: Text('MCP 开关即时生效并持久化；记忆开关下一 Turn 生效。'),
                        ),
                      ),
                    ],
                  ),
                ),
                const SizedBox(height: 16),
                Text('服务商一览', style: Theme.of(context).textTheme.titleMedium),
                const SizedBox(height: 8),
                Card(
                  child: _providers.isEmpty
                      ? const ListTile(
                          leading: Icon(Icons.memory_outlined),
                          title: Text('暂无可用 Provider'),
                          subtitle: Text('在服务端配置 providers 后此处列出'),
                        )
                      : Column(
                          children: [
                            for (final p in _providers)
                              ListTile(
                                leading: const Icon(Icons.memory_outlined),
                                title: Text(_str(p, const ['id', 'ID', 'name'])),
                                subtitle: Text(_modelsOf(p).join(', ')),
                              ),
                            const Padding(
                              padding: EdgeInsets.fromLTRB(16, 0, 16, 12),
                              child: Align(
                                alignment: Alignment.centerLeft,
                                child: Text('也可在每条消息发送时单独选择模型（覆盖此处默认）。'),
                              ),
                            ),
                          ],
                        ),
                ),
              ],
            ),
    );
  }

  static String _str(Map<String, dynamic> m, List<String> keys) {
    for (final k in keys) {
      final v = m[k];
      if (v is String && v.isNotEmpty) return v;
    }
    return 'unknown';
  }

  static List<String> _modelsOf(Map<String, dynamic>? p) {
    if (p == null) return const [];
    for (final k in ['models', 'Models']) {
      final v = p[k];
      if (v is List) return v.map((e) => e.toString()).toList();
    }
    return const [];
  }
}

/// One MCP server row (Windows desktop settings): persisted `enabled` from
/// config plus live `status` from mcp/list.
class _McpServer {
  const _McpServer({required this.name, required this.enabled, required this.status});
  final String name;
  final bool enabled;
  final String status;

  _McpServer copyWith({bool? enabled, String? status}) => _McpServer(
        name: name,
        enabled: enabled ?? this.enabled,
        status: status ?? this.status,
      );
}
