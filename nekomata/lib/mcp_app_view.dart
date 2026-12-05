import 'dart:async';
import 'dart:convert';

import 'package:crypto/crypto.dart';
import 'package:flutter/material.dart';
import 'package:webview_flutter/webview_flutter.dart';

import 'app_sandbox.dart';
import 'nmp_client.dart';

/// Native sandboxed WebView for MCP Apps (Plan 09 §5).
///
/// Flow: Core fans out `mcp/app{server,uri,mime,sha256,size,csp}` when a
/// ui:// HTML resource is read; the UI fetches the body itself via
/// `mcp/resource_read{server,uri}` (observe scope), verifies the sha256
/// against the advert, then renders.
///
/// Sandbox model — enforced at the *bearer* layer, never on page trust:
///
/// 1. The advert must first pass [validateAppAdvert] (ui:// scheme,
///    text/html, 64-hex sha256, size bound, pinned CSP). Anything else
///    shows [AppWarningCard] and no fetch happens.
/// 2. The fetched body is verified with [verifyAppBody] (byte size +
///    sha256). Mismatch fails closed to [AppWarningCard]; the bytes are
///    never rendered.
/// 3. Rendering uses `loadHtmlString` with **no baseUrl** (opaque origin,
///    zero host privileges).
/// 4. The [NavigationDelegate] denies **every** navigation request
///    ([isNavigationBlocked] is unconditionally true: http/https/file/
///    ui/data/about all blocked). The page cannot escape the initial
///    document.
/// 5. Exactly one JavaScript channel, `Nekomata`, carries tool calls.
///    Messages must be `{"callId","tool","args?"}` ([parseAppCallMessage]
///    rejects anything else). Dart pins `server` to the advert's server
///    and routes via `mcp/app_call{server,call_id,tool,args_json}`
///    (admin-gated on Core); results come back through
///    `window.__nekomataResolve(callId, resultJson)`, failures through
///    `window.__nekomataReject(callId, error)`. The page never sees NMP,
///    never picks a server, never touches secrets.
///
/// Why the advertised CSP is not injected as a `<meta>` tag: the Core pins
/// `default-src 'none'`, which would disable the very scripting Plan 09 §5
/// requires, and a hostile page could strip its own meta tag anyway. The
/// restrictions that matter (no navigation, no second channel, opaque
/// origin, pinned server) are enforced by the host, where the page cannot
/// reach them.

/// Name of the single JavaScript bridge channel.
const String nekomataJsChannel = 'Nekomata';

/// sha256 of [body] as lowercase hex (matches Core `hex(SHA256(text))`).
String sha256Hex(String body) => sha256.convert(utf8.encode(body)).toString();

class AppVerifyException implements Exception {
  const AppVerifyException(this.reason);
  final String reason;
  @override
  String toString() => 'AppVerifyException: $reason';
}

/// Verifies a fetched body against its advert. Returns the body unchanged
/// on success; throws [AppVerifyException] (fail closed) otherwise.
String verifyAppBody(AppAdvert app, String body) {
  final bytes = utf8.encode(body);
  if (bytes.length > maxAppStageBytes) {
    throw const AppVerifyException('body exceeds stage bound');
  }
  if (bytes.length != app.size) {
    throw AppVerifyException(
      'size mismatch: advert ${app.size}, fetched ${bytes.length}',
    );
  }
  final sum = sha256Hex(body);
  if (sum != app.sha256.toLowerCase()) {
    throw const AppVerifyException('sha256 mismatch');
  }
  return body;
}

/// Fetches `mcp/resource_read{server,uri}` and verifies it against [app].
Future<String> fetchAndVerifyAppBody(
  NmpClientBase client,
  AppAdvert app,
) async {
  late final Map<String, dynamic> res;
  try {
    res = await client.request('mcp/resource_read', {
      'server': app.server,
      'uri': app.uri,
    });
  } catch (e) {
    throw AppVerifyException('resource_read failed: $e');
  }
  final text = res['text']?.toString();
  if (text == null) throw const AppVerifyException('resource has no text');
  return verifyAppBody(app, text);
}

