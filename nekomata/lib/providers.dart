// Provider configuration model + NMP helpers (Codex-style settings).
//
// The Core stores providers under `providers.<id>` in the global TOML config
// (snake_case keys, see internal/config). Secrets are write-only via
// `provider/setSecret` (persist:true writes the secret file so restarts keep
// the key). Saving/deleting a provider hot-reloads the hub — no restart.
library;

import 'nmp_client.dart';

/// Upstream formats (maps to config `api_type`).
const List<Map<String, String>> apiTypeOptions = [
  {'value': 'openai-chat', 'label': 'Chat（OpenAI 兼容）'},
  {'value': 'openai-responses', 'label': 'Responses（原生）'},
  {'value': 'anthropic', 'label': 'Anthropic'},
  {'value': 'gemini', 'label': 'Gemini'},
  {'value': 'compat', 'label': 'Compat（自定义）'},
];

String apiTypeLabel(String v) {
  for (final o in apiTypeOptions) {
    if (o['value'] == v) return o['label']!;
  }
  return v.isEmpty ? 'Chat（OpenAI 兼容）' : v;
}

/// Reasoning-level choices for one model row (UI metadata `reasoning_level`;
/// empty means unset and the provider default applies).
const List<Map<String, String>> reasoningLevelOptions = [
  {'value': '', 'label': '未设置'},
  {'value': 'low', 'label': 'low'},
  {'value': 'medium', 'label': 'medium'},
  {'value': 'high', 'label': 'high'},
  {'value': 'max', 'label': 'max'},
  {'value': 'low,high,max', 'label': 'low, high, max'},
  {'value': 'low,medium,high,max', 'label': 'low, medium, high, max'},
];

String reasoningLevelLabel(String v) {
  for (final o in reasoningLevelOptions) {
    if (o['value'] == v) return o['label']!;
  }
  return v.isEmpty ? '未设置' : v;
}

final RegExp providerIdRe = RegExp(r'^[A-Za-z0-9_-]{1,64}$');

String? validateProviderId(String v) {
  if (v.isEmpty) return '请填写名称（即 provider id）';
  if (!providerIdRe.hasMatch(v)) return '仅允许字母、数字、-、_（1~64 位）';
  return null;
}

String? validateBaseUrl(String v) {
  final t = v.trim();
  if (t.isEmpty) return '请填写 API 请求地址';
  final u = Uri.tryParse(t);
  if (u == null ||
      (u.scheme != 'http' && u.scheme != 'https') ||
      u.host.isEmpty) {
    return '须为 http(s) URL，如 https://api.deepseek.com/v1';
  }
  return null;
}

String? validateApiKey(String v, {bool allowEmpty = false}) {
  if (v.isEmpty && !allowEmpty) return '请填写 API Key';
  return null;
}

/// One row of the model table: menu display name vs the actual request model.
class ProviderModel {
  ProviderModel({
    required this.id,
    String? displayName,
    this.context = 0,
    this.reasoningLevel = '',
    this.reasoning,
    this.maxOutput = 0,
  }) : displayName = (displayName == null || displayName.isEmpty)
           ? id
           : displayName;

  String id;
  String displayName;
  int context;
  String reasoningLevel;
  bool? reasoning;
  int maxOutput;

  String get effectiveDisplay => displayName.isEmpty ? id : displayName;

  factory ProviderModel.fromConfig(String id, Map<String, dynamic> m) {
    return ProviderModel(
      id: id,
      displayName: m['display_name']?.toString() ?? id,
      context: _asInt(m['context']),
      reasoningLevel: m['reasoning_level']?.toString() ?? '',
      reasoning: m['reasoning'] is bool ? m['reasoning'] as bool : null,
      maxOutput: _asInt(m['max_output']),
    );
  }

  Map<String, dynamic> toSaveMap() {
    final out = <String, dynamic>{};
    if (displayName.isNotEmpty && displayName != id) {
      out['display_name'] = displayName;
    }
    if (context > 0) out['context'] = context;
    if (maxOutput > 0) out['max_output'] = maxOutput;
    if (reasoning != null) out['reasoning'] = reasoning;
    if (reasoningLevel.isNotEmpty) out['reasoning_level'] = reasoningLevel;
    return out;
  }
}

/// Full provider entry (config/read `providers.<id>` shape).
class ProviderConfig {
  ProviderConfig({
    required this.id,
    this.displayName = '',
    this.remark = '',
    this.homepage = '',
    this.apiType = 'openai-chat',
    this.baseUrl = '',
    this.fullUrl = false,
    this.userAgent = '',
    this.secretRef = '',
    this.authHeader = 'Authorization',
    this.authScheme = 'Bearer',
    Map<String, String>? headers,
    Map<String, dynamic>? bodyMerge,
    List<ProviderModel>? models,
    this.unsafeOverride = false,
  }) : headers = headers ?? {},
       bodyMerge = bodyMerge ?? {},
       models = models ?? [];

