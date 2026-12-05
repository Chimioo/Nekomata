import 'dart:async';
import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:url_launcher/url_launcher.dart';

import 'mcp_settings.dart';
import 'nmp_client.dart';
import 'providers.dart';
import 'skill_settings.dart';
import 'ui_tokens.dart';

/// Codex-style settings: a left nav (with search) plus a right content pane
/// with white cards. Every row is backed by a real NMP call; providers can be
/// created/edited/deleted from the UI and take effect via Core hot-reload
/// (no restart needed).
class SettingsPage extends StatefulWidget {
  const SettingsPage({super.key, required this.client, this.initialSection = 0});

  final NmpClientBase client;
  final int initialSection;

  @override
  State<SettingsPage> createState() => _SettingsPageState();
}

class _NavSection {
  const _NavSection(this.label, this.icon);
  final String label;
  final IconData icon;
}

const _navSections = [
  _NavSection('常规', Icons.settings_outlined),
  _NavSection('提供商', Icons.memory_outlined),
  _NavSection('MCP', Icons.extension_outlined),
  _NavSection('Skill', Icons.auto_awesome_outlined),
  _NavSection('功能开关', Icons.tune_outlined),
];

class _SettingsPageState extends State<SettingsPage> {
  bool _loading = true;
  String? _error;
  // Effective permissions mode from config/read; backend default is 'ask'.
  String _mode = 'ask';
  // Last non-yolo mode, used to restore when full access is turned off.
  String _priorMode = 'ask';
  Map<String, ProviderConfig> _providerConfigs = {};
  bool _saving = false;
  final Set<String> _pendingToggles = {};
  // Feature toggles (Windows desktop target: plain Material switches).
  bool _memoryEnabled = true;
  List<McpServerConfig> _mcpServers = [];
  List<SkillItem> _skills = [];
  bool _skillHotReload = true;
  int _skillMaxCatalog = 32;
  List<String> _skillExtraRoots = [];
  String _navQuery = '';
  String _presetQuery = '';
  String _mcpPresetQuery = '';
  String _skillQuery = '';
  String _skillScopeFilter = 'all';
  String _skillPresetQuery = '';
  int _navIndex = 0;
  final _scroll = ScrollController();
  final _sectionKeys = [
    GlobalKey(),
    GlobalKey(),
    GlobalKey(),
    GlobalKey(),
    GlobalKey(),
  ];

  @override
  void initState() {
    super.initState();
    _navIndex = widget.initialSection.clamp(0, _navSections.length - 1);
    _load();
  }

  @override
  void dispose() {
    _scroll.dispose();
    super.dispose();
  }

  Future<void> _load({bool silent = false}) async {
    setState(() {
      if (!silent) _loading = true;
      _error = null;
    });
    try {
      final res = await widget.client.request('config/read', {
        'keys': ['permissions', 'memory', 'mcp', 'providers', 'skills'],
      });
      final cfg = (res['config'] as Map?)?.cast<String, dynamic>() ?? {};
      final perms = (cfg['permissions'] as Map?)?.cast<String, dynamic>() ?? {};
      final mode = perms['mode']?.toString() ?? 'ask';
      final memory = (cfg['memory'] as Map?)?.cast<String, dynamic>() ?? {};
      final mcp = (cfg['mcp'] as Map?)?.cast<String, dynamic>() ?? {};
      final servers = (mcp['servers'] as Map?)?.cast<String, dynamic>() ?? {};
      final provs = (cfg['providers'] as Map?)?.cast<String, dynamic>() ?? {};
      final skillsCfg = (cfg['skills'] as Map?)?.cast<String, dynamic>() ?? {};
      final liveMcp = <String, Map<String, dynamic>>{};
      try {
        final mres = await widget.client.request('mcp/list', {});
        for (final e in ((mres['servers'] as List?) ?? [])) {
          final m = (e as Map).cast<String, dynamic>();
          final name = m['server']?.toString() ?? '';
          if (name.isNotEmpty) liveMcp[name] = m;
        }
      } catch (_) {
        // Status is informational; config-side enabled still toggles.
      }
      final loadedSkills = <SkillItem>[];
      try {
        final sres = await widget.client.request('skill/list', {});
        for (final e in ((sres['skills'] as List?) ?? [])) {
          loadedSkills.add(SkillItem.fromJson((e as Map).cast<String, dynamic>()));
        }
      } catch (_) {}
      if (!mounted) return;
      final configs = <String, ProviderConfig>{};
      for (final e in provs.entries) {
        final m = (e.value as Map?)?.cast<String, dynamic>() ?? {};
        configs[e.key.toString()] = ProviderConfig.fromConfig(
          e.key.toString(),
          m,
        );
      }
      final allMcpIds = <String>{...servers.keys.map((e) => e.toString()), ...liveMcp.keys};
      final mcpList = allMcpIds.map((k) {
        final s = (servers[k] as Map?)?.cast<String, dynamic>() ?? {};
        return McpServerConfig.fromMerged(k, s, liveMcp[k]);
      }).toList()..sort((a, b) => a.id.compareTo(b.id));

      final extraRoots = ((skillsCfg['extra_roots'] as List?) ?? [])
          .map((e) => e.toString())
          .where((s) => s.isNotEmpty)
          .toList();
      final maxCatRaw = skillsCfg['max_catalog_entries'];
      final maxCat = maxCatRaw is int
          ? maxCatRaw
          : int.tryParse(maxCatRaw?.toString() ?? '') ?? 32;

      setState(() {
        _mode = mode.isEmpty ? 'ask' : mode;
        if (_mode != 'yolo') _priorMode = _mode;
        _providerConfigs = configs;
        _memoryEnabled = memory['enabled'] as bool? ?? true;
        _mcpServers = mcpList;
        _skills = loadedSkills;
        _skillHotReload = skillsCfg['hot_reload'] as bool? ?? true;
        _skillMaxCatalog = maxCat > 0 ? maxCat : 32;
        _skillExtraRoots = extraRoots;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() => _error = e.toString());
    } finally {
      if (mounted) setState(() => _loading = false);
    }
  }

  Future<void> _writeMode(String mode) async {
    if (_pendingToggles.contains('perm')) return;
    final prev = _mode;
    setState(() {
      _mode = mode;
      if (mode != 'yolo') _priorMode = mode;
      _pendingToggles.add('perm');
      _error = null;
    });
    try {
      await widget.client.request('config/write', {
        'scope': 'global',
        'patch': {
          'permissions': {'mode': mode},
        },
        'actor_note': 'nekomata-ui settings',
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _mode = prev;
        _error = e.toString();
      });
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('Save failed: $e')));
      return;
    } finally {
      if (mounted) setState(() => _pendingToggles.remove('perm'));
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
  Future<bool> _writePatch(
    Map<String, dynamic> patch, {
    String? toggleKey,
  }) async {
    setState(() {
      if (toggleKey != null) {
        _pendingToggles.add(toggleKey);
      } else {
        _saving = true;
      }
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
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('Save failed: $e')));
      return false;
    } finally {
      if (mounted) {
        setState(() {
          if (toggleKey != null) {
            _pendingToggles.remove(toggleKey);
          } else {
            _saving = false;
          }
        });
      }
    }
  }

  Future<void> _toggleMemory(bool v) async {
    if (_pendingToggles.contains('memory')) return;
    final prev = _memoryEnabled;
    setState(() => _memoryEnabled = v);
    final ok = await _writePatch({
      'memory': {'enabled': v},
    }, toggleKey: 'memory');
    if (!mounted) return;
    if (!ok) {
      setState(() => _memoryEnabled = prev);
      return;
    }
    ScaffoldMessenger.of(context).showSnackBar(
      SnackBar(content: Text(v ? '记忆已开启（下一 Turn 生效）' : '记忆已关闭（下一 Turn 生效）')),
    );
  }

