// MCP server configuration models, OpenCode-style presets, editor, and live
// inspector dialogs for SettingsPage.
library;

import 'dart:convert';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import 'nmp_client.dart';

final RegExp mcpIdRe = RegExp(r'^[A-Za-z0-9_-]{1,64}$');

String? validateMcpId(String v) {
  if (v.isEmpty) return '请填写名称（即 server id）';
  if (!mcpIdRe.hasMatch(v)) return '仅允许字母、数字、-、_（1~64 位）';
  return null;
}

class McpServerConfig {
  McpServerConfig({
    required this.id,
    this.transport = 'stdio',
    this.command = '',
    List<String>? args,
    this.cwd = '',
    List<String>? env,
    this.url = '',
    Map<String, String>? headers,
    this.approval = 'ask',
    this.auth = 'none',
    this.oauthClientId = '',
    this.oauthAuthUrl = '',
    this.oauthTokenUrl = '',
    this.oauthDeviceUrl = '',
    List<String>? oauthScopes,
    List<String>? toolsAllow,
    List<String>? toolsDeny,
    this.startupTimeout = '',
    this.toolTimeout = '',
    this.scope = 'global',
    this.enabled = true,
    this.status = '',
    this.error = '',
    this.toolCount = 0,
    this.resourceCount = 0,
    this.promptCount = 0,
  }) : args = args ?? [],
       env = env ?? [],
       headers = headers ?? {},
       oauthScopes = oauthScopes ?? [],
       toolsAllow = toolsAllow ?? [],
       toolsDeny = toolsDeny ?? [];

  String id;
  String transport;
  String command;
  List<String> args;
  String cwd;
  List<String> env;
  String url;
  Map<String, String> headers;
  String approval;
  String auth;
  String oauthClientId;
  String oauthAuthUrl;
  String oauthTokenUrl;
  String oauthDeviceUrl;
  List<String> oauthScopes;
  List<String> toolsAllow;
  List<String> toolsDeny;
  String startupTimeout;
  String toolTimeout;
  String scope;
  bool enabled;
  String status;
  String error;
  int toolCount;
  int resourceCount;
  int promptCount;

  factory McpServerConfig.fromMerged(
    String id,
    Map<String, dynamic> cfg,
    Map<String, dynamic>? live,
  ) {
    final oauth = (cfg['oauth'] as Map?)?.cast<String, dynamic>() ?? {};
    final tools = (cfg['tools'] as Map?)?.cast<String, dynamic>() ?? {};
    final hdrs = <String, String>{};
    if (cfg['headers'] is Map) {
      for (final e in (cfg['headers'] as Map).entries) {
        hdrs[e.key.toString()] = e.value?.toString() ?? '';
      }
    }
    List<String> strList(dynamic raw) {
      if (raw is! List) return [];
      return raw.map((e) => e.toString()).where((s) => s.isNotEmpty).toList();
    }

    int asInt(dynamic v) => v is int ? v : int.tryParse(v?.toString() ?? '') ?? 0;

    final cmd = cfg['command']?.toString() ?? live?['command']?.toString() ?? '';
    final u = cfg['url']?.toString() ?? live?['url']?.toString() ?? '';
    var tr = cfg['transport']?.toString() ?? live?['transport']?.toString() ?? '';
    if (tr.isEmpty) tr = u.isNotEmpty && cmd.isEmpty ? 'http' : 'stdio';

    return McpServerConfig(
      id: id,
      transport: tr,
      command: cmd,
      args: strList(cfg['args'] ?? live?['args']),
      cwd: cfg['cwd']?.toString() ?? live?['cwd']?.toString() ?? '',
      env: strList(cfg['env']),
      url: u,
      headers: hdrs,
      approval: cfg['approval']?.toString() ?? live?['approval']?.toString() ?? 'ask',
      auth: cfg['auth']?.toString() ?? live?['auth']?.toString() ?? 'none',
      oauthClientId: oauth['client_id']?.toString() ?? '',
      oauthAuthUrl: oauth['auth_url']?.toString() ?? '',
      oauthTokenUrl: oauth['token_url']?.toString() ?? '',
      oauthDeviceUrl: oauth['device_url']?.toString() ?? '',
      oauthScopes: strList(oauth['scopes']),
      toolsAllow: strList(tools['allow'] ?? live?['tools_allow']),
      toolsDeny: strList(tools['deny'] ?? live?['tools_deny']),
      startupTimeout: cfg['startup_timeout']?.toString() ?? live?['startup_timeout']?.toString() ?? '',
      toolTimeout: cfg['tool_timeout']?.toString() ?? live?['tool_timeout']?.toString() ?? '',
      scope: cfg['scope']?.toString() ?? live?['scope']?.toString() ?? 'global',
      enabled: cfg['enabled'] is bool
          ? cfg['enabled'] as bool
          : (live?['enabled'] as bool? ?? true),
      status: live?['status']?.toString() ?? '',
      error: live?['error']?.toString() ?? '',
      toolCount: asInt(live?['tools']),
      resourceCount: asInt(live?['resources']),
      promptCount: asInt(live?['prompts']),
    );
  }