  String id;
  String displayName;
  String remark;
  String homepage;
  String apiType;
  String baseUrl;
  bool fullUrl;
  String userAgent;
  String secretRef;
  String authHeader;
  String authScheme;
  Map<String, String> headers;
  Map<String, dynamic> bodyMerge;
  List<ProviderModel> models;
  bool unsafeOverride;

  String get effectiveDisplay => displayName.isEmpty ? id : displayName;

  /// Secret name backing this provider (convention: the provider id).
  String get secretName {
    if (secretRef.startsWith('secret://')) {
      return secretRef.substring('secret://'.length);
    }
    return id;
  }

  factory ProviderConfig.fromConfig(String id, Map<String, dynamic> m) {
    final auth = (m['auth'] as Map?)?.cast<String, dynamic>() ?? {};
    final hdrs = (m['headers'] as Map?)?.cast<String, dynamic>() ?? {};
    final headers = <String, String>{};
    for (final e in hdrs.entries) {
      if (e.value is String) headers[e.key] = e.value as String;
    }
    final rawModels = (m['models'] as Map?)?.cast<String, dynamic>() ?? {};
    final models = <ProviderModel>[];
    for (final e in rawModels.entries) {
      final mm = (e.value as Map?)?.cast<String, dynamic>() ?? {};
      models.add(ProviderModel.fromConfig(e.key.toString(), mm));
    }
    models.sort((a, b) => a.id.compareTo(b.id));
    return ProviderConfig(
      id: id,
      displayName: m['display_name']?.toString() ?? '',
      remark: m['remark']?.toString() ?? '',
      homepage: m['homepage']?.toString() ?? '',
      apiType: m['api_type']?.toString() ?? 'openai-chat',
      baseUrl: m['base_url']?.toString() ?? '',
      fullUrl: m['full_url'] is bool ? m['full_url'] as bool : false,
      userAgent: m['user_agent']?.toString() ?? headers['User-Agent'] ?? '',
      secretRef: auth['secret_ref']?.toString() ?? 'secret://$id',
      authHeader: auth['header']?.toString() ?? 'Authorization',
      authScheme: auth['scheme']?.toString() ?? 'Bearer',
      headers: headers,
      bodyMerge: (m['body_merge'] as Map?)?.cast<String, dynamic>() ?? {},
      models: models,
      unsafeOverride: m['unsafe_override'] is bool
          ? m['unsafe_override'] as bool
          : false,
    );
  }

  /// Shape for `provider/save` (snake_case TOML keys; secret excluded).
  Map<String, dynamic> toSaveMap() {
    final headersOut = Map<String, String>.from(headers)..remove('User-Agent');
    final modelsOut = <String, dynamic>{};
    for (final m in models) {
      modelsOut[m.id] = m.toSaveMap();
    }
    return {
      if (displayName.isNotEmpty) 'display_name': displayName,
      if (remark.isNotEmpty) 'remark': remark,
      if (homepage.isNotEmpty) 'homepage': homepage,
      'api_type': apiType.isEmpty ? 'openai-chat' : apiType,
      'base_url': baseUrl.trim(),
      if (fullUrl) 'full_url': true,
      if (unsafeOverride) 'unsafe_override': true,
      if (userAgent.isNotEmpty) 'user_agent': userAgent,
      'auth': {
        'secret_ref': secretRef.isEmpty ? 'secret://$id' : secretRef,
        'header': authHeader.isEmpty ? 'Authorization' : authHeader,
        'scheme': authScheme,
      },
      if (headersOut.isNotEmpty) 'headers': headersOut,
      if (bodyMerge.isNotEmpty) 'body_merge': bodyMerge,
      'models': modelsOut,
    };
  }
}

int _asInt(dynamic v) {
  if (v is int) return v;
  if (v is double) return v.toInt();
  if (v is String) return int.tryParse(v.trim()) ?? 0;
  return 0;
}

/// Loads full provider configs via `config/read` (keys: providers).
Future<Map<String, ProviderConfig>> loadProviderConfigs(
  NmpClientBase client,
) async {
  final res = await client.request('config/read', {
    'keys': ['providers'],
  });
  final cfg = (res['config'] as Map?)?.cast<String, dynamic>() ?? {};
  final provs = (cfg['providers'] as Map?)?.cast<String, dynamic>() ?? {};
  final out = <String, ProviderConfig>{};
  for (final e in provs.entries) {
    final m = (e.value as Map?)?.cast<String, dynamic>() ?? {};
    out[e.key.toString()] = ProviderConfig.fromConfig(e.key.toString(), m);
  }
  return out;
}