  Future<void> _toggleMcp(String name, bool v) async {
    final key = 'mcp:$name';
    if (_pendingToggles.contains(key)) return;
    final idx = _mcpServers.indexWhere((s) => s.id == name);
    if (idx < 0) return;
    final prev = _mcpServers[idx].enabled;
    setState(() {
      _pendingToggles.add(key);
      _mcpServers[idx] = _mcpServers[idx].copyWith(enabled: v);
    });
    // Live effect first, persistence second: on persist failure the live
    // flip is reverted too so the two never disagree.
    try {
      await widget.client.request('mcp/setEnabled', {
        'server': name,
        'enabled': v,
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _pendingToggles.remove(key);
        final cur = _mcpServers.indexWhere((s) => s.id == name);
        if (cur >= 0) {
          _mcpServers[cur] = _mcpServers[cur].copyWith(enabled: prev);
        }
      });
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('切换失败：$e')));
      return;
    }
    final ok = await _writePatch({
      'mcp': {
        'servers': {
          name: {'enabled': v},
        },
      },
    }, toggleKey: key);
    if (!mounted) return;
    if (!ok) {
      try {
        await widget.client.request('mcp/setEnabled', {
          'server': name,
          'enabled': prev,
        });
      } catch (_) {}
      if (mounted) {
        setState(() {
          final cur = _mcpServers.indexWhere((s) => s.id == name);
          if (cur >= 0) {
            _mcpServers[cur] = _mcpServers[cur].copyWith(enabled: prev);
          }
        });
      }
      return;
    }
    await _load(silent: true);
  }

  Future<void> _openMcpEditor({
    McpServerConfig? existing,
    McpPreset? preset,
  }) async {
    final saved = await showDialog<bool>(
      context: context,
      builder: (_) => Dialog(
        insetPadding: const EdgeInsets.all(16),
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(16)),
        child: McpEditorDialog(
          client: widget.client,
          existing: existing,
          preset: preset,
          takenIds: _mcpServers.map((s) => s.id).toSet(),
        ),
      ),
    );
    if (saved == true && mounted) {
      await _load();
    }
  }

  Future<void> _confirmDeleteMcp(McpServerConfig s) async {
    final yes = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text('删除 MCP 服务器 ${s.id}？'),
        content: const Text('将从配置中移除该 MCP 服务器并断开连接。'),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(ctx).pop(false),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.of(ctx).pop(true),
            child: const Text('删除'),
          ),
        ],
      ),
    );
    if (yes != true || !mounted) return;
    setState(() => _saving = true);
    try {
      await widget.client.request('mcp/delete', {'server': s.id});
      if (!mounted) return;
      await _load();
    } catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('删除失败：$e')));
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  Future<void> _testMcp(String id) async {
    setState(() => _saving = true);
    try {
      final res = await widget.client.request('mcp/test', {'server': id});
      if (!mounted) return;
      final ok = res['ok'] == true;
      final tools = res['tools'] ?? 0;
      final ms = res['latency_ms'] ?? 0;
      final err = res['error']?.toString() ?? '';
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(
          content: Text(
            ok
                ? '$id 连接成功（$tools 个工具，${ms}ms）'
                : '$id 连接失败：$err',
          ),
        ),
      );
      await _load();
    } catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('测试失败：$e')));
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  Future<void> _openMcpInspector(McpServerConfig s) async {
    await showDialog<void>(
      context: context,
      builder: (_) => Dialog(
        insetPadding: const EdgeInsets.all(16),
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(16)),
        child: McpInspectorDialog(client: widget.client, server: s),
      ),
    );
  }

  Future<void> _openSkillEditor({
    SkillItem? existing,
    SkillPreset? preset,
  }) async {
    final saved = await showDialog<bool>(
      context: context,
      builder: (_) => Dialog(
        insetPadding: const EdgeInsets.all(16),
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(16)),
        child: SkillEditorDialog(
          client: widget.client,
          existing: existing,
          preset: preset,
        ),
      ),
    );
    if (saved == true && mounted) {
      await _load();
    }
  }

  Future<void> _openSkillViewer(SkillItem sk) async {
    await showDialog<void>(
      context: context,
      builder: (_) => Dialog(
        insetPadding: const EdgeInsets.all(16),
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(16)),
        child: SkillViewerDialog(client: widget.client, skill: sk),
      ),
    );
  }

  Future<void> _confirmDeleteSkill(SkillItem sk) async {
    final yes = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text('删除 Skill「${sk.name}」？'),
        content: Text('将删除 ${sk.path} 目录下的 SKILL.md，此操作不可撤销。'),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(ctx).pop(false),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.of(ctx).pop(true),
            child: const Text('删除'),
          ),
        ],
      ),
    );
    if (yes != true || !mounted) return;
    setState(() => _saving = true);
    try {
      await widget.client.request('skill/delete', {
        'name': sk.name,
        'scope': sk.scope,
      });
      if (!mounted) return;
      await _load();
    } catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('删除失败：$e')));
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  Future<void> _toggleSkill(String name, bool enabled) async {
    final key = 'skill:$name';
    if (_pendingToggles.contains(key)) return;
    final idx = _skills.indexWhere((s) => s.name == name);
    if (idx < 0) return;
    final prev = _skills[idx].enabled;
    setState(() {
      _pendingToggles.add(key);
      _skills[idx] = _skills[idx].copyWith(enabled: enabled);
    });
    try {
      await widget.client.request('skill/setEnabled', {
        'name': name,
        'enabled': enabled,
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        final cur = _skills.indexWhere((s) => s.name == name);
        if (cur >= 0) {
          _skills[cur] = _skills[cur].copyWith(enabled: prev);
        }
      });
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('切换失败：$e')));
    } finally {
      if (mounted) setState(() => _pendingToggles.remove(key));
    }
  }

  Future<void> _reloadSkills() async {
    setState(() => _saving = true);
    try {
      await widget.client.request('skill/reload', {});
      if (!mounted) return;
      await _load();
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text('已重新扫描，发现 ${_skills.length} 个 Skill')),
      );
    } catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('重新扫描失败：$e')));
    } finally {
      if (mounted) setState(() => _saving = false);
    }
  }

  Future<void> _toggleSkillHotReload(bool v) async {
    if (_pendingToggles.contains('skill:hot_reload')) return;
    final prev = _skillHotReload;
    setState(() => _skillHotReload = v);
    final ok = await _writePatch({
      'skills': {'hot_reload': v},
    }, toggleKey: 'skill:hot_reload');
    if (!ok && mounted) setState(() => _skillHotReload = prev);
  }

  Future<void> _setSkillMaxCatalog(int v) async {
    final prev = _skillMaxCatalog;
    setState(() => _skillMaxCatalog = v);
    final ok = await _writePatch({
      'skills': {'max_catalog_entries': v},
    });
    if (!ok && mounted) setState(() => _skillMaxCatalog = prev);
  }

  Future<void> _addExtraSkillRoot() async {
    final ctrl = TextEditingController();
    final path = await showDialog<String>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: const Text('添加 Skill 扫描目录'),
        content: TextField(
          controller: ctrl,
          decoration: const InputDecoration(
            labelText: '目录路径（绝对路径或相对工作区路径）',
            hintText: '~/.pi/agent/skills 或 .opencode/skills',
            border: OutlineInputBorder(),
          ),
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.of(ctx).pop(),
            child: const Text('取消'),
          ),
          FilledButton(
            onPressed: () => Navigator.of(ctx).pop(ctrl.text.trim()),
            child: const Text('添加'),
          ),
        ],
      ),
    );
    ctrl.dispose();
    if (path == null || path.isEmpty || !mounted) return;
    if (_skillExtraRoots.contains(path)) return;
    final next = [..._skillExtraRoots, path];
    setState(() => _skillExtraRoots = next);
    await _writePatch({
      'skills': {'extra_roots': next},
    });
    await _load();
  }

  Future<void> _removeExtraSkillRoot(String path) async {
    final next = _skillExtraRoots.where((e) => e != path).toList();
    setState(() => _skillExtraRoots = next);
    await _writePatch({
      'skills': {'extra_roots': next},
    });
    await _load();
  }

  Future<void> _openProviderEditor({
    ProviderConfig? existing,
    ProviderPreset? preset,
  }) async {
    final saved = await showDialog<bool>(
      context: context,
      builder: (_) => Dialog(
        insetPadding: const EdgeInsets.all(16),
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(16)),
        child: ConstrainedBox(
          constraints: const BoxConstraints(maxWidth: 880, maxHeight: 720),
          child: ProviderEditorDialog(
            client: widget.client,
            existing: existing,
            preset: preset,
            takenIds: _providerConfigs.keys.toSet(),
          ),
        ),
      ),
    );
    if (saved == true) await _load();
  }

  Future<void> _confirmDeleteProvider(ProviderConfig cfg) async {
    final ok = await showDialog<bool>(
      context: context,
      builder: (ctx) => AlertDialog(
        title: Text('删除 ${cfg.effectiveDisplay}？'),
        content: const Text(
          '将从服务端配置中移除该提供商并热重载，此操作不可撤销。引用它的 profiles.default 会回退到服务端默认。',
        ),
        actions: [
          TextButton(
            onPressed: () => Navigator.pop(ctx, false),
            child: const Text('取消'),
          ),
          FilledButton(
            style: FilledButton.styleFrom(
              backgroundColor: Theme.of(ctx).colorScheme.error,
            ),
            onPressed: () => Navigator.pop(ctx, true),
            child: const Text('删除'),
          ),
        ],
      ),
    );
    if (ok != true) return;
    setState(() => _saving = true);
    try {
      await deleteProvider(widget.client, cfg.id);
      if (!mounted) return;
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('已删除 ${cfg.id}（已实时生效）')));
      await _load();
    } catch (e) {
      if (!mounted) return;
      setState(() => _saving = false);
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('删除失败：$e')));
    }
  }

  Future<void> _testProviderRow(ProviderConfig cfg) async {
    if (cfg.models.isEmpty) {
      ScaffoldMessenger.of(context)
          .showSnackBar(const SnackBar(content: Text('该提供商没有配置模型')));
      return;
    }
    try {
      final res = await testProvider(
        widget.client,
        cfg.id,
        cfg.models.first.id,
      );
      if (!mounted) return;
      final family = res['family']?.toString() ?? '';
      ScaffoldMessenger.of(context).showSnackBar(
        SnackBar(content: Text(family.isEmpty ? '连接成功' : '连接成功（$family）')),
      );
    } catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('连接失败：$e')));
    }
  }

  void _goSection(int i) {
    setState(() => _navIndex = i);
    if (_scroll.hasClients) {
      _scroll.jumpTo(0);
    }
  }

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final wide = MediaQuery.sizeOf(context).width >= 760;
    return Scaffold(
      backgroundColor: Theme.of(context).scaffoldBackgroundColor,
      appBar: wide ? null : AppBar(title: const Text('设置')),
      body: AnimatedSwitcher(
        duration: const Duration(milliseconds: 200),
        child: _loading
            ? const Center(
                key: ValueKey('settings-loading'),
                child: SizedBox(
                  width: 22,
                  height: 22,
                  child: CircularProgressIndicator(strokeWidth: 2),
                ),
              )
            : wide
            ? Row(
                key: const ValueKey('settings-wide'),
                children: [
                  _buildNav(scheme),
                  const VerticalDivider(width: 1),
                  Expanded(child: _buildContent(scheme)),
                ],
              )
            : KeyedSubtree(
                key: const ValueKey('settings-narrow'),
                child: _buildContent(scheme),
              ),
      ),
    );
  }

  Widget _buildNav(ColorScheme scheme) {
    final q = _navQuery.trim().toLowerCase();
    final items = <int>[];
    for (var i = 0; i < _navSections.length; i++) {
      if (q.isEmpty || _navSections[i].label.toLowerCase().contains(q)) {
        items.add(i);
      }
    }
    return SizedBox(
      width: 248,
      child: Material(
        color: NekomataColors.sidebar,
        child: SafeArea(
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Padding(
                padding: const EdgeInsets.fromLTRB(6, 12, 16, 4),
                child: Row(
                  children: [
                    IconButton(
                      icon: const Icon(Icons.arrow_back, size: 20),
                      tooltip: '返回',
                      onPressed: () => Navigator.of(context).maybePop(),
                    ),
                    const SizedBox(width: 2),
                    const Text(
                      '设置',
                      style: TextStyle(
                        fontSize: 20,
                        fontWeight: FontWeight.w700,
                        color: NekomataColors.textPrimary,
                      ),
                    ),
                  ],
                ),
              ),
              Padding(
                padding: const EdgeInsets.fromLTRB(12, 8, 12, 6),
                child: TextField(
                  style: const TextStyle(fontSize: 13),
                  decoration: InputDecoration(
                    hintText: '搜索',
                    hintStyle: const TextStyle(
                      fontSize: 13,
                      color: NekomataColors.textHint,
                    ),
                    prefixIcon: const Icon(
                      Icons.search,
                      size: 18,
                      color: NekomataColors.textHint,
                    ),
                    border: OutlineInputBorder(
                      borderRadius: BorderRadius.circular(8),
                      borderSide: const BorderSide(
                        color: NekomataColors.border,
                      ),
                    ),
                    enabledBorder: OutlineInputBorder(
                      borderRadius: BorderRadius.circular(8),
                      borderSide: const BorderSide(
                        color: NekomataColors.border,
                      ),
                    ),
                    isDense: true,
                    filled: true,
                    fillColor: NekomataColors.canvas,
                  ),
                  onChanged: (v) => setState(() => _navQuery = v),
                ),
              ),
              const SizedBox(height: 4),
              Expanded(
                child: ListView(
                  padding: const EdgeInsets.symmetric(horizontal: 8),
                  children: [
                    for (final i in items)
                      Padding(
                        padding: const EdgeInsets.symmetric(vertical: 1),
                        child: InkWell(
                          onTap: () => _goSection(i),
                          borderRadius: BorderRadius.circular(8),
                          hoverColor: NekomataColors.sidebarHover,
                          child: AnimatedContainer(
                            duration: const Duration(milliseconds: 140),
                            curve: Curves.easeOutCubic,
                            padding: const EdgeInsets.symmetric(
                              horizontal: 10,
                              vertical: 8,
                            ),
                            decoration: BoxDecoration(
                              color: i == _navIndex
                                  ? NekomataColors.sidebarSelected
                                  : Colors.transparent,
                              borderRadius: BorderRadius.circular(8),
                            ),
                            child: Row(
                              children: [
                                Icon(
                                  _navSections[i].icon,
                                  size: 18,
                                  color: i == _navIndex
                                      ? NekomataColors.textPrimary
                                      : NekomataColors.textSecondary,
                                ),
                                const SizedBox(width: 10),
                                Text(
                                  _navSections[i].label,
                                  style: TextStyle(
                                    fontSize: 13.5,
                                    fontWeight: i == _navIndex
                                        ? FontWeight.w600
                                        : FontWeight.w400,
                                    color: i == _navIndex
                                        ? NekomataColors.textPrimary
                                        : NekomataColors.textSecondary,
                                  ),
                                ),
                              ],
                            ),
                          ),
                        ),
                      ),
                  ],
                ),
              ),
            ],
          ),
        ),
      ),
    );
  }

  Widget _buildNarrowTabs(ColorScheme scheme) {
    return SingleChildScrollView(
      scrollDirection: Axis.horizontal,
      padding: const EdgeInsets.fromLTRB(16, 8, 16, 4),
      child: Row(
        children: [
          for (var i = 0; i < _navSections.length; i++)
            Padding(
              padding: const EdgeInsets.only(right: 8),
              child: ChoiceChip(
                avatar: Icon(_navSections[i].icon, size: 16),
                label: Text(_navSections[i].label),
                selected: i == _navIndex,
                onSelected: (_) => _goSection(i),
              ),
            ),
        ],
      ),
    );
  }

  Widget _buildContent(ColorScheme scheme) {
    final wide = MediaQuery.sizeOf(context).width >= 760;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        if (!wide) _buildNarrowTabs(scheme),
        Expanded(
          child: Center(
            child: ConstrainedBox(
              constraints: const BoxConstraints(maxWidth: 880),
              child: ListView(
                controller: _scroll,
                padding: const EdgeInsets.all(24),
                children: [
                  if (wide)
                    Padding(
                      padding: const EdgeInsets.only(bottom: 12),
                      child: Text(
                        _navSections[_navIndex].label,
                        style: const TextStyle(
                          fontSize: 28,
                          fontWeight: FontWeight.w700,
                        ),
                      ),
                    ),
                  if (_error != null)
                    Padding(
                      padding: const EdgeInsets.only(bottom: 12),
                      child: Text(_error!, style: TextStyle(color: scheme.error)),
                    ),
                  _buildActiveSection(scheme),
                ],
              ),
            ),
          ),
        ),
      ],
    );
  }

  Widget _buildActiveSection(ColorScheme scheme) {
    switch (_navIndex) {
      case 0:
        return _buildGeneralSection(scheme);
      case 1:
        return _buildProvidersSection(scheme);
      case 2:
        return _buildMcpSection(scheme);
      case 3:
        return _buildSkillSection(scheme);
      case 4:
      default:
        return _buildFeaturesSection(scheme);
    }
  }

  Widget _buildGeneralSection(ColorScheme scheme) {
    return _sectionAnchor(
      0,
      '权限',
      _codexCard(
        children: [
          SwitchListTile(
            key: const ValueKey('switch-perm-default'),
            title: const Text('默认权限'),
            subtitle: const Text(
              '默认允许读写工作区文件，shell 等高风险操作仍需逐次审批（ask / auto-edit）。',
            ),
            value: _mode == 'auto-edit',
            onChanged: _pendingToggles.contains('perm') ? null : _toggleDefault,
          ),
          const _CardDivider(),
          SwitchListTile(
            key: const ValueKey('switch-perm-yolo'),
            title: const Text('完整访问权限'),
            subtitle: const Text(
              '开启后无需批准即可执行任何操作（含网络命令），有数据丢失与泄露风险（yolo，仅审计留痕）。',
            ),
            value: _mode == 'yolo',
            onChanged: _pendingToggles.contains('perm') ? null : _toggleFullAccess,
          ),
          Padding(
            padding: const EdgeInsets.fromLTRB(16, 0, 16, 12),
            child: Align(
              alignment: Alignment.centerLeft,
              child: Text(
                '当前生效：permissions.mode = $_mode',
                style: Theme.of(context).textTheme.bodySmall
                    ?.copyWith(color: scheme.outline),
              ),
            ),
          ),
        ],
      ),
    );
  }

  Widget _buildProvidersSection(ColorScheme scheme) {
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        _sectionAnchor(
          1,
          '提供商',
          _codexCard(
            children: [
              _cardHeader(
                count: _providerConfigs.length,
                onAdd: _saving ? null : () => _openProviderEditor(),
                addLabel: '添加提供商',
              ),
              if (_providerConfigs.isEmpty)
                const ListTile(
                  leading: Icon(Icons.memory_outlined),
                  title: Text('暂无可用 Provider'),
                  subtitle: Text('点击右上角添加，或从下方热门提供商一键连接'),
                )
              else
                for (final cfg in _sortedConfigs())
                  ListTile(
                    leading: const Icon(Icons.memory_outlined),
                    title: Text(cfg.effectiveDisplay),
                    subtitle: Text(
                      '${cfg.baseUrl.isEmpty ? '未设置地址' : cfg.baseUrl} · ${cfg.models.length} 个模型',
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                    ),
                    trailing: Row(
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        IconButton(
                          icon: const Icon(Icons.bolt_outlined, size: 20),
                          tooltip: '测试连接',
                          onPressed: _saving
                              ? null
                              : () => _testProviderRow(cfg),
                        ),
                        IconButton(
                          icon: const Icon(Icons.edit_outlined, size: 20),
                          tooltip: '编辑',
                          onPressed: _saving
                              ? null
                              : () => _openProviderEditor(existing: cfg),
                        ),
                        IconButton(
                          icon: const Icon(Icons.delete_outline, size: 20),
                          tooltip: '删除',
                          onPressed: _saving
                              ? null
                              : () => _confirmDeleteProvider(cfg),
                        ),
                      ],
                    ),
                  ),
              const Padding(
                padding: EdgeInsets.fromLTRB(16, 0, 16, 12),
                child: Text(
                  '保存 / 删除后 Core 实时热重载，无需重启；API Key 经加密通道写入服务端并落盘。',
                ),
              ),
            ],
          ),
        ),
        Padding(
          padding: const EdgeInsets.only(bottom: 16),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                children: [
                  Text(
                    '全部提供商（${opencodeProviderPresets.length}）',
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                  const Spacer(),
                  SizedBox(
                    width: 220,
                    child: TextField(
                      decoration: InputDecoration(
                        hintText: '搜索提供商...',
                        prefixIcon: const Icon(Icons.search, size: 18),
                        isDense: true,
                        border: OutlineInputBorder(
                          borderRadius: BorderRadius.circular(8),
                        ),
                      ),
                      onChanged: (v) => setState(() => _presetQuery = v),
                    ),
                  ),
                ],
              ),
              const SizedBox(height: 8),
              Builder(
                builder: (context) {
                  final pq = _presetQuery.trim().toLowerCase();
                  final filtered = opencodeProviderPresets.where((p) {
                    if (pq.isEmpty) return true;
                    return p.id.toLowerCase().contains(pq) ||
                        p.name.toLowerCase().contains(pq) ||
                        p.description.toLowerCase().contains(pq);
                  }).toList();
                  if (filtered.isEmpty) {
                    return _codexCard(
                      children: const [
                        ListTile(
                          title: Text('未找到匹配的提供商'),
                          subtitle: Text('可点击右上角「添加提供商」自定义配置'),
                        ),
                      ],
                    );
                  }
                  return _codexCard(
                    children: [
                      for (var i = 0; i < filtered.length; i++) ...[
                        if (i > 0) const _CardDivider(),
                        Builder(
                          builder: (context) {
                            final preset = filtered[i];
                            final connected = _providerConfigs[preset.id];
                            return ListTile(
                              leading: Icon(
                                connected != null
                                    ? Icons.check_circle_outline
                                    : Icons.add_circle_outline,
                                color: connected != null
                                    ? scheme.primary
                                    : null,
                              ),
                              title: Row(
                                children: [
                                  Flexible(
                                    child: Text(
                                      preset.name,
                                      overflow: TextOverflow.ellipsis,
                                    ),
                                  ),
                                  if (preset.popular) ...[
                                    const SizedBox(width: 8),
                                    Container(
                                      padding: const EdgeInsets.symmetric(
                                        horizontal: 6,
                                        vertical: 1,
                                      ),
                                      decoration: BoxDecoration(
                                        color: scheme.secondaryContainer,
                                        borderRadius: BorderRadius.circular(4),
                                      ),
                                      child: Text(
                                        '热门',
                                        style: TextStyle(
                                          fontSize: 11,
                                          color: scheme.onSecondaryContainer,
                                        ),
                                      ),
                                    ),
                                  ],
                                ],
                              ),
                              subtitle: Text(preset.description),
                              trailing: connected != null
                                  ? OutlinedButton(
                                      onPressed: _saving
                                          ? null
                                          : () => _openProviderEditor(
                                              existing: connected,
                                            ),
                                      child: const Text('已连接 · 编辑'),
                                    )
                                  : FilledButton.tonal(
                                      onPressed: _saving
                                          ? null
                                          : () => _openProviderEditor(
                                              preset: preset,
                                            ),
                                      child: const Text('连接'),
                                    ),
                            );
                          },
                        ),
                      ],
                    ],
                  );
                },
              ),
            ],
          ),
        ),
      ],
    );
  }

  Color _mcpStatusColor(String status, bool enabled, ColorScheme scheme) {
    if (!enabled || status == 'disabled') return scheme.outline;
    switch (status) {
      case 'ready':
        return Colors.green;
      case 'starting':
        return Colors.amber;
      case 'auth_required':
        return Colors.orange;
      case 'failed':
        return scheme.error;
      default:
        return scheme.outline;
    }
  }

  Widget _badgeChip(String text, Color bg, Color fg) {
    return Container(
      padding: const EdgeInsets.symmetric(horizontal: 6, vertical: 1),
      decoration: BoxDecoration(
        color: bg,
        borderRadius: BorderRadius.circular(4),
      ),
      child: Text(text, style: TextStyle(fontSize: 11, color: fg)),
    );
  }

  Widget _buildMcpSection(ColorScheme scheme) {
    final taken = _mcpServers.map((e) => e.id).toSet();
    final mq = _mcpPresetQuery.trim().toLowerCase();
    final filteredPresets = mcpPresets.where((p) {
      if (mq.isEmpty) return true;
      return p.id.toLowerCase().contains(mq) ||
          p.name.toLowerCase().contains(mq) ||
          p.description.toLowerCase().contains(mq);
    }).toList();

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        _sectionAnchor(
          2,
          'MCP 服务器',
          _codexCard(
            children: [
              _cardHeader(
                count: _mcpServers.length,
                onAdd: _saving ? null : () => _openMcpEditor(),
                addLabel: '添加 MCP',
              ),
              if (_mcpServers.isEmpty)
                const ListTile(
                  leading: Icon(Icons.extension_outlined),
                  title: Text('暂无已配置 MCP 服务器'),
                  subtitle: Text('点击右上角「添加 MCP」，或从下方常用 MCP 一键配置'),
                )
              else
                for (var i = 0; i < _mcpServers.length; i++) ...[
                  if (i > 0) const _CardDivider(),
                  Builder(
                    builder: (context) {
                      final s = _mcpServers[i];
                      final dotColor = _mcpStatusColor(s.status, s.enabled, scheme);
                      final endpoint = s.transport == 'http'
                          ? s.url
                          : '${s.command} ${s.args.join(' ')}'.trim();
                      final counts = '${s.toolCount} 工具 · ${s.resourceCount} 资源 · ${s.promptCount} 提示词';
                      return ListTile(
                        leading: Tooltip(
                          message: s.status.isEmpty ? (s.enabled ? 'enabled' : 'disabled') : s.status,
                          child: Icon(Icons.circle, size: 12, color: dotColor),
                        ),
                        title: Wrap(
                          spacing: 6,
                          runSpacing: 4,
                          crossAxisAlignment: WrapCrossAlignment.center,
                          children: [
                            Text(s.id, style: const TextStyle(fontWeight: FontWeight.w600)),
                            _badgeChip(
                              s.transport.toUpperCase(),
                              scheme.secondaryContainer,
                              scheme.onSecondaryContainer,
                            ),
                            if (s.scope == 'project')
                              _badgeChip(
                                'project',
                                scheme.tertiaryContainer,
                                scheme.onTertiaryContainer,
                              ),
                            if (s.auth == 'oauth')
                              _badgeChip(
                                'OAuth',
                                scheme.primaryContainer,
                                scheme.onPrimaryContainer,
                              ),
                          ],
                        ),
                        subtitle: Column(
                          crossAxisAlignment: CrossAxisAlignment.start,
                          children: [
                            if (endpoint.isNotEmpty)
                              Text(
                                endpoint,
                                maxLines: 1,
                                overflow: TextOverflow.ellipsis,
                              ),
                            Text(
                              s.error.isNotEmpty ? '错误：${s.error}' : '${s.status.isEmpty ? '未连接' : s.status} · $counts',
                              maxLines: 2,
                              overflow: TextOverflow.ellipsis,
                              style: s.error.isNotEmpty
                                  ? TextStyle(color: scheme.error, fontSize: 12)
                                  : null,
                            ),
                          ],
                        ),
                        trailing: Row(
                          mainAxisSize: MainAxisSize.min,
                          children: [
                            Switch(
                              key: ValueKey('switch-mcp-${s.id}'),
                              value: s.enabled,
                              onChanged: _pendingToggles.contains('mcp:${s.id}')
                                  ? null
                                  : (v) => _toggleMcp(s.id, v),
                            ),
                            IconButton(
                              icon: const Icon(Icons.bolt_outlined, size: 20),
                              tooltip: '测试 / 重连',
                              onPressed: _saving ? null : () => _testMcp(s.id),
                            ),
                            IconButton(
                              icon: const Icon(Icons.manage_search_outlined, size: 20),
                              tooltip: '检查工具/资源/提示词',
                              onPressed: () => _openMcpInspector(s),
                            ),
                            IconButton(
                              icon: const Icon(Icons.edit_outlined, size: 20),
                              tooltip: '编辑',
                              onPressed: _saving ? null : () => _openMcpEditor(existing: s),
                            ),
                            IconButton(
                              icon: const Icon(Icons.delete_outline, size: 20),
                              tooltip: '删除',
                              onPressed: _saving ? null : () => _confirmDeleteMcp(s),
                            ),
                          ],
                        ),
                      );
                    },
                  ),
                ],
              const Padding(
                padding: EdgeInsets.fromLTRB(16, 4, 16, 12),
                child: Text('保存、开关或删除 MCP 后实时热重载，无需重启 Core。'),
              ),
            ],
          ),
        ),
        Padding(
          padding: const EdgeInsets.only(bottom: 16),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                children: [
                  Text(
                    '常用 MCP 预设（${mcpPresets.length}）',
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                  const Spacer(),
                  SizedBox(
                    width: 220,
                    child: TextField(
                      decoration: InputDecoration(
                        hintText: '搜索 MCP 预设...',
                        prefixIcon: const Icon(Icons.search, size: 18),
                        isDense: true,
                        border: OutlineInputBorder(
                          borderRadius: BorderRadius.circular(8),
                        ),
                      ),
                      onChanged: (v) => setState(() => _mcpPresetQuery = v),
                    ),
                  ),
                ],
              ),
              const SizedBox(height: 8),
              _codexCard(
                children: [
                  if (filteredPresets.isEmpty)
                    const ListTile(
                      title: Text('未找到匹配的 MCP 预设'),
                      subtitle: Text('可点击右上角「添加 MCP」自定义配置'),
                    )
                  else
                    for (var i = 0; i < filteredPresets.length; i++) ...[
                      if (i > 0) const _CardDivider(),
                      Builder(
                        builder: (context) {
                          final p = filteredPresets[i];
                          final exists = taken.contains(p.id);
                          return ListTile(
                            leading: Icon(
                              exists ? Icons.check_circle_outline : Icons.add_circle_outline,
                              color: exists ? scheme.primary : null,
                            ),
                            title: Row(
                              children: [
                                Text(p.name),
                                const SizedBox(width: 8),
                                _badgeChip(
                                  p.transport.toUpperCase(),
                                  scheme.secondaryContainer,
                                  scheme.onSecondaryContainer,
                                ),
                              ],
                            ),
                            subtitle: Text(p.description),
                            trailing: exists
                                ? OutlinedButton(
                                    onPressed: _saving
                                        ? null
                                        : () => _openMcpEditor(
                                            existing: _mcpServers.firstWhere((e) => e.id == p.id),
                                          ),
                                    child: const Text('已配置 · 编辑'),
                                  )
                                : FilledButton.tonal(
                                    onPressed: _saving
                                        ? null
                                        : () => _openMcpEditor(preset: p),
                                    child: const Text('添加'),
                                  ),
                          );
                        },
                      ),
                    ],
                ],
              ),
            ],
          ),
        ),
      ],
    );
  }

  Widget _buildSkillSection(ColorScheme scheme) {
    final sq = _skillQuery.trim().toLowerCase();
    final filteredSkills = _skills.where((sk) {
      if (_skillScopeFilter != 'all' && sk.scope != _skillScopeFilter) {
        return false;
      }
      if (sq.isEmpty) return true;
      return sk.name.toLowerCase().contains(sq) ||
          sk.description.toLowerCase().contains(sq) ||
          sk.path.toLowerCase().contains(sq);
    }).toList();

    final pq = _skillPresetQuery.trim().toLowerCase();
    final filteredPresets = skillPresets.where((p) {
      if (pq.isEmpty) return true;
      return p.name.toLowerCase().contains(pq) ||
          p.title.toLowerCase().contains(pq) ||
          p.description.toLowerCase().contains(pq);
    }).toList();

    final existingNames = _skills.map((e) => e.name).toSet();

    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      children: [
        _sectionAnchor(
          3,
          'Skill 引擎与扫描目录',
          _codexCard(
            children: [
              SwitchListTile(
                key: const ValueKey('switch-skill-hot-reload'),
                title: const Text('热加载 Skill 目录'),
                subtitle: const Text('监听 SKILL.md 变化并在下一 Turn 自动刷新目录'),
                value: _skillHotReload,
                onChanged: _pendingToggles.contains('skill:hot_reload')
                    ? null
                    : _toggleSkillHotReload,
              ),
              const _CardDivider(),
              ListTile(
                title: const Text('目录注入上限 (max_catalog_entries)'),
                subtitle: const Text('超出上限时优先保留项目级 Skill（Plan 10）'),
                trailing: DropdownButton<int>(
                  value: [16, 32, 64, 128].contains(_skillMaxCatalog) ? _skillMaxCatalog : 32,
                  items: const [
                    DropdownMenuItem(value: 16, child: Text('16')),
                    DropdownMenuItem(value: 32, child: Text('32')),
                    DropdownMenuItem(value: 64, child: Text('64')),
                    DropdownMenuItem(value: 128, child: Text('128')),
                  ],
                  onChanged: _saving ? null : (v) => v != null ? _setSkillMaxCatalog(v) : null,
                ),
              ),
              const _CardDivider(),
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 12, 12, 8),
                child: Row(
                  children: [
                    Expanded(
                      child: Column(
                        crossAxisAlignment: CrossAxisAlignment.start,
                        children: [
                          const Text('额外扫描目录 (extra_roots)'),
                          Text(
                            '默认已扫描 ~/.nekomata/skills、~/.agents/skills、.nekomata/skills、skills、.agents/skills',
                            style: Theme.of(context).textTheme.bodySmall,
                          ),
                        ],
                      ),
                    ),
                    TextButton.icon(
                      onPressed: _saving ? null : _addExtraSkillRoot,
                      icon: const Icon(Icons.add, size: 18),
                      label: const Text('添加目录'),
                    ),
                    TextButton.icon(
                      onPressed: _saving ? null : _reloadSkills,
                      icon: const Icon(Icons.refresh, size: 18),
                      label: const Text('重新扫描'),
                    ),
                  ],
                ),
              ),
              if (_skillExtraRoots.isNotEmpty)
                Padding(
                  padding: const EdgeInsets.fromLTRB(16, 0, 16, 12),
                  child: Wrap(
                    spacing: 8,
                    runSpacing: 6,
                    children: [
                      for (final r in _skillExtraRoots)
                        InputChip(
                          label: Text(r),
                          onDeleted: _saving ? null : () => _removeExtraSkillRoot(r),
                        ),
                    ],
                  ),
                ),
            ],
          ),
        ),
        Padding(
          padding: const EdgeInsets.only(bottom: 16),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                children: [
                  Text(
                    '已发现 Skills（${filteredSkills.length}）',
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                  const Spacer(),
                  SizedBox(
                    width: 200,
                    child: TextField(
                      decoration: InputDecoration(
                        hintText: '搜索 Skill...',
                        prefixIcon: const Icon(Icons.search, size: 18),
                        isDense: true,
                        border: OutlineInputBorder(
                          borderRadius: BorderRadius.circular(8),
                        ),
                      ),
                      onChanged: (v) => setState(() => _skillQuery = v),
                    ),
                  ),
                ],
              ),
              const SizedBox(height: 8),
              Wrap(
                spacing: 8,
                children: [
                  for (final s in ['all', 'global', 'project', 'extra'])
                    ChoiceChip(
                      label: Text(s == 'all' ? '全部' : s),
                      selected: _skillScopeFilter == s,
                      onSelected: (_) => setState(() => _skillScopeFilter = s),
                    ),
                ],
              ),
              const SizedBox(height: 8),
              _codexCard(
                children: [
                  _cardHeader(
                    count: filteredSkills.length,
                    onAdd: _saving ? null : () => _openSkillEditor(),
                    addLabel: '新建 Skill',
                  ),
                  if (filteredSkills.isEmpty)
                    const ListTile(
                      leading: Icon(Icons.auto_awesome_outlined),
                      title: Text('暂无匹配的 Skill'),
                      subtitle: Text('点击右上角「新建 Skill」或从下方模板快速创建'),
                    )
                  else
                    for (var i = 0; i < filteredSkills.length; i++) ...[
                      if (i > 0) const _CardDivider(),
                      Builder(
                        builder: (context) {
                          final sk = filteredSkills[i];
                          final editable = sk.scope == 'global' || sk.scope == 'project';
                          return ListTile(
                            leading: Icon(
                              sk.broken
                                  ? Icons.error_outline
                                  : Icons.auto_awesome_outlined,
                              color: sk.broken ? scheme.error : null,
                            ),
                            title: Wrap(
                              spacing: 6,
                              runSpacing: 4,
                              crossAxisAlignment: WrapCrossAlignment.center,
                              children: [
                                Text(sk.name, style: const TextStyle(fontWeight: FontWeight.w600)),
                                _badgeChip(
                                  sk.scope,
                                  scheme.secondaryContainer,
                                  scheme.onSecondaryContainer,
                                ),
                                if (sk.disableModelInvocation)
                                  _badgeChip(
                                    '仅手动',
                                    scheme.tertiaryContainer,
                                    scheme.onTertiaryContainer,
                                  ),
                                if (sk.broken)
                                  _badgeChip(
                                    '损坏',
                                    scheme.errorContainer,
                                    scheme.onErrorContainer,
                                  ),
                              ],
                            ),
                            subtitle: Column(
                              crossAxisAlignment: CrossAxisAlignment.start,
                              children: [
                                if (sk.description.isNotEmpty)
                                  Text(
                                    sk.description,
                                    maxLines: 2,
                                    overflow: TextOverflow.ellipsis,
                                  ),
                                Text(
                                  sk.warnings.isNotEmpty
                                      ? '警告：${sk.warnings.join('; ')}'
                                      : sk.path,
                                  maxLines: 1,
                                  overflow: TextOverflow.ellipsis,
                                  style: Theme.of(context).textTheme.bodySmall,
                                ),
                              ],
                            ),
                            trailing: Row(
                              mainAxisSize: MainAxisSize.min,
                              children: [
                                Switch(
                                  key: ValueKey('switch-skill-${sk.name}'),
                                  value: sk.enabled,
                                  onChanged:
                                      _pendingToggles.contains('skill:${sk.name}')
                                          ? null
                                          : (v) => _toggleSkill(sk.name, v),
                                ),
                                IconButton(
                                  icon: const Icon(Icons.visibility_outlined, size: 20),
                                  tooltip: '查看 SKILL.md',
                                  onPressed: () => _openSkillViewer(sk),
                                ),
                                if (editable)
                                  IconButton(
                                    icon: const Icon(Icons.edit_outlined, size: 20),
                                    tooltip: '编辑',
                                    onPressed: _saving
                                        ? null
                                        : () => _openSkillEditor(existing: sk),
                                  ),
                                if (editable)
                                  IconButton(
                                    icon: const Icon(Icons.delete_outline, size: 20),
                                    tooltip: '删除',
                                    onPressed: _saving
                                        ? null
                                        : () => _confirmDeleteSkill(sk),
                                  ),
                              ],
                            ),
                          );
                        },
                      ),
                    ],
                ],
              ),
            ],
          ),
        ),
        Padding(
          padding: const EdgeInsets.only(bottom: 16),
          child: Column(
            crossAxisAlignment: CrossAxisAlignment.stretch,
            children: [
              Row(
                children: [
                  Text(
                    'Skill 模板预设（pi / OpenCode 规范）',
                    style: Theme.of(context).textTheme.titleMedium,
                  ),
                  const Spacer(),
                  SizedBox(
                    width: 200,
                    child: TextField(
                      decoration: InputDecoration(
                        hintText: '搜索模板...',
                        prefixIcon: const Icon(Icons.search, size: 18),
                        isDense: true,
                        border: OutlineInputBorder(
                          borderRadius: BorderRadius.circular(8),
                        ),
                      ),
                      onChanged: (v) => setState(() => _skillPresetQuery = v),
                    ),
                  ),
                ],
              ),
              const SizedBox(height: 8),
              _codexCard(
                children: [
                  for (var i = 0; i < filteredPresets.length; i++) ...[
                    if (i > 0) const _CardDivider(),
                    Builder(
                      builder: (context) {
                        final p = filteredPresets[i];
                        final exists = existingNames.contains(p.name);
                        return ListTile(
                          leading: Icon(
                            exists ? Icons.check_circle_outline : Icons.add_circle_outline,
                            color: exists ? scheme.primary : null,
                          ),
                          title: Text('${p.title} (${p.name})'),
                          subtitle: Text(p.description),
                          trailing: exists
                              ? OutlinedButton(
                                  onPressed: _saving
                                      ? null
                                      : () => _openSkillEditor(
                                          existing: _skills.firstWhere((e) => e.name == p.name),
                                        ),
                                  child: const Text('已存在 · 编辑'),
                                )
                              : FilledButton.tonal(
                                  onPressed: _saving
                                      ? null
                                      : () => _openSkillEditor(preset: p),
                                  child: const Text('创建'),
                                ),
                        );
                      },
                    ),
                  ],
                ],
              ),
            ],
          ),
        ),
      ],
    );
  }

  Widget _buildFeaturesSection(ColorScheme scheme) {
    return _sectionAnchor(
      4,
      '功能开关',
      _codexCard(
        children: [
          SwitchListTile(
            key: const ValueKey('switch-memory'),
            title: const Text('记忆'),
            subtitle: const Text('关闭后不再读写记忆（下一 Turn 生效）。'),
            value: _memoryEnabled,
            onChanged: _pendingToggles.contains('memory') ? null : _toggleMemory,
          ),
          const _CardDivider(),
          if (_mcpServers.isEmpty)
            const ListTile(
              leading: Icon(Icons.extension_outlined),
              title: Text('暂无 MCP 服务器'),
              subtitle: Text('可在左侧「MCP」页添加并管理 MCP 服务器'),
            )
          else
            for (final s in _mcpServers)
              SwitchListTile(
                key: ValueKey('switch-feature-mcp-${s.id}'),
                title: Text(s.id),
                subtitle: Text(
                  s.status.isEmpty ? 'MCP 工具服务' : '状态：${s.status}',
                ),
                value: s.enabled,
                onChanged: _pendingToggles.contains('mcp:${s.id}')
                    ? null
                    : (v) => _toggleMcp(s.id, v),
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
    );
  }

  List<ProviderConfig> _sortedConfigs() {
    final list = _providerConfigs.values.toList()
      ..sort((a, b) => a.id.compareTo(b.id));
    return list;
  }

  Widget _sectionAnchor(int index, String title, Widget card) {
    return KeyedSubtree(
      key: _sectionKeys[index],
      child: Padding(
        padding: const EdgeInsets.only(bottom: 16),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            Padding(
              padding: const EdgeInsets.only(bottom: 8),
              child: Text(
                title,
                style: Theme.of(context).textTheme.titleMedium,
              ),
            ),
            card,
          ],
        ),
      ),
    );
  }

  Widget _codexCard({required List<Widget> children}) {
    return Card(
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        children: children,
      ),
    );
  }

  Widget _cardHeader({
    required int count,
    required VoidCallback? onAdd,
    required String addLabel,
  }) {
    return Padding(
      padding: const EdgeInsets.fromLTRB(16, 12, 8, 4),
      child: Row(
        children: [
          Text('共 $count 个', style: Theme.of(context).textTheme.bodySmall),
          const Spacer(),
          TextButton.icon(
            onPressed: onAdd,
            icon: const Icon(Icons.add, size: 18),
            label: Text(addLabel),
          ),
        ],
      ),
    );
  }
}