  Map<String, dynamic> toSaveMap() {
    final m = <String, dynamic>{
      'transport': transport,
      'enabled': enabled,
      'approval': approval,
      'auth': auth,
      'scope': scope,
    };
    if (transport == 'stdio') {
      m['command'] = command.trim();
      if (args.isNotEmpty) m['args'] = args;
      if (cwd.trim().isNotEmpty) m['cwd'] = cwd.trim();
      if (env.isNotEmpty) m['env'] = env;
    } else {
      m['url'] = url.trim();
      if (headers.isNotEmpty) m['headers'] = headers;
    }
    if (startupTimeout.trim().isNotEmpty) {
      m['startup_timeout'] = startupTimeout.trim();
    }
    if (toolTimeout.trim().isNotEmpty) {
      m['tool_timeout'] = toolTimeout.trim();
    }
    if (toolsAllow.isNotEmpty || toolsDeny.isNotEmpty) {
      m['tools'] = {
        if (toolsAllow.isNotEmpty) 'allow': toolsAllow,
        if (toolsDeny.isNotEmpty) 'deny': toolsDeny,
      };
    }
    if (auth == 'oauth') {
      m['oauth'] = {
        if (oauthClientId.trim().isNotEmpty) 'client_id': oauthClientId.trim(),
        if (oauthAuthUrl.trim().isNotEmpty) 'auth_url': oauthAuthUrl.trim(),
        if (oauthTokenUrl.trim().isNotEmpty) 'token_url': oauthTokenUrl.trim(),
        if (oauthDeviceUrl.trim().isNotEmpty) 'device_url': oauthDeviceUrl.trim(),
        if (oauthScopes.isNotEmpty) 'scopes': oauthScopes,
      };
    }
    return m;
  }

  McpServerConfig copyWith({bool? enabled, String? status, String? error}) {
    return McpServerConfig(
      id: id,
      transport: transport,
      command: command,
      args: args,
      cwd: cwd,
      env: env,
      url: url,
      headers: headers,
      approval: approval,
      auth: auth,
      oauthClientId: oauthClientId,
      oauthAuthUrl: oauthAuthUrl,
      oauthTokenUrl: oauthTokenUrl,
      oauthDeviceUrl: oauthDeviceUrl,
      oauthScopes: oauthScopes,
      toolsAllow: toolsAllow,
      toolsDeny: toolsDeny,
      startupTimeout: startupTimeout,
      toolTimeout: toolTimeout,
      scope: scope,
      enabled: enabled ?? this.enabled,
      status: status ?? this.status,
      error: error ?? this.error,
      toolCount: toolCount,
      resourceCount: resourceCount,
      promptCount: promptCount,
    );
  }
}

class McpPreset {
  const McpPreset({
    required this.id,
    required this.name,
    required this.description,
    required this.transport,
    this.command = '',
    this.args = const [],
    this.url = '',
    this.env = const [],
    this.popular = false,
  });

  final String id;
  final String name;
  final String description;
  final String transport;
  final String command;
  final List<String> args;
  final String url;
  final List<String> env;
  final bool popular;

  McpServerConfig toConfig() => McpServerConfig(
    id: id,
    transport: transport,
    command: command,
    args: List<String>.from(args),
    url: url,
    env: List<String>.from(env),
  );
}