/// One validated page-to-Core tool call.
class AppCallRequest {
  const AppCallRequest({
    required this.callId,
    required this.tool,
    required this.argsJson,
  });
  final String callId;
  final String tool;

  /// Canonical JSON object string (always an object; absent args become {}).
  final String argsJson;
}

/// Parses one `Nekomata.postMessage` payload. Throws [FormatException] on
/// any shape violation (missing/empty callId/tool, non-object args).
AppCallRequest parseAppCallMessage(String raw) {
  late final dynamic decoded;
  try {
    decoded = jsonDecode(raw);
  } catch (_) {
    throw const FormatException('app_call message is not JSON');
  }
  if (decoded is! Map) {
    throw const FormatException('app_call message must be an object');
  }
  final callId = decoded['callId']?.toString() ?? '';
  final tool = decoded['tool']?.toString() ?? '';
  if (callId.isEmpty) throw const FormatException('app_call missing callId');
  if (tool.isEmpty) throw const FormatException('app_call missing tool');
  var args = decoded['args'];
  args ??= <String, dynamic>{};
  if (args is! Map) {
    throw const FormatException('app_call args must be an object');
  }
  return AppCallRequest(
    callId: callId,
    tool: tool,
    argsJson: jsonEncode(args.cast<String, dynamic>()),
  );
}

/// Exact wire keys for `mcp/app_call` (gateway reads server/call_id|callId/
/// tool/args|args_json|payload; canonical keys used here).
Map<String, dynamic> buildAppCallParams({
  required String server,
  required AppCallRequest req,
}) => {
  'server': server,
  'call_id': req.callId,
  'tool': req.tool,
  'args_json': req.argsJson,
};

/// The sandbox navigation policy: block everything. Takes the url for
/// logging/future allow-listing, but today every navigation is denied —
/// the app lives and dies inside its initial document.
bool isNavigationBlocked(String url) => url.isEmpty || url.isNotEmpty;

/// JS that resolves a pending page call. All values JSON-encoded so a
/// hostile result string cannot break out of the call.
String appResultJs(String callId, String resultJson) =>
    'window.__nekomataResolve(${jsonEncode(callId)}, ${jsonEncode(resultJson)});';

/// JS that rejects a pending page call.
String appErrorJs(String callId, String error) =>
    'window.__nekomataReject(${jsonEncode(callId)}, ${jsonEncode(error)});';

/// Minimal surface the bridge needs from a WebView controller. The real
/// implementation wraps `WebViewController`; tests inject a fake so no
/// platform channel is ever touched.
abstract class McpWebController {
  Future<void> initialize(
    Future<void> Function(JavaScriptMessage msg) onMessage,
  );
  Future<void> loadHtmlString(String html);
  Future<void> runJavaScript(String js);
}

class RealMcpWebController implements McpWebController {
  RealMcpWebController() : _c = WebViewController();

  final WebViewController _c;

  WebViewController get controller => _c;

  @override
  Future<void> initialize(
    Future<void> Function(JavaScriptMessage msg) onMessage,
  ) async {
    await _c.setJavaScriptMode(JavaScriptMode.unrestricted);
    await _c.setNavigationDelegate(
      NavigationDelegate(
        // Deny every navigation: the app is its initial document, period.
        onNavigationRequest: (req) => NavigationDecision.prevent,
      ),
    );
    await _c.addJavaScriptChannel(
      nekomataJsChannel,
      onMessageReceived: onMessage,
    );
    try {
      await WebViewCookieManager().clearCookies();
    } catch (_) {
      // Best-effort hardening; a cookie failure must not block render.
    }
  }

  @override
  Future<void> loadHtmlString(String html) => _c.loadHtmlString(html);

  @override
  Future<void> runJavaScript(String js) => _c.runJavaScript(js);
}