class _CardDivider extends StatelessWidget {
  const _CardDivider();
  @override
  Widget build(BuildContext context) {
    return const Divider(height: 1, indent: 16, endIndent: 16);
  }
}

/// Provider create/edit dialog (screenshots 3–4 functionality, Codex styling).
class ProviderEditorDialog extends StatefulWidget {
  const ProviderEditorDialog({
    super.key,
    required this.client,
    this.existing,
    this.preset,
    this.takenIds = const {},
  });

  final NmpClientBase client;
  final ProviderConfig? existing;
  final ProviderPreset? preset;
  final Set<String> takenIds;

  @override
  State<ProviderEditorDialog> createState() => _ProviderEditorDialogState();
}

class _EditableModel {
  _EditableModel({
    String display = '',
    String id = '',
    String context = '',
    this.level = '',
  }) {
    this.display.text = display;
    this.id.text = id;
    this.context.text = context;
  }
  final display = TextEditingController();
  final id = TextEditingController();
  final context = TextEditingController();
  String level = '';

  void dispose() {
    display.dispose();
    id.dispose();
    context.dispose();
  }
}

class _ProviderEditorDialogState extends State<ProviderEditorDialog> {
  bool get isNew => widget.existing == null;
  final _scroll = ScrollController();
  late final TextEditingController _id;
  late final TextEditingController _display;
  late final TextEditingController _remark;
  late final TextEditingController _homepage;
  late final TextEditingController _apiKey;
  late final TextEditingController _baseUrl;
  late final TextEditingController _userAgent;
  late final TextEditingController _headersJson;
  late final TextEditingController _bodyJson;
  bool _showKey = false;
  String _apiType = 'openai-responses';
  bool _fullUrl = false;
  bool _unsafeOverride = false;
  String _authHeader = 'Authorization';
  String _authScheme = 'Bearer';
  List<_EditableModel> _models = [];
  bool _advancedOpen = false;
  bool _busy = false;
  String? _error;
  String? _fetchNote;