Future<void> saveProvider(
  NmpClientBase client,
  ProviderConfig cfg, {
  String? apiKey,
}) async {
  await client.request('provider/save', {
    'provider_id': cfg.id,
    'config': cfg.toSaveMap(),
  });
  if (apiKey != null && apiKey.isNotEmpty) {
    await client.request('provider/setSecret', {
      'name': cfg.secretName.isEmpty ? cfg.id : cfg.secretName,
      'value': apiKey,
      'persist': true,
    });
  }
}

Future<void> deleteProvider(NmpClientBase client, String id) async {
  await client.request('provider/delete', {'provider_id': id});
}

Future<Map<String, dynamic>> testProvider(
  NmpClientBase client,
  String providerId,
  String model,
) {
  return client.request('provider/test', {
    'provider_id': providerId,
    'model': model,
  });
}

Future<List<String>> fetchUpstreamModels(
  NmpClientBase client, {
  String? providerId,
  String? baseUrl,
  String? apiKey,
  String? apiType,
  bool allowPrivateNetwork = false,
}) async {
  final res = await client.request('provider/fetchModels', {
    if (providerId != null && providerId.isNotEmpty) 'provider_id': providerId,
    if (baseUrl != null && baseUrl.isNotEmpty) 'base_url': baseUrl,
    if (apiKey != null && apiKey.isNotEmpty) 'api_key': apiKey,
    if (apiType != null && apiType.isNotEmpty) 'api_type': apiType,
    if (allowPrivateNetwork) 'allow_private_network': true,
  });
  final list = (res['models'] as List?) ?? [];
  return list.map((e) => e.toString()).toList();
}

/// Built-in opencode-style provider preset for one-click connection.
class ProviderPreset {
  const ProviderPreset({
    required this.id,
    required this.name,
    required this.description,
    required this.apiType,
    required this.baseUrl,
    this.authHeader = 'Authorization',
    this.authScheme = 'Bearer',
    this.requiresKey = true,
    this.unsafeOverride = false,
    this.popular = false,
    this.homepage = '',
    this.models = const [],
  });

  final String id;
  final String name;
  final String description;
  final String apiType;
  final String baseUrl;
  final String authHeader;
  final String authScheme;
  final bool requiresKey;
  final bool unsafeOverride;
  final bool popular;
  final String homepage;
  final List<String> models;
}