const List<McpPreset> mcpPresets = [
  McpPreset(
    id: 'context7',
    name: 'Context7',
    description: '实时拉取最新开源库文档与代码示例（HTTP）',
    transport: 'http',
    url: 'https://mcp.context7.com/mcp',
    popular: true,
  ),
  McpPreset(
    id: 'github',
    name: 'GitHub',
    description: '仓库、Issue、PR 与代码搜索（需 GITHUB_PERSONAL_ACCESS_TOKEN）',
    transport: 'stdio',
    command: 'npx',
    args: ['-y', '@modelcontextprotocol/server-github'],
    env: ['GITHUB_PERSONAL_ACCESS_TOKEN='],
    popular: true,
  ),
  McpPreset(
    id: 'filesystem',
    name: 'Filesystem',
    description: '受控目录读写与文件检索',
    transport: 'stdio',
    command: 'npx',
    args: ['-y', '@modelcontextprotocol/server-filesystem', '.'],
    popular: true,
  ),
  McpPreset(
    id: 'playwright',
    name: 'Playwright',
    description: '浏览器自动化、页面截图与 DOM 交互',
    transport: 'stdio',
    command: 'npx',
    args: ['@playwright/mcp@latest'],
    popular: true,
  ),
  McpPreset(
    id: 'fetch',
    name: 'Fetch',
    description: '抓取网页并转换为适合模型的 Markdown',
    transport: 'stdio',
    command: 'uvx',
    args: ['mcp-server-fetch'],
  ),
  McpPreset(
    id: 'git',
    name: 'Git',
    description: '本地 Git 仓库历史、Diff 与分支只读/操作工具',
    transport: 'stdio',
    command: 'uvx',
    args: ['mcp-server-git'],
  ),
  McpPreset(
    id: 'sequential-thinking',
    name: 'Sequential Thinking',
    description: '结构化多步推理与问题拆解辅助工具',
    transport: 'stdio',
    command: 'npx',
    args: ['-y', '@modelcontextprotocol/server-sequential-thinking'],
  ),
  McpPreset(
    id: 'memory',
    name: 'Knowledge Graph Memory',
    description: '基于本地知识图谱的跨会话实体记忆',
    transport: 'stdio',
    command: 'npx',
    args: ['-y', '@modelcontextprotocol/server-memory'],
  ),
  McpPreset(
    id: 'sqlite',
    name: 'SQLite',
    description: '本地 SQLite 数据库查询与 Schema 检查',
    transport: 'stdio',
    command: 'uvx',
    args: ['mcp-server-sqlite', '--db-path', './data.db'],
  ),
  McpPreset(
    id: 'postgres',
    name: 'PostgreSQL',
    description: '只读 SQL 查询与表结构检查',
    transport: 'stdio',
    command: 'npx',
    args: ['-y', '@modelcontextprotocol/server-postgres', 'postgresql://localhost/mydb'],
  ),
];

class McpEditorDialog extends StatefulWidget {
  const McpEditorDialog({
    super.key,
    required this.client,
    this.existing,
    this.preset,
    required this.takenIds,
  });

  final NmpClientBase client;
  final McpServerConfig? existing;
  final McpPreset? preset;
  final Set<String> takenIds;

  @override
  State<McpEditorDialog> createState() => _McpEditorDialogState();
}

class _McpEditorDialogState extends State<McpEditorDialog> {
  final _formKey = GlobalKey<FormState>();
  late final TextEditingController _idCtrl;
  late final TextEditingController _cmdCtrl;
  late final TextEditingController _argsCtrl;
  late final TextEditingController _cwdCtrl;
  late final TextEditingController _envCtrl;
  late final TextEditingController _urlCtrl;
  late final TextEditingController _headersCtrl;
  late final TextEditingController _allowCtrl;
  late final TextEditingController _denyCtrl;
  late final TextEditingController _startupTimeoutCtrl;
  late final TextEditingController _toolTimeoutCtrl;
  late final TextEditingController _oauthClientIdCtrl;
  late final TextEditingController _oauthAuthUrlCtrl;
  late final TextEditingController _oauthTokenUrlCtrl;
  late final TextEditingController _oauthDeviceUrlCtrl;
  late final TextEditingController _oauthScopesCtrl;

  late String _transport;
  late String _approval;
  late String _auth;
  late String _scope;
  late bool _enabled;
  bool _busy = false;
  String? _error;

  bool get _isNew => widget.existing == null;