  @override
  void initState() {
    super.initState();
    final e = widget.existing;
    final p = widget.preset;
    _id = TextEditingController(text: e?.id ?? p?.id ?? '');
    _display = TextEditingController(text: e?.displayName ?? p?.name ?? '');
    _remark = TextEditingController(text: e?.remark ?? '');
    _homepage = TextEditingController(text: e?.homepage ?? p?.homepage ?? '');
    _apiKey = TextEditingController();
    _baseUrl = TextEditingController(text: e?.baseUrl ?? p?.baseUrl ?? '');
    _userAgent = TextEditingController(text: e?.userAgent ?? '');
    _headersJson = TextEditingController(
      text: e == null || e.headers.isEmpty
          ? ''
          : const JsonEncoder.withIndent('  ').convert(e.headers),
    );
    _bodyJson = TextEditingController(
      text: e == null || e.bodyMerge.isEmpty
          ? ''
          : const JsonEncoder.withIndent('  ').convert(e.bodyMerge),
    );
    if (e != null) {
      _apiType = e.apiType.isEmpty ? 'openai-responses' : e.apiType;
      _fullUrl = e.fullUrl;
      _unsafeOverride = e.unsafeOverride;
      _authHeader = e.authHeader;
      _authScheme = e.authScheme;
      _models = e.models
          .map(
            (m) => _EditableModel(
              display: m.displayName == m.id ? '' : m.displayName,
              id: m.id,
              context: m.context > 0 ? m.context.toString() : '',
              level: m.reasoningLevel,
            ),
          )
          .toList();
    } else if (p != null) {
      _apiType = p.apiType;
      _unsafeOverride = p.unsafeOverride;
      _authHeader = p.authHeader;
      _authScheme = p.authScheme;
      _models = p.models.map((id) => _EditableModel(id: id)).toList();
    }
    if (_models.isEmpty) _models = [_EditableModel()];
  }

