// Skill configuration models, pi/OpenCode-style templates, editor, and
// SKILL.md viewer dialogs for SettingsPage.
library;

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import 'nmp_client.dart';

final RegExp skillNameRe = RegExp(r'^[a-z0-9][a-z0-9-]{0,63}$');

String? validateSkillName(String v) {
  if (v.isEmpty) return '请填写 Skill 名称';
  if (!skillNameRe.hasMatch(v) || v.contains('--')) {
    return '仅允许小写字母、数字与单个连字符（如 code-review）';
  }
  return null;
}

class SkillItem {
  SkillItem({
    required this.name,
    required this.scope,
    required this.path,
    required this.description,
    required this.enabled,
    this.disableModelInvocation = false,
    List<String>? allowedTools,
    this.license = '',
    this.compatibility = '',
    this.broken = false,
    List<String>? warnings,
  }) : allowedTools = allowedTools ?? [],
       warnings = warnings ?? [];

  String name;
  String scope;
  String path;
  String description;
  bool enabled;
  bool disableModelInvocation;
  List<String> allowedTools;
  String license;
  String compatibility;
  bool broken;
  List<String> warnings;

  factory SkillItem.fromJson(Map<String, dynamic> m) {
    List<String> strList(dynamic raw) {
      if (raw is! List) return [];
      return raw.map((e) => e.toString()).where((s) => s.isNotEmpty).toList();
    }

    return SkillItem(
      name: m['name']?.toString() ?? '',
      scope: m['scope']?.toString() ?? 'global',
      path: m['path']?.toString() ?? '',
      description: m['description']?.toString() ?? '',
      enabled: m['enabled'] as bool? ?? true,
      disableModelInvocation: m['disable_model_invocation'] as bool? ?? false,
      allowedTools: strList(m['allowed_tools']),
      license: m['license']?.toString() ?? '',
      compatibility: m['compatibility']?.toString() ?? '',
      broken: m['broken'] as bool? ?? false,
      warnings: strList(m['warnings']),
    );
  }

  SkillItem copyWith({bool? enabled}) => SkillItem(
    name: name,
    scope: scope,
    path: path,
    description: description,
    enabled: enabled ?? this.enabled,
    disableModelInvocation: disableModelInvocation,
    allowedTools: allowedTools,
    license: license,
    compatibility: compatibility,
    broken: broken,
    warnings: warnings,
  );
}

class SkillPreset {
  const SkillPreset({
    required this.name,
    required this.title,
    required this.description,
    required this.body,
    this.allowedTools = const [],
    this.disableModelInvocation = false,
  });

  final String name;
  final String title;
  final String description;
  final String body;
  final List<String> allowedTools;
  final bool disableModelInvocation;
}

const List<SkillPreset> skillPresets = [
  SkillPreset(
    name: 'code-review',
    title: 'Code Review',
    description: '审查代码变更、边界条件、安全隐患与测试覆盖',
    allowedTools: ['read', 'grep', 'glob'],
    body: '''# Code Review Workflow

1. Inspect changed files and understand the goal of the change.
2. Check correctness, edge cases, concurrency, and error handling.
3. Verify no secrets, injection risks, or unintended side effects are introduced.
4. Report findings grouped by severity (Blocker / Major / Minor).
''',
  ),
  SkillPreset(
    name: 'git-commit',
    title: 'Git Commit',
    description: '分析暂存区变更并生成符合 Conventional Commits 的提交说明',
    allowedTools: ['shell', 'read'],
    disableModelInvocation: true,
    body: '''# Conventional Commit Helper

1. Run `git diff --staged` (and `git status`) to inspect staged changes.
2. Summarize the primary intent using `<type>(<scope>): <subject>`.
3. Confirm with the user before running `git commit`.
''',
  ),
  SkillPreset(
    name: 'bug-hunt',
    title: 'Bug Hunt',
    description: '系统化定位报错根因、最小复现并验证修复',
    allowedTools: ['read', 'grep', 'glob', 'shell'],
    body: '''# Bug Investigation

1. Reproduce the failure or trace the exact error message in the codebase.
2. Form a hypothesis and inspect callers/state transitions around the fault.
3. Implement the minimal fix and add a regression test.
4. Re-run the relevant test suite to confirm green.
''',
  ),
  SkillPreset(
    name: 'test-writer',
    title: 'Test Writer',
    description: '为指定模块编写单元测试与边界用例',
    allowedTools: ['read', 'grep', 'write', 'edit', 'shell'],
    body: '''# Test Authoring

1. Read the target implementation and existing test conventions in the repo.
2. Cover happy paths, error paths, and boundary inputs.
3. Run the test suite and ensure zero flaky assertions.
''',
  ),
];