/// Handles one `Nekomata.postMessage` payload: validates, pins `server` to
/// the advert, routes `mcp/app_call`, and resolves/rejects the page call.
/// Malformed page messages are dropped; Core failures reject the call.
/// Extracted as a pure function so the bridge is unit-testable.
Future<void> handleAppCallMessage({
  required NmpClientBase client,
  required String server,
  required McpWebController controller,
  required String rawMessage,
}) async {
  late final AppCallRequest req;
  try {
    req = parseAppCallMessage(rawMessage);
  } catch (_) {
    return; // Malformed page messages are dropped, never executed.
  }
  try {
    final res = await client.request(
      'mcp/app_call',
      buildAppCallParams(server: server, req: req),
    );
    final result = res['result']?.toString() ?? '';
    await controller.runJavaScript(appResultJs(req.callId, result));
  } catch (e) {
    try {
      await controller.runJavaScript(appErrorJs(req.callId, e.toString()));
    } catch (_) {
      // Page gone; nothing to reject to.
    }
  }
}

/// Full-screen sandboxed host for one validated app.
class McpAppScreen extends StatelessWidget {
  const McpAppScreen({super.key, required this.client, required this.app});
  final NmpClientBase client;
  final AppAdvert app;

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: Text(app.uri, maxLines: 1, overflow: TextOverflow.ellipsis),
        bottom: PreferredSize(
          preferredSize: const Size.fromHeight(20),
          child: Padding(
            padding: const EdgeInsets.only(bottom: 6),
            child: Text(
              '${app.server} · sandboxed · navigation blocked',
              style: const TextStyle(fontSize: 11),
            ),
          ),
        ),
      ),
      body: McpAppView(client: client, app: app),
    );
  }
}

/// Loads, verifies and renders one app. [controllerFactory] and
/// [webViewBuilder] are seams for tests (no platform channel is touched
/// unless the real controller + real builder are used).
class McpAppView extends StatefulWidget {
  const McpAppView({
    super.key,
    required this.client,
    required this.app,
    this.controllerFactory,
    this.webViewBuilder,
  });
  final NmpClientBase client;
  final AppAdvert app;
  final McpWebController Function()? controllerFactory;
  final Widget Function(McpWebController controller)? webViewBuilder;

  @override
  State<McpAppView> createState() => _McpAppViewState();
}

class _McpAppViewState extends State<McpAppView> {
  McpWebController? _controller;
  String? _error;
  bool _loading = true;

  @override
  void initState() {
    super.initState();
    _load();
  }

  Future<void> _load() async {
    late final String html;
    try {
      html = await fetchAndVerifyAppBody(widget.client, widget.app);
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _error = e.toString();
      });
      return;
    }
    final controller =
        (widget.controllerFactory ?? () => RealMcpWebController())();
    try {
      await controller.initialize(_onJsMessage);
      await controller.loadHtmlString(html);
    } catch (e) {
      if (!mounted) return;
      setState(() {
        _loading = false;
        _error = 'webview failed: $e';
      });
      return;
    }
    if (!mounted) return;
    setState(() {
      _loading = false;
      _controller = controller;
    });
  }

  Future<void> _onJsMessage(JavaScriptMessage msg) async {
    final controller = _controller;
    if (controller == null) return;
    await handleAppCallMessage(
      client: widget.client,
      server: widget.app.server,
      controller: controller,
      rawMessage: msg.message,
    );
  }

  @override
  Widget build(BuildContext context) {
    if (_loading) {
      return const Center(child: CircularProgressIndicator());
    }
    if (_error != null || _controller == null) {
      return ListView(
        padding: const EdgeInsets.all(16),
        children: [
          AppWarningCard(
            reasons: [_error ?? 'failed to load app'],
            rawUri: widget.app.uri,
          ),
        ],
      );
    }
    final builder = widget.webViewBuilder;
    if (builder != null) return builder(_controller!);
    final real = _controller!;
    if (real is RealMcpWebController) {
      return WebViewWidget(controller: real.controller);
    }
    return const Center(child: Text('webview unavailable'));
  }
}