  @override
  void dispose() {
    _scroll.dispose();
    _id.dispose();
    _display.dispose();
    _remark.dispose();
    _homepage.dispose();
    _apiKey.dispose();
    _baseUrl.dispose();
    _userAgent.dispose();
    _headersJson.dispose();
    _bodyJson.dispose();
    for (final m in _models) {
      m.dispose();
    }
    super.dispose();
  }

  /// Shows a form error and scrolls it into view (it renders above the fold).
  void _fail(String msg) {
    setState(() => _error = msg);
    if (_scroll.hasClients) _scroll.jumpTo(0);
  }

  Future<void> _openHomepage() async {
    final url = _homepage.text.trim();
    if (url.isEmpty) return;
    final uri = Uri.tryParse(url);
    if (uri == null || !uri.hasScheme) return;
    try {
      await launchUrl(uri, mode: LaunchMode.externalApplication);
    } catch (_) {}
  }

  Future<void> _fetchModels() async {
    final base = _baseUrl.text.trim();
    final key = _apiKey.text;
    final errBase = validateBaseUrl(base);
    if (errBase != null) {
      setState(() => _fetchNote = null);
      _fail(errBase);
      return;
    }
    setState(() {
      _busy = true;
      _error = null;
      _fetchNote = null;
    });
    try {
      final ids = await fetchUpstreamModels(
        widget.client,
        providerId: isNew ? null : _id.text.trim(),
        baseUrl: base,
        apiKey: key,
        apiType: _apiType,
        allowPrivateNetwork: _unsafeOverride,
      );
      if (!mounted) return;
      if (ids.isEmpty) {
        setState(() => _fetchNote = '上游返回 0 个模型，请手动添加');
      } else {
        final have = _models.map((m) => m.id.text.trim()).toSet();
        var added = 0;
        for (final id in ids) {
          if (have.contains(id)) continue;
          _models.add(_EditableModel(id: id));
          added++;
        }
        // Drop the placeholder empty row once real models arrive.
        _models.removeWhere(
          (m) => m.id.text.trim().isEmpty && m.display.text.trim().isEmpty,
        );
        if (_models.isEmpty) _models = [_EditableModel()];
        setState(() => _fetchNote = '获取到 ${ids.length} 个模型，新增 $added 个');
      }
    } catch (e) {
      if (!mounted) return;
      _fail('获取模型列表失败：$e');
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Future<void> _checkSpeed() async {
    final base = _baseUrl.text.trim();
    final errBase = validateBaseUrl(base);
    if (errBase != null) {
      _fail(errBase);
      return;
    }
    setState(() {
      _busy = true;
      _error = null;
      _fetchNote = null;
    });
    final sw = Stopwatch()..start();
    try {
      final ids = await fetchUpstreamModels(
        widget.client,
        baseUrl: base,
        apiKey: _apiKey.text,
        apiType: _apiType,
        allowPrivateNetwork: _unsafeOverride,
      );
      sw.stop();
      if (!mounted) return;
      setState(
        () =>
            _fetchNote = '连通正常（${ids.length} 个模型，${sw.elapsedMilliseconds}ms）',
      );
    } catch (e) {
      if (!mounted) return;
      _fail('连接失败：$e');
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  Map<String, String> _parseHeaders() {
    final t = _headersJson.text.trim();
    if (t.isEmpty) return {};
    final v = jsonDecode(t);
    if (v is! Map) throw const FormatException('Header 覆盖须为 JSON 对象');
    final out = <String, String>{};
    for (final e in v.entries) {
      if (e.value is! String) throw const FormatException('Header 值须为字符串');
      out[e.key.toString()] = e.value as String;
    }
    return out;
  }

  Map<String, dynamic> _parseBody() {
    final t = _bodyJson.text.trim();
    if (t.isEmpty) return {};
    final v = jsonDecode(t);
    if (v is! Map) throw const FormatException('Body 覆盖须为 JSON 对象');
    return v.cast<String, dynamic>();
  }

  Future<void> _save() async {
    final id = _id.text.trim();
    final idErr = validateProviderId(id);
    if (idErr != null) {
      _fail(idErr);
      return;
    }
    if (isNew && widget.takenIds.contains(id)) {
      _fail('名称已存在，请换一个');
      return;
    }
    final baseErr = validateBaseUrl(_baseUrl.text);
    if (baseErr != null) {
      _fail(baseErr);
      return;
    }
    if (isNew && (widget.preset == null || widget.preset!.requiresKey)) {
      final keyErr = validateApiKey(_apiKey.text);
      if (keyErr != null) {
        _fail(keyErr);
        return;
      }
    }
    final rows = _models.where((m) => m.id.text.trim().isNotEmpty).toList();
    if (rows.isEmpty) {
      _fail('请至少添加一个模型（手动添加或获取模型列表）');
      return;
    }
    final seen = <String>{};
    for (final m in rows) {
      if (!seen.add(m.id.text.trim())) {
        _fail('模型 ${m.id.text.trim()} 重复');
        return;
      }
      final ctx = m.context.text.trim();
      if (ctx.isNotEmpty && (int.tryParse(ctx) == null || int.parse(ctx) < 0)) {
        _fail('模型 ${m.id.text.trim()} 的上下文窗口须为非负整数');
        return;
      }
    }
    late final Map<String, String> headers;
    late final Map<String, dynamic> body;
    try {
      headers = _parseHeaders();
      body = _parseBody();
    } catch (e) {
      _fail(e.toString());
      return;
    }
    final cfg = ProviderConfig(
      id: id,
      displayName: _display.text.trim(),
      remark: _remark.text.trim(),
      homepage: _homepage.text.trim(),
      apiType: _apiType,
      baseUrl: _baseUrl.text.trim(),
      fullUrl: _fullUrl,
      userAgent: _userAgent.text.trim(),
      secretRef: 'secret://$id',
      authHeader: _authHeader,
      authScheme: _authScheme,
      headers: headers,
      bodyMerge: body,
      unsafeOverride: _unsafeOverride,
      models: rows
          .map(
            (m) => ProviderModel(
              id: m.id.text.trim(),
              displayName: m.display.text.trim().isEmpty
                  ? m.id.text.trim()
                  : m.display.text.trim(),
              context: m.context.text.trim().isEmpty
                  ? 0
                  : int.parse(m.context.text.trim()),
              reasoningLevel: m.level,
              reasoning: m.level.isEmpty ? null : true,
            ),
          )
          .toList(),
    );
    setState(() {
      _busy = true;
      _error = null;
    });
    try {
      await saveProvider(widget.client, cfg, apiKey: _apiKey.text);
      if (!mounted) return;
      Navigator.pop(context, true);
      ScaffoldMessenger.of(context)
          .showSnackBar(SnackBar(content: Text('已保存 $id（Core 已热重载，无需重启）')));
    } catch (e) {
      if (!mounted) return;
      _fail('保存失败：$e');
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Scaffold(
      backgroundColor: Colors.white,
      appBar: AppBar(
        title: Text(
          isNew ? '添加提供商' : '编辑 ${widget.existing!.effectiveDisplay}',
        ),
        leading: IconButton(
          icon: const Icon(Icons.close),
          onPressed: _busy ? null : () => Navigator.pop(context, false),
        ),
      ),
      body: ListView(
        controller: _scroll,
        padding: const EdgeInsets.fromLTRB(24, 8, 24, 16),
        children: [
          if (_error != null)
            Padding(
              padding: const EdgeInsets.only(bottom: 8),
              child: Text(_error!, style: TextStyle(color: scheme.error)),
            ),
          Row(
            crossAxisAlignment: CrossAxisAlignment.start,
            children: [
              Expanded(
                child: TextField(
                  key: const ValueKey('provider-id'),
                  controller: _id,
                  enabled: isNew && !_busy,
                  decoration: const InputDecoration(
                    labelText: '名称*',
                    border: OutlineInputBorder(),
                  ),
                ),
              ),
              const SizedBox(width: 16),
              Expanded(
                child: TextField(
                  controller: _display,
                  enabled: !_busy,
                  decoration: const InputDecoration(
                    labelText: '备注',
                    hintText: '例如：公司专用账号',
                    border: OutlineInputBorder(),
                  ),
                ),
              ),
            ],
          ),
          const SizedBox(height: 12),
          TextField(
            controller: _homepage,
            enabled: !_busy,
            decoration: const InputDecoration(
              labelText: '官网链接',
              hintText: 'https://',
              border: OutlineInputBorder(),
            ),
          ),
          const SizedBox(height: 12),
          Row(
            children: [
              const Text(
                'API Key*',
                style: TextStyle(fontWeight: FontWeight.w600),
              ),
              const Spacer(),
              TextButton(
                onPressed: _homepage.text.trim().isEmpty ? null : _openHomepage,
                child: const Text('获取 API Key ↗'),
              ),
            ],
          ),
          TextField(
            key: const ValueKey('provider-api-key'),
            controller: _apiKey,
            enabled: !_busy,
            obscureText: !_showKey,
            decoration: InputDecoration(
              hintText: isNew ? 'sk-...' : '留空表示不更换已有 Key',
              border: const OutlineInputBorder(),
              suffixIcon: IconButton(
                icon: Icon(
                  _showKey
                      ? Icons.visibility_off_outlined
                      : Icons.visibility_outlined,
                ),
                onPressed: () => setState(() => _showKey = !_showKey),
              ),
            ),
          ),
          const SizedBox(height: 4),
          const Text('修改后实时生效，无需重启；Key 经加密通道写入服务端并落盘（0600）。'),
          const SizedBox(height: 12),
          Row(
            children: [
              const Text(
                'API 请求地址*',
                style: TextStyle(fontWeight: FontWeight.w600),
              ),
              const Spacer(),
              TextButton.icon(
                onPressed: _busy ? null : _checkSpeed,
                icon: const Icon(Icons.bolt_outlined, size: 16),
                label: const Text('管理与测速'),
              ),
            ],
          ),
          TextField(
            key: const ValueKey('provider-base-url'),
            controller: _baseUrl,
            enabled: !_busy,
            decoration: const InputDecoration(
              hintText: 'https://api.deepseek.com/v1',
              border: OutlineInputBorder(),
            ),
          ),
          const SizedBox(height: 12),
          Row(
            children: [
              const Text('模型列表', style: TextStyle(fontWeight: FontWeight.w600)),
              const Spacer(),
              OutlinedButton.icon(
                onPressed: _busy ? null : _fetchModels,
                icon: const Icon(Icons.download_outlined, size: 18),
                label: const Text('获取模型列表'),
              ),
              const SizedBox(width: 8),
              OutlinedButton.icon(
                onPressed: _busy
                    ? null
                    : () => setState(() => _models.add(_EditableModel())),
                icon: const Icon(Icons.add, size: 18),
                label: const Text('手动添加'),
              ),
            ],
          ),
          if (_fetchNote != null)
            Padding(
              padding: const EdgeInsets.only(top: 4),
              child: Text(_fetchNote!, style: TextStyle(color: scheme.outline)),
            ),
          const SizedBox(height: 8),
          SingleChildScrollView(
            scrollDirection: Axis.horizontal,
            child: ConstrainedBox(
              constraints: const BoxConstraints(minWidth: 640),
              child: Container(
                decoration: BoxDecoration(
                  border: Border.all(color: const Color(0xFFE8E8E6)),
                  borderRadius: BorderRadius.circular(8),
                ),
                child: Column(
                  children: [
                    Container(
                      padding: const EdgeInsets.symmetric(
                        horizontal: 12,
                        vertical: 8,
                      ),
                      decoration: const BoxDecoration(
                        color: Color(0xFFF7F7F5),
                        borderRadius: BorderRadius.vertical(
                          top: Radius.circular(8),
                        ),
                      ),
                      child: const Row(
                        children: [
                          SizedBox(width: 150, child: Text('菜单显示名')),
                          SizedBox(width: 150, child: Text('实际请求模型')),
                          SizedBox(width: 110, child: Text('上下文窗口')),
                          SizedBox(width: 170, child: Text('思考等级')),
                          SizedBox(width: 40),
                        ],
                      ),
                    ),
                    for (var i = 0; i < _models.length; i++)
                      Padding(
                        padding: const EdgeInsets.symmetric(
                          horizontal: 8,
                          vertical: 4,
                        ),
                        child: Row(
                          children: [
                            SizedBox(
                              width: 150,
                              child: TextField(
                                key: ValueKey('provider-model-display-$i'),
                                controller: _models[i].display,
                                enabled: !_busy,
                                decoration: const InputDecoration(
                                  hintText: 'GLM 5.3',
                                  border: OutlineInputBorder(),
                                  isDense: true,
                                ),
                              ),
                            ),
                            const SizedBox(width: 8),
                            SizedBox(
                              width: 150,
                              child: TextField(
                                key: ValueKey('provider-model-id-$i'),
                                controller: _models[i].id,
                                enabled: !_busy,
                                decoration: const InputDecoration(
                                  hintText: 'glm-5.3',
                                  border: OutlineInputBorder(),
                                  isDense: true,
                                ),
                              ),
                            ),
                            const SizedBox(width: 8),
                            SizedBox(
                              width: 110,
                              child: TextField(
                                key: ValueKey('provider-model-context-$i'),
                                controller: _models[i].context,
                                enabled: !_busy,
                                keyboardType: TextInputType.number,
                                decoration: const InputDecoration(
                                  hintText: '1000000',
                                  border: OutlineInputBorder(),
                                  isDense: true,
                                ),
                              ),
                            ),
                            const SizedBox(width: 8),
                            SizedBox(
                              width: 170,
                              child: DropdownButtonFormField<String>(
                                initialValue: _models[i].level,
                                isExpanded: true,
                                decoration: const InputDecoration(
                                  border: OutlineInputBorder(),
                                  isDense: true,
                                ),
                                items: [
                                  for (final o in reasoningLevelOptions)
                                    DropdownMenuItem(
                                      value: o['value'],
                                      child: Text(o['label']!),
                                    ),
                                ],
                                onChanged: _busy
                                    ? null
                                    : (v) => setState(
                                        () => _models[i].level = v ?? '',
                                      ),
                              ),
                            ),
                            IconButton(
                              icon: const Icon(Icons.delete_outline, size: 20),
                              tooltip: '删除模型',
                              onPressed: _busy
                                  ? null
                                  : () => setState(() {
                                      _models[i].dispose();
                                      _models.removeAt(i);
                                      if (_models.isEmpty) {
                                        _models = [_EditableModel()];
                                      }
                                    }),
                            ),
                          ],
                        ),
                      ),
                  ],
                ),
              ),
            ),
          ),
          const SizedBox(height: 8),
          InkWell(
            onTap: _busy
                ? null
                : () => setState(() => _advancedOpen = !_advancedOpen),
            child: Padding(
              padding: const EdgeInsets.symmetric(vertical: 8),
              child: Row(
                children: [
                  Icon(
                    _advancedOpen ? Icons.expand_more : Icons.chevron_right,
                    size: 20,
                  ),
                  const Text(
                    '高级选项',
                    style: TextStyle(fontWeight: FontWeight.w600),
                  ),
                ],
              ),
            ),
          ),
          if (_advancedOpen) ...[
            const Text('上游格式'),
            const SizedBox(height: 4),
            DropdownButtonFormField<String>(
              initialValue: _apiType,
              decoration: const InputDecoration(border: OutlineInputBorder()),
              items: [
                for (final o in apiTypeOptions)
                  DropdownMenuItem(value: o['value'], child: Text(o['label']!)),
              ],
              onChanged: _busy
                  ? null
                  : (v) => setState(() => _apiType = v ?? 'openai-chat'),
            ),
            const SizedBox(height: 8),
            SwitchListTile(
              title: const Text('完整 URL'),
              subtitle: const Text(
                '开启后直接 POST 到上方地址，不再拼接 /chat/completions 等路径',
              ),
              value: _fullUrl,
              onChanged: _busy ? null : (v) => setState(() => _fullUrl = v),
              contentPadding: EdgeInsets.zero,
            ),
            SwitchListTile(
              contentPadding: EdgeInsets.zero,
              title: const Text('允许内网 / 代理 Fake-IP 地址'),
              subtitle: const Text('开启后关闭 SSRF 拦截，支持局域网服务或 Clash/TUN Fake-IP 代理'),
              value: _unsafeOverride,
              onChanged: _busy ? null : (v) => setState(() => _unsafeOverride = v),
            ),
            const SizedBox(height: 4),
            const Text('自定义 User-Agent'),
            const SizedBox(height: 4),
            Row(
              children: [
                Expanded(
                  child: TextField(
                    controller: _userAgent,
                    enabled: !_busy,
                    decoration: const InputDecoration(
                      hintText: 'Mozilla/5.0 ...',
                      border: OutlineInputBorder(),
                    ),
                  ),
                ),
                const SizedBox(width: 8),
                DropdownButton<String>(
                  value: 'preset',
                  items: const [
                    DropdownMenuItem(value: 'preset', child: Text('预设')),
                    DropdownMenuItem(value: 'default', child: Text('默认')),
                    DropdownMenuItem(value: 'codex', child: Text('Codex')),
                  ],
                  onChanged: _busy
                      ? null
                      : (v) {
                          if (v == 'default') {
                            _userAgent.text = 'nekomata-flutter/1.0';
                          } else if (v == 'codex') {
                            _userAgent.text = 'codex-cli';
                          }
                        },
                ),
              ],
            ),
            const SizedBox(height: 8),
            const Text('以下两项仅在路由、聚合模式下生效。'),
            const SizedBox(height: 4),
            const Text('本地代理请求覆盖'),
            const SizedBox(height: 4),
            const Text('Header 覆盖'),
            const SizedBox(height: 4),
            TextField(
              controller: _headersJson,
              enabled: !_busy,
              minLines: 3,
              maxLines: 6,
              decoration: const InputDecoration(
                hintText: '{\n  "X-Provider": "cc-switch"\n}',
                border: OutlineInputBorder(),
                alignLabelWithHint: true,
              ),
              style: const TextStyle(fontFamily: 'monospace', fontSize: 12),
            ),
            const SizedBox(height: 8),
            const Text('Body 覆盖'),
            const SizedBox(height: 4),
            TextField(
              controller: _bodyJson,
              enabled: !_busy,
              minLines: 3,
              maxLines: 6,
              decoration: const InputDecoration(
                hintText: '{\n  "temperature": 0.2\n}',
                border: OutlineInputBorder(),
                alignLabelWithHint: true,
              ),
              style: const TextStyle(fontFamily: 'monospace', fontSize: 12),
            ),
          ],
          const SizedBox(height: 16),
          Row(
            mainAxisAlignment: MainAxisAlignment.end,
            children: [
              TextButton(
                onPressed: _busy ? null : () => Navigator.pop(context, false),
                child: const Text('取消'),
              ),
              const SizedBox(width: 8),
              FilledButton.icon(
                onPressed: _busy ? null : _save,
                icon: _busy
                    ? const SizedBox(
                        width: 16,
                        height: 16,
                        child: CircularProgressIndicator(strokeWidth: 2),
                      )
                    : const Icon(Icons.save_outlined, size: 18),
                label: Text(_busy ? '保存中…' : '保存'),
              ),
            ],
          ),
        ],
      ),
    );
  }
}
