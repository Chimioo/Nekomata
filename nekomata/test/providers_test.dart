import 'package:flutter_test/flutter_test.dart';
import 'package:nekomata/providers.dart';

void main() {
  group('validation', () {
    test('provider id allows letters digits dash underscore', () {
      expect(validateProviderId(''), isNotNull);
      expect(validateProviderId('my-prov_1'), isNull);
      expect(validateProviderId('bad id'), isNotNull);
      expect(validateProviderId('a' * 65), isNotNull);
    });

    test('base url requires http(s)', () {
      expect(validateBaseUrl(''), isNotNull);
      expect(validateBaseUrl('https://api.deepseek.com/v1'), isNull);
      expect(validateBaseUrl('http://localhost:11434/v1'), isNull);
      expect(validateBaseUrl('ftp://x'), isNotNull);
      expect(validateBaseUrl('not a url'), isNotNull);
    });

    test('api key required unless allowed empty', () {
      expect(validateApiKey(''), isNotNull);
      expect(validateApiKey('', allowEmpty: true), isNull);
      expect(validateApiKey('sk-x'), isNull);
    });
  });

  group('labels', () {
    test('api type labels cover all types', () {
      expect(apiTypeLabel('openai-chat'), contains('Chat'));
      expect(apiTypeLabel('openai-responses'), contains('Responses'));
      expect(apiTypeLabel('anthropic'), 'Anthropic');
      expect(apiTypeLabel(''), contains('Chat'));
    });

    test('reasoning level unset default', () {
      expect(reasoningLevelLabel(''), '未设置');
      expect(reasoningLevelLabel('max'), 'max');
    });
  });

  group('ProviderConfig', () {
    test('parses full config/read shape', () {
      final cfg = ProviderConfig.fromConfig('deepseek', {
        'display_name': 'DeepSeek 专线',
        'remark': '公司账号',
        'homepage': 'https://platform.deepseek.com',
        'api_type': 'openai-chat',
        'base_url': 'https://api.deepseek.com/v1',
        'full_url': true,
        'user_agent': 'codex-cli',
        'auth': {
          'secret_ref': 'secret://deepseek',
          'header': 'Authorization',
          'scheme': 'Bearer',
        },
        'headers': {'X-Provider': 'cc-switch'},
        'body_merge': {'temperature': 0.2},
        'models': {
          'deepseek-chat': {
            'display_name': 'DS 聊天',
            'context': 64000,
            'reasoning_level': 'high',
            'reasoning': true,
          },
        },
      });
      expect(cfg.id, 'deepseek');
      expect(cfg.effectiveDisplay, 'DeepSeek 专线');
      expect(cfg.fullUrl, isTrue);
      expect(cfg.userAgent, 'codex-cli');
      expect(cfg.headers['X-Provider'], 'cc-switch');
      expect(cfg.bodyMerge['temperature'], 0.2);
      expect(cfg.models, hasLength(1));
      expect(cfg.models.single.id, 'deepseek-chat');
      expect(cfg.models.single.context, 64000);
      expect(cfg.models.single.reasoningLevel, 'high');
      expect(cfg.secretName, 'deepseek');
    });

    test('defaults when sparse', () {
      final cfg = ProviderConfig.fromConfig('p1', {'base_url': 'https://x/v1'});
      expect(cfg.effectiveDisplay, 'p1');
      expect(cfg.apiType, 'openai-chat');
      expect(cfg.fullUrl, isFalse);
      expect(cfg.models, isEmpty);
      expect(cfg.secretRef, 'secret://p1');
    });

    test('toSaveMap round-trips snake_case without secrets', () {
      final cfg = ProviderConfig(
        id: 'p1',
        displayName: 'P1',
        apiType: 'openai-responses',
        baseUrl: 'https://x/v1',
        fullUrl: true,
        userAgent: 'ua',
        headers: {'X-A': '1'},
        bodyMerge: {'temperature': 0.2},
        models: [
          ProviderModel(
            id: 'm1',
            context: 1000,
            reasoningLevel: 'max',
            reasoning: true,
          ),
        ],
      );
      final m = cfg.toSaveMap();
      expect(m['api_type'], 'openai-responses');
      expect(m['base_url'], 'https://x/v1');
      expect(m['full_url'], isTrue);
      expect(m['user_agent'], 'ua');
      expect((m['auth'] as Map)['secret_ref'], 'secret://p1');
      expect((m['models'] as Map)['m1']['context'], 1000);
      expect((m['models'] as Map)['m1']['reasoning_level'], 'max');
      expect(m.toString(), isNot(contains('sk-')));
    });
  });
}