const List<ProviderPreset> opencodeProviderPresets = [
  // Popular providers (opencode popularProviders + common)
  ProviderPreset(
    id: 'opencode-go',
    name: 'OpenCode Go',
    description: 'OpenCode Go 订阅推理端点',
    apiType: 'openai-chat',
    baseUrl: 'https://opencode.ai/inference/go/openai/v1',
    popular: true,
    homepage: 'https://opencode.ai/v2/docs/console/go/',
    models: ['glm-5.3-flash', 'qwen3.8-max', 'claude-haiku-5-5', 'minimax-m3.1-flash'],
  ),
  ProviderPreset(
    id: 'opencode',
    name: 'OpenCode Zen',
    description: 'OpenCode Zen 网关',
    apiType: 'openai-chat',
    baseUrl: 'https://opencode.ai/zen/v1',
    popular: true,
    homepage: 'https://opencode.ai',
    models: ['claude-sonnet-4', 'gpt-4o'],
  ),
  ProviderPreset(
    id: 'anthropic',
    name: 'Anthropic',
    description: 'Claude Sonnet 4, Claude 3.7',
    apiType: 'anthropic',
    baseUrl: 'https://api.anthropic.com',
    authHeader: 'x-api-key',
    authScheme: '',
    popular: true,
    homepage: 'https://console.anthropic.com',
    models: ['claude-sonnet-4-20250514', 'claude-3-7-sonnet-20250219'],
  ),
  ProviderPreset(
    id: 'openai',
    name: 'OpenAI',
    description: 'GPT-4o, o3-mini, Codex',
    apiType: 'openai-chat',
    baseUrl: 'https://api.openai.com/v1',
    popular: true,
    homepage: 'https://platform.openai.com',
    models: ['gpt-4o', 'gpt-4o-mini', 'o3-mini'],
  ),
  ProviderPreset(
    id: 'google',
    name: 'Google Gemini',
    description: 'Gemini 2.5 Pro / Flash',
    apiType: 'gemini',
    baseUrl: 'https://generativelanguage.googleapis.com/v1beta',
    authHeader: 'x-goog-api-key',
    authScheme: '',
    popular: true,
    homepage: 'https://aistudio.google.com',
    models: ['gemini-2.5-pro', 'gemini-2.5-flash'],
  ),
  ProviderPreset(
    id: 'openrouter',
    name: 'OpenRouter',
    description: '多模型统一聚合网关',
    apiType: 'openai-chat',
    baseUrl: 'https://openrouter.ai/api/v1',
    popular: true,
    homepage: 'https://openrouter.ai',
    models: ['anthropic/claude-sonnet-4', 'openai/gpt-4o'],
  ),
  ProviderPreset(
    id: 'deepseek',
    name: 'DeepSeek',
    description: 'DeepSeek-V3 & R1',
    apiType: 'openai-chat',
    baseUrl: 'https://api.deepseek.com/v1',
    popular: true,
    homepage: 'https://platform.deepseek.com',
    models: ['deepseek-chat', 'deepseek-reasoner'],
  ),
  ProviderPreset(
    id: 'xai',
    name: 'xAI',
    description: 'Grok 3 / Grok 3 Mini',
    apiType: 'openai-chat',
    baseUrl: 'https://api.x.ai/v1',
    popular: true,
    homepage: 'https://console.x.ai',
    models: ['grok-3', 'grok-3-mini'],
  ),
  ProviderPreset(
    id: 'github-copilot',
    name: 'GitHub Copilot',
    description: 'GitHub Copilot Models API',
    apiType: 'openai-chat',
    baseUrl: 'https://api.githubcopilot.com',
    popular: true,
    homepage: 'https://github.com/features/copilot',
    models: ['gpt-4o', 'claude-3.5-sonnet'],
  ),
  // Additional opencode providers
  ProviderPreset(
    id: 'vercel',
    name: 'Vercel AI Gateway',
    description: 'Vercel 统一 AI 网关',
    apiType: 'openai-chat',
    baseUrl: 'https://ai-gateway.vercel.sh/v1',
    homepage: 'https://vercel.com/ai-gateway',
  ),
  ProviderPreset(
    id: 'groq',
    name: 'Groq',
    description: '高速 Llama / Qwen 推理',
    apiType: 'openai-chat',
    baseUrl: 'https://api.groq.com/openai/v1',
    homepage: 'https://console.groq.com',
    models: ['llama-3.3-70b-versatile', 'qwen-qwq-32b'],
  ),
  ProviderPreset(
    id: 'cerebras',
    name: 'Cerebras',
    description: '超高速晶圆级推理',
    apiType: 'openai-chat',
    baseUrl: 'https://api.cerebras.ai/v1',
    homepage: 'https://cloud.cerebras.ai',
    models: ['llama-3.3-70b'],
  ),
  ProviderPreset(
    id: 'nvidia',
    name: 'NVIDIA NIM',
    description: 'NVIDIA Integrate API',
    apiType: 'openai-chat',
    baseUrl: 'https://integrate.api.nvidia.com/v1',
    homepage: 'https://build.nvidia.com',
  ),
  ProviderPreset(
    id: 'zenmux',
    name: 'ZenMux',
    description: 'ZenMux 聚合路由',
    apiType: 'openai-chat',
    baseUrl: 'https://zenmux.ai/api/v1',
    homepage: 'https://zenmux.ai',
  ),
  ProviderPreset(
    id: 'kilo',
    name: 'Kilo Gateway',
    description: 'Kilo AI 模型网关',
    apiType: 'openai-chat',
    baseUrl: 'https://api.kilo.ai/api/gateway',
    homepage: 'https://kilo.ai',
  ),
  ProviderPreset(
    id: 'llmgateway',
    name: 'LLM Gateway',
    description: 'LLM Gateway 统一入口',
    apiType: 'openai-chat',
    baseUrl: 'https://api.llmgateway.io/v1',
    homepage: 'https://llmgateway.io',
  ),
  ProviderPreset(
    id: 'poe',
    name: 'Poe',
    description: 'Quora Poe OpenAI 兼容端点',
    apiType: 'openai-chat',
    baseUrl: 'https://api.poe.com/v1',
    homepage: 'https://poe.com',
  ),
  ProviderPreset(
    id: 'azure',
    name: 'Azure OpenAI',
    description: '微软 Azure AI Foundry / OpenAI',
    apiType: 'openai-chat',
    baseUrl: 'https://YOUR-RESOURCE.openai.azure.com/openai/v1',
    authHeader: 'api-key',
    authScheme: '',
    homepage: 'https://ai.azure.com',
  ),
  ProviderPreset(
    id: 'amazon-bedrock',
    name: 'Amazon Bedrock',
    description: 'AWS Bedrock 兼容网关',
    apiType: 'openai-chat',
    baseUrl: 'https://bedrock-runtime.us-east-1.amazonaws.com',
    homepage: 'https://aws.amazon.com/bedrock',
  ),
  ProviderPreset(
    id: 'google-vertex',
    name: 'Google Vertex AI',
    description: 'GCP Vertex AI Gemini 端点',
    apiType: 'gemini',
    baseUrl: 'https://us-central1-aiplatform.googleapis.com/v1',
    homepage: 'https://cloud.google.com/vertex-ai',
  ),
  ProviderPreset(
    id: 'cloudflare-ai-gateway',
    name: 'Cloudflare AI Gateway',
    description: 'Cloudflare 统一 compat 网关',
    apiType: 'openai-chat',
    baseUrl: 'https://gateway.ai.cloudflare.com/v1/ACCOUNT/GATEWAY/compat',
    homepage: 'https://dash.cloudflare.com',
  ),
  ProviderPreset(
    id: 'cloudflare-workers-ai',
    name: 'Cloudflare Workers AI',
    description: 'Cloudflare Workers AI OpenAI 兼容接口',
    apiType: 'openai-chat',
    baseUrl: 'https://api.cloudflare.com/client/v4/accounts/ACCOUNT/ai/v1',
    homepage: 'https://dash.cloudflare.com',
  ),
  ProviderPreset(
    id: 'databricks',
    name: 'Databricks',
    description: 'Databricks Model Serving',
    apiType: 'openai-chat',
    baseUrl: 'https://YOUR-WORKSPACE.cloud.databricks.com/serving-endpoints',
    homepage: 'https://databricks.com',
  ),
  ProviderPreset(
    id: 'digitalocean',
    name: 'DigitalOcean GenAI',
    description: 'DigitalOcean Gradient / GenAI',
    apiType: 'openai-chat',
    baseUrl: 'https://inference.do-ai.run/v1',
    homepage: 'https://cloud.digitalocean.com',
  ),
  ProviderPreset(
    id: 'gitlab',
    name: 'GitLab Duo',
    description: 'GitLab AI 网关',
    apiType: 'anthropic',
    baseUrl: 'https://gitlab.com/api/v4/ai/llm/anthropic',
    homepage: 'https://gitlab.com',
  ),
  ProviderPreset(
    id: 'snowflake-cortex',
    name: 'Snowflake Cortex',
    description: 'Snowflake Cortex 推理端点',
    apiType: 'openai-chat',
    baseUrl: 'https://ACCOUNT.snowflakecomputing.com/api/v2/cortex/inference:complete',
    homepage: 'https://snowflake.com',
  ),
  ProviderPreset(
    id: 'sap-ai-core',
    name: 'SAP AI Core',
    description: 'SAP BTP AI Core 部署',
    apiType: 'openai-chat',
    baseUrl: 'https://api.ai.prod.eu-central-1.aws.ml.hana.ondemand.com/v2/inference/deployments/ID',
    homepage: 'https://sap.com',
  ),
  ProviderPreset(
    id: 'modal',
    name: 'Modal',
    description: 'Modal Serverless 推理端点',
    apiType: 'openai-chat',
    baseUrl: 'https://api.modal.com/v1',
    homepage: 'https://modal.com',
  ),
  // Local OpenAI-compatible servers
  ProviderPreset(
    id: 'ollama',
    name: 'Ollama (Local)',
    description: '本地运行开源模型',
    apiType: 'openai-chat',
    baseUrl: 'http://127.0.0.1:11434/v1',
    requiresKey: false,
    unsafeOverride: true,
    homepage: 'https://ollama.com',
    models: ['qwen2.5-coder:7b'],
  ),
  ProviderPreset(
    id: 'lmstudio',
    name: 'LM Studio (Local)',
    description: '本地 LM Studio 服务',
    apiType: 'openai-chat',
    baseUrl: 'http://127.0.0.1:1234/v1',
    requiresKey: false,
    unsafeOverride: true,
    homepage: 'https://lmstudio.ai',
  ),
  ProviderPreset(
    id: 'vllm',
    name: 'vLLM (Local)',
    description: '本地 vLLM OpenAI 兼容服务',
    apiType: 'openai-chat',
    baseUrl: 'http://127.0.0.1:8000/v1',
    requiresKey: false,
    unsafeOverride: true,
    homepage: 'https://docs.vllm.ai',
  ),
];