/// Extracts the markdown body after YAML frontmatter if present.
String stripSkillFrontmatter(String raw) {
  final norm = raw.replaceAll('\r\n', '\n');
  if (!norm.startsWith('---')) return raw;
  final end = norm.indexOf('\n---', 3);
  if (end < 0) return raw;
  return norm.substring(end + 4).replaceFirst(RegExp(r'^\n+'), '');
}

class SkillEditorDialog extends StatefulWidget {
  const SkillEditorDialog({
    super.key,
    required this.client,
    this.existing,
    this.preset,
    this.initialBody = '',
  });

  final NmpClientBase client;
  final SkillItem? existing;
  final SkillPreset? preset;
  final String initialBody;

  @override
  State<SkillEditorDialog> createState() => _SkillEditorDialogState();
}

class _SkillEditorDialogState extends State<SkillEditorDialog> {
  final _formKey = GlobalKey<FormState>();
  late final TextEditingController _nameCtrl;
  late final TextEditingController _descCtrl;
  late final TextEditingController _allowedCtrl;
  late final TextEditingController _licenseCtrl;
  late final TextEditingController _bodyCtrl;
  late String _scope;
  late bool _disableModelInvocation;
  bool _busy = false;
  bool _loadingBody = false;
  String? _error;

  bool get _isNew => widget.existing == null;

  @override
  void initState() {
    super.initState();
    _nameCtrl = TextEditingController(
      text: widget.existing?.name ?? widget.preset?.name ?? '',
    );
    _descCtrl = TextEditingController(
      text: widget.existing?.description ?? widget.preset?.description ?? '',
    );
    _allowedCtrl = TextEditingController(
      text: (widget.existing?.allowedTools ?? widget.preset?.allowedTools ?? [])
          .join(', '),
    );
    _licenseCtrl = TextEditingController(text: widget.existing?.license ?? '');
    _bodyCtrl = TextEditingController(
      text: widget.initialBody.isNotEmpty
          ? widget.initialBody
          : (widget.preset?.body ?? '# Instructions\n\nDescribe step-by-step instructions for the agent.\n'),
    );
    _scope = widget.existing?.scope == 'project' ? 'project' : 'global';
    _disableModelInvocation = widget.existing?.disableModelInvocation ??
        widget.preset?.disableModelInvocation ??
        false;
    if (widget.existing != null && widget.initialBody.isEmpty) {
      _loadExistingBody();
    }
  }

  Future<void> _loadExistingBody() async {
    setState(() => _loadingBody = true);
    try {
      final res = await widget.client.request('skill/read', {
        'name': widget.existing!.name,
      });
      if (!mounted) return;
      final content = res['content']?.toString() ?? '';
      if (content.isNotEmpty) {
        _bodyCtrl.text = stripSkillFrontmatter(content);
      }
    } catch (_) {
      // Keep fallback body if read fails.
    } finally {
      if (mounted) setState(() => _loadingBody = false);
    }
  }

  @override
  void dispose() {
    _nameCtrl.dispose();
    _descCtrl.dispose();
    _allowedCtrl.dispose();
    _licenseCtrl.dispose();
    _bodyCtrl.dispose();
    super.dispose();
  }

