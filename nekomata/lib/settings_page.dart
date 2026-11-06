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
        'keys': ['permissions'],
      });
      final cfg = (res['config'] as Map?)?.cast<String, dynamic>() ?? {};
      final perms = (cfg['permissions'] as Map?)?.cast<String, dynamic>() ?? {};
      final mode = perms['mode']?.toString() ?? 'ask';
      List<Map<String, dynamic>> providers = [];
      try {
        final pres = await widget.client.request('provider/list', {});
        providers = ((pres['providers'] as List?) ?? [])
            .map((e) => (e as Map).cast<String, dynamic>())
            .toList();
      } catch (_) {
        // Provider roster is informational; a failure must not block settings.
      }
      if (!mounted) return;
      setState(() {
        _mode = mode.isEmpty ? 'ask' : mode;
        if (_mode != 'yolo') _priorMode = _mode;
        _providers = providers;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    } finally {
      if (mounted) setState(() => _loading = false);
    }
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
                                child: Text('默认模型跟随服务端；也可在每条消息发送时单独选择。'),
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

  static List<String> _modelsOf(Map<String, dynamic> p) {
    for (final k in ['models', 'Models']) {
      final v = p[k];
      if (v is List) return v.map((e) => e.toString()).toList();
    }
    return const [];
  }
}