  @override
  void initState() {
    super.initState();
    final base = widget.existing ?? widget.preset?.toConfig();
    _idCtrl = TextEditingController(text: base?.id ?? '');
    _transport = base?.transport ?? 'stdio';
    _cmdCtrl = TextEditingController(text: base?.command ?? '');
    _argsCtrl = TextEditingController(text: (base?.args ?? []).join('\n'));
    _cwdCtrl = TextEditingController(text: base?.cwd ?? '');
    _envCtrl = TextEditingController(text: (base?.env ?? []).join('\n'));
    _urlCtrl = TextEditingController(text: base?.url ?? '');
    _headersCtrl = TextEditingController(
      text: (base?.headers ?? {}).entries.map((e) => '${e.key}: ${e.value}').join('\n'),
    );
    _allowCtrl = TextEditingController(text: (base?.toolsAllow ?? []).join(', '));
    _denyCtrl = TextEditingController(text: (base?.toolsDeny ?? []).join(', '));
    _startupTimeoutCtrl = TextEditingController(text: base?.startupTimeout ?? '');
    _toolTimeoutCtrl = TextEditingController(text: base?.toolTimeout ?? '');
    _oauthClientIdCtrl = TextEditingController(text: base?.oauthClientId ?? '');
    _oauthAuthUrlCtrl = TextEditingController(text: base?.oauthAuthUrl ?? '');
    _oauthTokenUrlCtrl = TextEditingController(text: base?.oauthTokenUrl ?? '');
    _oauthDeviceUrlCtrl = TextEditingController(text: base?.oauthDeviceUrl ?? '');
    _oauthScopesCtrl = TextEditingController(text: (base?.oauthScopes ?? []).join(', '));
    _approval = base?.approval ?? 'ask';
    _auth = base?.auth ?? 'none';
    _scope = base?.scope ?? 'global';
    _enabled = base?.enabled ?? true;
  }

  @override
  void dispose() {
    _idCtrl.dispose();
    _cmdCtrl.dispose();
    _argsCtrl.dispose();
    _cwdCtrl.dispose();
    _envCtrl.dispose();
    _urlCtrl.dispose();
    _headersCtrl.dispose();
    _allowCtrl.dispose();
    _denyCtrl.dispose();
    _startupTimeoutCtrl.dispose();
    _toolTimeoutCtrl.dispose();
    _oauthClientIdCtrl.dispose();
    _oauthAuthUrlCtrl.dispose();
    _oauthTokenUrlCtrl.dispose();
    _oauthDeviceUrlCtrl.dispose();
    _oauthScopesCtrl.dispose();
    super.dispose();
  }

  List<String> _lines(String raw) =>
      raw.split('\n').map((s) => s.trim()).where((s) => s.isNotEmpty).toList();

  List<String> _csv(String raw) =>
      raw.split(',').map((s) => s.trim()).where((s) => s.isNotEmpty).toList();

  Map<String, String> _parseHeaders(String raw) {
    final out = <String, String>{};
    for (final line in _lines(raw)) {
      final idx = line.indexOf(':');
      if (idx > 0) {
        out[line.substring(0, idx).trim()] = line.substring(idx + 1).trim();
      }
    }
    return out;
  }