  Future<void> _save() async {
    if (!(_formKey.currentState?.validate() ?? false)) return;
    setState(() {
      _busy = true;
      _error = null;
    });
    final name = _nameCtrl.text.trim();
    final allowed = _allowedCtrl.text
        .split(',')
        .map((s) => s.trim())
        .where((s) => s.isNotEmpty)
        .toList();
    try {
      await widget.client.request('skill/save', {
        'name': name,
        'scope': _scope,
        'config': {
          'description': _descCtrl.text.trim(),
          'body': _bodyCtrl.text,
          'disable_model_invocation': _disableModelInvocation,
          'allowed_tools': allowed,
          'license': _licenseCtrl.text.trim(),
        },
      });
      if (!mounted) return;
      Navigator.of(context).pop(true);
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _busy = false;
        _error = e.toString();
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    return ConstrainedBox(
      constraints: const BoxConstraints(maxWidth: 640, maxHeight: 720),
      child: Column(
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 16, 12, 8),
            child: Row(
              children: [
                Text(
                  _isNew ? '新建 Skill' : '编辑 Skill · ${widget.existing!.name}',
                  style: Theme.of(context).textTheme.titleLarge,
                ),
                const Spacer(),
                IconButton(
                  icon: const Icon(Icons.close),
                  onPressed: _busy ? null : () => Navigator.of(context).pop(false),
                ),
              ],
            ),
          ),
          const Divider(height: 1),
          Expanded(
            child: Form(
              key: _formKey,
              child: ListView(
                padding: const EdgeInsets.all(20),
                children: [
                  Row(
                    children: [
                      Expanded(
                        flex: 2,
                        child: TextFormField(
                          controller: _nameCtrl,
                          readOnly: !_isNew,
                          decoration: const InputDecoration(
                            labelText: 'Skill 名称 *',
                            hintText: 'code-review',
                            border: OutlineInputBorder(),
                          ),
                          validator: (v) => validateSkillName(v?.trim() ?? ''),
                        ),
                      ),
                      const SizedBox(width: 12),
                      Expanded(
                        child: DropdownButtonFormField<String>(
                          initialValue: _scope,
                          isExpanded: true,
                          decoration: const InputDecoration(
                            labelText: '保存位置',
                            border: OutlineInputBorder(),
                          ),
                          items: const [
                            DropdownMenuItem(value: 'global', child: Text('全局 (Global)')),
                            DropdownMenuItem(value: 'project', child: Text('项目 (Project)')),
                          ],
                          onChanged: !_isNew || _busy
                              ? null
                              : (v) => setState(() => _scope = v ?? 'global'),
                        ),
                      ),
                    ],
                  ),
                  const SizedBox(height: 12),
                  TextFormField(
                    controller: _descCtrl,
                    decoration: const InputDecoration(
                      labelText: '描述 (Description) *',
                      hintText: '说明何时应触发该 Skill（注入模型目录）',
                      border: OutlineInputBorder(),
                    ),
                    validator: (v) => (v?.trim().isEmpty ?? true) ? '请填写描述' : null,
                  ),
                  const SizedBox(height: 12),
                  Row(
                    children: [
                      Expanded(
                        flex: 2,
                        child: TextFormField(
                          controller: _allowedCtrl,
                          decoration: const InputDecoration(
                            labelText: '允许工具 (allowed-tools，逗号分隔)',
                            hintText: 'read, grep, glob',
                            border: OutlineInputBorder(),
                          ),
                        ),
                      ),
                      const SizedBox(width: 12),
                      Expanded(
                        child: TextFormField(
                          controller: _licenseCtrl,
                          decoration: const InputDecoration(
                            labelText: 'License (可选)',
                            hintText: 'MIT',
                            border: OutlineInputBorder(),
                          ),
                        ),
                      ),
                    ],
                  ),
                  const SizedBox(height: 8),
                  SwitchListTile(
                    contentPadding: EdgeInsets.zero,
                    title: const Text('仅手动调用 (disable-model-invocation)'),
                    subtitle: const Text('开启后不自动注入模型目录，参考 pi / OpenCode 规范'),
                    value: _disableModelInvocation,
                    onChanged: _busy
                        ? null
                        : (v) => setState(() => _disableModelInvocation = v),
                  ),
                  const SizedBox(height: 8),
                  if (_loadingBody)
                    const LinearProgressIndicator(),
                  TextFormField(
                    controller: _bodyCtrl,
                    maxLines: 12,
                    style: const TextStyle(fontFamily: 'monospace', fontSize: 13),
                    decoration: const InputDecoration(
                      labelText: 'SKILL.md 正文 (Markdown)',
                      alignLabelWithHint: true,
                      border: OutlineInputBorder(),
                    ),
                  ),
                  if (_error != null) ...[
                    const SizedBox(height: 8),
                    Text(
                      _error!,
                      style: TextStyle(color: Theme.of(context).colorScheme.error),
                    ),
                  ],
                ],
              ),
            ),
          ),
          const Divider(height: 1),
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 12, 20, 16),
            child: Row(
              mainAxisAlignment: MainAxisAlignment.end,
              children: [
                TextButton(
                  onPressed: _busy ? null : () => Navigator.of(context).pop(false),
                  child: const Text('取消'),
                ),
                const SizedBox(width: 8),
                FilledButton(
                  onPressed: _busy ? null : _save,
                  child: _busy
                      ? const SizedBox(
                          width: 16,
                          height: 16,
                          child: CircularProgressIndicator(strokeWidth: 2),
                        )
                      : const Text('保存 Skill'),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}

class SkillViewerDialog extends StatefulWidget {
  const SkillViewerDialog({
    super.key,
    required this.client,
    required this.skill,
  });

  final NmpClientBase client;
  final SkillItem skill;

  @override
  State<SkillViewerDialog> createState() => _SkillViewerDialogState();
}

class _SkillViewerDialogState extends State<SkillViewerDialog> {
  bool _loading = true;
  String _content = '';
  String? _error;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    try {
      final res = await widget.client.request('skill/read', {
        'name': widget.skill.name,
      });
      if (!mounted) return;
      setState(() {
        _content = res['content']?.toString() ?? '';
        _loading = false;
      });
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _error = e.toString();
        _loading = false;
      });
    }
  }

  @override
  Widget build(BuildContext context) {
    return ConstrainedBox(
      constraints: const BoxConstraints(maxWidth: 680, maxHeight: 600),
      child: Column(
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 16, 12, 8),
            child: Row(
              children: [
                Expanded(
                  child: Column(
                    crossAxisAlignment: CrossAxisAlignment.start,
                    children: [
                      Text(
                        widget.skill.name,
                        style: Theme.of(context).textTheme.titleLarge,
                      ),
                      Text(
                        '${widget.skill.scope} · ${widget.skill.path}',
                        style: Theme.of(context).textTheme.bodySmall,
                        overflow: TextOverflow.ellipsis,
                      ),
                    ],
                  ),
                ),
                IconButton(
                  icon: const Icon(Icons.copy),
                  tooltip: '复制 SKILL.md',
                  onPressed: _content.isEmpty
                      ? null
                      : () => Clipboard.setData(ClipboardData(text: _content)),
                ),
                IconButton(
                  icon: const Icon(Icons.close),
                  onPressed: () => Navigator.of(context).pop(),
                ),
              ],
            ),
          ),
          const Divider(height: 1),
          Expanded(
            child: _loading
                ? const Center(child: CircularProgressIndicator())
                : _error != null
                    ? Center(child: Text(_error!))
                    : SingleChildScrollView(
                        padding: const EdgeInsets.all(20),
                        child: Align(
                          alignment: Alignment.topLeft,
                          child: SelectableText(
                            _content,
                            style: const TextStyle(
                              fontFamily: 'monospace',
                              fontSize: 13,
                            ),
                          ),
                        ),
                      ),
          ),
        ],
      ),
    );
  }
}
