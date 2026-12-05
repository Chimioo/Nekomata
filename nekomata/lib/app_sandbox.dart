import 'package:flutter/material.dart';

/// UI-side sandbox contract for MCP Apps (Plan 09 §5).
///
/// The Core emits `mcp/app{server,uri,mime,sha256,size,csp}` when a ui://
/// HTML resource is pulled. The UI must never render the payload on trust:
/// [validateAppAdvert] allow-lists scheme (ui), MIME (text/html), hash shape,
/// size sanity and a restrictive CSP before any render path. Violations
/// produce a warning card instead of the app card. The native sandboxed
/// WebView itself remains follow-up work; this contract is what it must
/// enforce.
class AppAdvert {
  const AppAdvert({
    required this.server,
    required this.uri,
    required this.mime,
    required this.sha256,
    required this.size,
    required this.csp,
  });

  final String server;
  final String uri;
  final String mime;
  final String sha256;
  final int size;
  final String csp;
}

class AppValidation {
  const AppValidation(this.ok, this.reasons);
  final bool ok;
  final List<String> reasons;
}

/// Maximum app body the UI will stage for render (DoS guard; Core truncates
/// tool text separately, this bounds direct event payloads).
const int maxAppStageBytes = 4 * 1024 * 1024;

AppValidation validateAppAdvert(Map<String, dynamic> e) {
  final reasons = <String>[];
  final server = e['server']?.toString() ?? '';
  if (server.isEmpty) reasons.add('missing server');
  final uri = e['uri']?.toString() ?? '';
  final parsed = Uri.tryParse(uri);
  if (parsed == null || parsed.scheme != 'ui') {
    reasons.add('uri must use the ui:// scheme');
  }
  final mime = (e['mime']?.toString() ?? '')
      .split(';')
      .first
      .trim()
      .toLowerCase();
  if (mime != 'text/html') reasons.add('mime must be text/html');
  final hash = e['sha256']?.toString() ?? '';
  if (!RegExp(r'^[0-9a-fA-F]{64}$').hasMatch(hash)) {
    reasons.add('sha256 must be 64 hex chars');
  }
  final size = e['size'];
  final sizeOk =
      (size is int && size >= 0 && size <= maxAppStageBytes) ||
      (size is double && size >= 0 && size <= maxAppStageBytes);
  if (!sizeOk) reasons.add('size out of range');
  final csp = e['csp']?.toString() ?? '';
  if (!csp.contains('default-src') || !csp.contains("'none'")) {
    reasons.add('csp must pin default-src \'none\'');
  }
  return AppValidation(reasons.isEmpty, reasons);
}

AppAdvert? advertFromEvent(Map<String, dynamic> e) {
  final v = validateAppAdvert(e);
  if (!v.ok) return null;
  final size = e['size'];
  return AppAdvert(
    server: e['server'].toString(),
    uri: e['uri'].toString(),
    mime: e['mime'].toString().split(';').first.trim().toLowerCase(),
    sha256: e['sha256'].toString().toLowerCase(),
    size: (size is int ? size : (size as num).toInt()),
    csp: e['csp'].toString(),
  );
}

/// Validated app card: metadata plus entry into the sandboxed WebView.
/// The HTML body itself is never inlined here; [onOpen] pushes the
/// [McpAppScreen] shell (see mcp_app_view.dart). Null [onOpen] keeps the
/// metadata-only card (tests, previews).
class McpAppCard extends StatelessWidget {
  const McpAppCard({super.key, required this.app, this.onOpen});
  final AppAdvert app;
  final VoidCallback? onOpen;

  @override
  Widget build(BuildContext context) {
    return Card(
      margin: const EdgeInsets.symmetric(vertical: 4),
      child: ExpansionTile(
        leading: const Icon(Icons.widgets_outlined),
        title: Text(
          'App: ${app.uri}',
          maxLines: 1,
          overflow: TextOverflow.ellipsis,
        ),
        subtitle: Text(
          '${app.server} · ${app.mime} · ${(app.size / 1024).toStringAsFixed(1)} KB',
        ),
        childrenPadding: const EdgeInsets.fromLTRB(12, 0, 12, 12),
        children: [
          Align(
            alignment: Alignment.centerLeft,
            child: SelectableText('sha256:${app.sha256}\nCSP: ${app.csp}'),
          ),
          const SizedBox(height: 4),
          if (onOpen != null)
            Align(
              alignment: Alignment.centerLeft,
              child: OutlinedButton.icon(
                onPressed: onOpen,
                icon: const Icon(Icons.open_in_new, size: 16),
                label: const Text('Open sandboxed view'),
              ),
            )
          else
            const Align(
              alignment: Alignment.centerLeft,
              child: Text(
                'Sandboxed view arrives with the native WebView shell.',
                style: TextStyle(fontSize: 12),
              ),
            ),
        ],
      ),
    );
  }
}

/// Rejection card: shown instead of the app card when the advert fails the
/// sandbox contract. Never renders the payload.
class AppWarningCard extends StatelessWidget {
  const AppWarningCard({
    super.key,
    required this.reasons,
    required this.rawUri,
  });
  final List<String> reasons;
  final String rawUri;

  @override
  Widget build(BuildContext context) {
    return Card(
      margin: const EdgeInsets.symmetric(vertical: 4),
      color: Theme.of(context).colorScheme.errorContainer,
      child: ExpansionTile(
        leading: const Icon(Icons.warning_amber_outlined),
        title: const Text('Blocked app resource'),
        subtitle: Text(rawUri.isEmpty ? 'unknown uri' : rawUri),
        childrenPadding: const EdgeInsets.fromLTRB(12, 0, 12, 12),
        children: [
          Align(
            alignment: Alignment.centerLeft,
            child: SelectableText(reasons.join('\n')),
          ),
        ],
      ),
    );
  }
}

/// Builds the inline chat item for an mcp/app event: validated card on
/// success, warning card otherwise. Pure function for testability.
Map<String, dynamic> appChatItem(Map<String, dynamic> event) {
  final advert = advertFromEvent(event);
  if (advert != null) {
    return {
      'id': 'app-${advert.server}-${advert.uri}',
      'kind': 'mcp_app_valid',
      'payload': {
        'server': advert.server,
        'uri': advert.uri,
        'mime': advert.mime,
        'sha256': advert.sha256,
        'size': advert.size,
        'csp': advert.csp,
      },
    };
  }
  final reasons = validateAppAdvert(event).reasons;
  return {
    'id': 'app-blocked-${event['uri'] ?? 'unknown'}-${reasons.length}',
    'kind': 'mcp_app_blocked',
    'payload': {'uri': event['uri']?.toString() ?? '', 'reasons': reasons},
  };
}