  Future<void> _save() async {
    if (!(_formKey.currentState?.validate() ?? false)) return;
    final id = _idCtrl.text.trim();
    if (_isNew && widget.takenIds.contains(id)) {
      setState(() => _error = '已存在同名 MCP 服务器：$id');
      return;
    }
    setState(() {
      _busy = true;
      _error = null;
    });
    final cfg = McpServerConfig(
      id: id,
      transport: _transport,
      command: _cmdCtrl.text.trim(),
      args: _lines(_argsCtrl.text),
      cwd: _cwdCtrl.text.trim(),
      env: _lines(_envCtrl.text),
      url: _urlCtrl.text.trim(),
      headers: _parseHeaders(_headersCtrl.text),
      approval: _approval,
      auth: _auth,
      oauthClientId: _oauthClientIdCtrl.text.trim(),
      oauthAuthUrl: _oauthAuthUrlCtrl.text.trim(),
      oauthTokenUrl: _oauthTokenUrlCtrl.text.trim(),
      oauthDeviceUrl: _oauthDeviceUrlCtrl.text.trim(),
      oauthScopes: _csv(_oauthScopesCtrl.text),
      toolsAllow: _csv(_allowCtrl.text),
      toolsDeny: _csv(_denyCtrl.text),
      startupTimeout: _startupTimeoutCtrl.text.trim(),
      toolTimeout: _toolTimeoutCtrl.text.trim(),
      scope: _scope,
      enabled: _enabled,
    );
    try {
      await widget.client.request('mcp/save', {
        'server': id,
        'config': cfg.toSaveMap(),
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
      constraints: const BoxConstraints(maxWidth: 620, maxHeight: 740),
      child: Column(
        mainAxisSize: MainAxisSize.min,
        children: [
          Padding(
            padding: const EdgeInsets.fromLTRB(20, 16, 12, 8),
            child: Row(
              children: [
                Text(
                  _isNew ? '添加 MCP 服务器' : '编辑 ${widget.existing!.id}',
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
                  TextFormField(
                    controller: _idCtrl,
                    readOnly: !_isNew,
                    decoration: const InputDecoration(
                      labelText: '服务器 ID *',
                      hintText: '如 context7, github, filesystem',
                      border: OutlineInputBorder(),
                    ),
                    validator: (v) => validateMcpId(v?.trim() ?? ''),
                  ),
                  const SizedBox(height: 12),
                  Row(
                    children: [
                      Expanded(
                        child: DropdownButtonFormField<String>(
                          initialValue: _transport,
                          isExpanded: true,
                          decoration: const InputDecoration(
                            labelText: '传输方式',
                            border: OutlineInputBorder(),
                          ),
                          items: const [
                            DropdownMenuItem(value: 'stdio', child: Text('Stdio（本地子进程）')),
                            DropdownMenuItem(value: 'http', child: Text('HTTP（Streamable HTTP）')),
                          ],
                          onChanged: _busy ? null : (v) => setState(() => _transport = v ?? 'stdio'),
                        ),
                      ),
                      const SizedBox(width: 12),
                      Expanded(
                        child: DropdownButtonFormField<String>(
                          initialValue: _scope,
                          isExpanded: true,
                          decoration: const InputDecoration(
                            labelText: '配置作用域',
                            border: OutlineInputBorder(),
                          ),
                          items: const [
                            DropdownMenuItem(value: 'global', child: Text('全局（Global）')),
                            DropdownMenuItem(value: 'project', child: Text('项目（Project）')),
                          ],
                          onChanged: _busy ? null : (v) => setState(() => _scope = v ?? 'global'),
                        ),
                      ),
                    ],
                  ),
                  const SizedBox(height: 12),
                  if (_transport == 'stdio') ...[
                    TextFormField(
                      controller: _cmdCtrl,
                      decoration: const InputDecoration(
                        labelText: '启动命令 (command) *',
                        hintText: '如 npx, uvx, node, python',
                        border: OutlineInputBorder(),
                      ),
                      validator: (v) => _transport == 'stdio' && (v?.trim().isEmpty ?? true)
                          ? '请填写启动命令'
                          : null,
                    ),
                    const SizedBox(height: 12),
                    TextFormField(
                      controller: _argsCtrl,
                      maxLines: 3,
                      decoration: const InputDecoration(
                        labelText: '命令参数 (每行一个)',
                        hintText: '-y\n@modelcontextprotocol/server-github',
                        border: OutlineInputBorder(),
                      ),
                    ),
                    const SizedBox(height: 12),
                    TextFormField(
                      controller: _cwdCtrl,
                      decoration: const InputDecoration(
                        labelText: '工作目录 (可选)',
                        border: OutlineInputBorder(),
                      ),
                    ),
                    const SizedBox(height: 12),
                    TextFormField(
                      controller: _envCtrl,
                      maxLines: 3,
                      decoration: const InputDecoration(
                        labelText: '环境变量 (KEY=VALUE，每行一条)',
                        hintText: 'GITHUB_PERSONAL_ACCESS_TOKEN=ghp_...',
                        border: OutlineInputBorder(),
                      ),
                    ),
                  ] else ...[
                    TextFormField(
                      controller: _urlCtrl,
                      decoration: const InputDecoration(
                        labelText: '服务端点 URL *',
                        hintText: 'https://mcp.context7.com/mcp',
                        border: OutlineInputBorder(),
                      ),
                      validator: (v) {
                        if (_transport != 'http') return null;
                        final t = v?.trim() ?? '';
                        final u = Uri.tryParse(t);
                        if (u == null || (u.scheme != 'http' && u.scheme != 'https') || u.host.isEmpty) {
                          return '请填写有效的 http(s) URL';
                        }
                        return null;
                      },
                    ),
                    const SizedBox(height: 12),
                    TextFormField(
                      controller: _headersCtrl,
                      maxLines: 3,
                      decoration: const InputDecoration(
                        labelText: 'HTTP 请求头 (Header: Value，每行一条)',
                        hintText: 'Authorization: Bearer ...',
                        border: OutlineInputBorder(),
                      ),
                    ),
                  ],
                  const SizedBox(height: 12),
                  Row(
                    children: [
                      Expanded(
                        child: DropdownButtonFormField<String>(
                          initialValue: _approval,
                          isExpanded: true,
                          decoration: const InputDecoration(
                            labelText: '工具调用审批',
                            border: OutlineInputBorder(),
                          ),
                          items: const [
                            DropdownMenuItem(value: 'ask', child: Text('每次询问（ask）')),
                            DropdownMenuItem(value: 'always_allow', child: Text('自动允许（always_allow）')),
                          ],
                          onChanged: _busy ? null : (v) => setState(() => _approval = v ?? 'ask'),
                        ),
                      ),
                      const SizedBox(width: 12),
                      Expanded(
                        child: DropdownButtonFormField<String>(
                          initialValue: _auth,
                          isExpanded: true,
                          decoration: const InputDecoration(
                            labelText: '认证方式',
                            border: OutlineInputBorder(),
                          ),
                          items: const [
                            DropdownMenuItem(value: 'none', child: Text('无（none）')),
                            DropdownMenuItem(value: 'bearer', child: Text('Bearer Token')),
                            DropdownMenuItem(value: 'oauth', child: Text('OAuth 2.0')),
                          ],
                          onChanged: _busy ? null : (v) => setState(() => _auth = v ?? 'none'),
                        ),
                      ),
                    ],
                  ),
                  if (_auth == 'oauth') ...[
                    const SizedBox(height: 12),
                    TextFormField(
                      controller: _oauthClientIdCtrl,
                      decoration: const InputDecoration(
                        labelText: 'OAuth Client ID',
                        border: OutlineInputBorder(),
                      ),
                    ),
                    const SizedBox(height: 8),
                    TextFormField(
                      controller: _oauthDeviceUrlCtrl,
                      decoration: const InputDecoration(
                        labelText: 'OAuth Device URL',
                        border: OutlineInputBorder(),
                      ),
                    ),
                    const SizedBox(height: 8),
                    TextFormField(
                      controller: _oauthTokenUrlCtrl,
                      decoration: const InputDecoration(
                        labelText: 'OAuth Token URL',
                        border: OutlineInputBorder(),
                      ),
                    ),
                    const SizedBox(height: 8),
                    TextFormField(
                      controller: _oauthAuthUrlCtrl,
                      decoration: const InputDecoration(
                        labelText: 'OAuth Auth URL',
                        border: OutlineInputBorder(),
                      ),
                    ),
                    const SizedBox(height: 8),
                    TextFormField(
                      controller: _oauthScopesCtrl,
                      decoration: const InputDecoration(
                        labelText: 'OAuth Scopes (逗号分隔)',
                        border: OutlineInputBorder(),
                      ),
                    ),
                  ],
                  const SizedBox(height: 12),
                  Row(
                    children: [
                      Expanded(
                        child: TextFormField(
                          controller: _allowCtrl,
                          decoration: const InputDecoration(
                            labelText: '允许工具 (glob，逗号分隔)',
                            hintText: 'get_*, search_*',
                            border: OutlineInputBorder(),
                          ),
                        ),
                      ),
                      const SizedBox(width: 12),
                      Expanded(
                        child: TextFormField(
                          controller: _denyCtrl,
                          decoration: const InputDecoration(
                            labelText: '拒绝工具 (glob，逗号分隔)',
                            hintText: 'delete_*',
                            border: OutlineInputBorder(),
                          ),
                        ),
                      ),
                    ],
                  ),
                  const SizedBox(height: 12),
                  Row(
                    children: [
                      Expanded(
                        child: TextFormField(
                          controller: _startupTimeoutCtrl,
                          decoration: const InputDecoration(
                            labelText: '启动超时',
                            hintText: '10s',
                            border: OutlineInputBorder(),
                          ),
                        ),
                      ),
                      const SizedBox(width: 12),
                      Expanded(
                        child: TextFormField(
                          controller: _toolTimeoutCtrl,
                          decoration: const InputDecoration(
                            labelText: '工具调用超时',
                            hintText: '60s',
                            border: OutlineInputBorder(),
                          ),
                        ),
                      ),
                    ],
                  ),
                  const SizedBox(height: 8),
                  SwitchListTile(
                    contentPadding: EdgeInsets.zero,
                    title: const Text('启用该 MCP 服务器'),
                    value: _enabled,
                    onChanged: _busy ? null : (v) => setState(() => _enabled = v),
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
                      : const Text('保存并连接'),
                ),
              ],
            ),
          ),
        ],
      ),
    );
  }
}

class McpInspectorDialog extends StatefulWidget {
  const McpInspectorDialog({
    super.key,
    required this.client,
    required this.server,
  });

  final NmpClientBase client;
  final McpServerConfig server;

  @override
  State<McpInspectorDialog> createState() => _McpInspectorDialogState();
}

class _McpInspectorDialogState extends State<McpInspectorDialog> {
  bool _loading = true;
  String? _error;
  List<Map<String, dynamic>> _tools = [];
  List<Map<String, dynamic>> _resources = [];
  List<Map<String, dynamic>> _prompts = [];
  String? _previewTitle;
  String? _previewBody;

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
      final results = await Future.wait([
        widget.client.request('mcp/tool_list', {'server': widget.server.id}),
        widget.client.request('mcp/resource_list', {'server': widget.server.id}),
        widget.client.request('mcp/prompt_list', {'server': widget.server.id}),
      ]);
      if (!mounted) return;
      setState(() {
        _tools = ((results[0]['tools'] as List?) ?? [])
            .map((e) => (e as Map).cast<String, dynamic>())
            .toList();
        _resources = ((results[1]['resources'] as List?) ?? [])
            .map((e) => (e as Map).cast<String, dynamic>())
            .toList();
        _prompts = ((results[2]['prompts'] as List?) ?? [])
            .map((e) => (e as Map).cast<String, dynamic>())
            .toList();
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

  Future<void> _readResource(String uri) async {
    try {
      final res = await widget.client.request('mcp/resource_read', {
        'server': widget.server.id,
        'uri': uri,
      });
      if (!mounted) return;
      setState(() {
        _previewTitle = '资源：$uri';
        _previewBody = res['text']?.toString() ?? '';
      });
    } catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text('$e')));
    }
  }

  Future<void> _getPrompt(String name) async {
    try {
      final res = await widget.client.request('mcp/prompt_get', {
        'server': widget.server.id,
        'name': name,
        'args': '{}',
      });
      if (!mounted) return;
      setState(() {
        _previewTitle = '提示词：$name';
        _previewBody = res['text']?.toString() ?? '';
      });
    } catch (e) {
      if (!mounted) return;
      ScaffoldMessenger.of(context).showSnackBar(SnackBar(content: Text('$e')));
    }
  }

  @override
  Widget build(BuildContext context) {
    return DefaultTabController(
      length: 3,
      child: ConstrainedBox(
        constraints: const BoxConstraints(maxWidth: 700, maxHeight: 640),
        child: Column(
          children: [
            Padding(
              padding: const EdgeInsets.fromLTRB(20, 14, 12, 4),
              child: Row(
                children: [
                  Text(
                    'MCP 检查器 · ${widget.server.id}',
                    style: Theme.of(context).textTheme.titleLarge,
                  ),
                  const Spacer(),
                  IconButton(
                    icon: const Icon(Icons.refresh),
                    tooltip: '刷新',
                    onPressed: _loading ? null : _load,
                  ),
                  IconButton(
                    icon: const Icon(Icons.close),
                    onPressed: () => Navigator.of(context).pop(),
                  ),
                ],
              ),
            ),
            TabBar(
              tabs: [
                Tab(text: '工具 (${_tools.length})'),
                Tab(text: '资源 (${_resources.length})'),
                Tab(text: '提示词 (${_prompts.length})'),
              ],
            ),
            if (_loading)
              const Expanded(child: Center(child: CircularProgressIndicator()))
            else if (_error != null)
              Expanded(child: Center(child: Text(_error!)))
            else
              Expanded(
                child: Column(
                  children: [
                    Expanded(
                      child: TabBarView(
                        children: [
                          _buildToolsTab(),
                          _buildResourcesTab(),
                          _buildPromptsTab(),
                        ],
                      ),
                    ),
                    if (_previewBody != null)
                      Container(
                        height: 180,
                        width: double.infinity,
                        padding: const EdgeInsets.all(12),
                        decoration: BoxDecoration(
                          color: Theme.of(context).colorScheme.surfaceContainerHighest,
                          border: Border(
                            top: BorderSide(color: Theme.of(context).dividerColor),
                          ),
                        ),
                        child: Column(
                          crossAxisAlignment: CrossAxisAlignment.stretch,
                          children: [
                            Row(
                              children: [
                                Expanded(
                                  child: Text(
                                    _previewTitle ?? '',
                                    style: Theme.of(context).textTheme.labelLarge,
                                    overflow: TextOverflow.ellipsis,
                                  ),
                                ),
                                IconButton(
                                  icon: const Icon(Icons.copy, size: 16),
                                  onPressed: () => Clipboard.setData(
                                    ClipboardData(text: _previewBody ?? ''),
                                  ),
                                ),
                                IconButton(
                                  icon: const Icon(Icons.close, size: 16),
                                  onPressed: () => setState(() {
                                    _previewTitle = null;
                                    _previewBody = null;
                                  }),
                                ),
                              ],
                            ),
                            Expanded(
                              child: SingleChildScrollView(
                                child: SelectableText(
                                  _previewBody!,
                                  style: const TextStyle(
                                    fontFamily: 'monospace',
                                    fontSize: 12,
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
          ],
        ),
      ),
    );
  }

  Widget _buildToolsTab() {
    if (_tools.isEmpty) {
      return const Center(child: Text('该服务器暂未暴露工具（请确认已连接且启用）'));
    }
    return ListView.separated(
      padding: const EdgeInsets.all(12),
      itemCount: _tools.length,
      separatorBuilder: (_, _) => const Divider(height: 1),
      itemBuilder: (_, i) {
        final t = _tools[i];
        final schema = t['schema']?.toString() ?? '';
        String prettySchema = schema;
        if (schema.isNotEmpty) {
          try {
            prettySchema = const JsonEncoder.withIndent('  ')
                .convert(jsonDecode(schema));
          } catch (_) {}
        }
        return ExpansionTile(
          title: Text(t['name']?.toString() ?? ''),
          subtitle: Text(
            '${t['wire'] ?? ''}${t['description'] != null && t['description'].toString().isNotEmpty ? ' · ${t['description']}' : ''}',
            maxLines: 2,
            overflow: TextOverflow.ellipsis,
          ),
          children: [
            if (prettySchema.isNotEmpty)
              Padding(
                padding: const EdgeInsets.fromLTRB(16, 0, 16, 12),
                child: Align(
                  alignment: Alignment.centerLeft,
                  child: SelectableText(
                    prettySchema,
                    style: const TextStyle(fontFamily: 'monospace', fontSize: 12),
                  ),
                ),
              ),
          ],
        );
      },
    );
  }

  Widget _buildResourcesTab() {
    if (_resources.isEmpty) {
      return const Center(child: Text('该服务器暂无资源'));
    }
    return ListView.separated(
      padding: const EdgeInsets.all(12),
      itemCount: _resources.length,
      separatorBuilder: (_, _) => const Divider(height: 1),
      itemBuilder: (_, i) {
        final r = _resources[i];
        final uri = r['uri']?.toString() ?? '';
        return ListTile(
          title: Text(r['name']?.toString().isNotEmpty == true ? r['name'].toString() : uri),
          subtitle: Text('$uri${r['mime'] != null ? ' (${r['mime']})' : ''}'),
          trailing: TextButton(
            onPressed: () => _readResource(uri),
            child: const Text('读取'),
          ),
        );
      },
    );
  }

  Widget _buildPromptsTab() {
    if (_prompts.isEmpty) {
      return const Center(child: Text('该服务器暂无提示词模板'));
    }
    return ListView.separated(
      padding: const EdgeInsets.all(12),
      itemCount: _prompts.length,
      separatorBuilder: (_, _) => const Divider(height: 1),
      itemBuilder: (_, i) {
        final p = _prompts[i];
        final name = p['name']?.toString() ?? '';
        return ListTile(
          title: Text('/mcp.${widget.server.id}.$name'),
          subtitle: Text(p['description']?.toString() ?? ''),
          trailing: TextButton(
            onPressed: () => _getPrompt(name),
            child: const Text('预览'),
          ),
        );
      },
    );
  }
}
