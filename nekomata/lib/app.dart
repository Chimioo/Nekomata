import 'package:flutter/material.dart';
import 'package:url_launcher/url_launcher.dart';

import 'bundled_core.dart';
import 'codex_shell.dart';
import 'features/chat/chat_page.dart';
import 'features/endpoint/endpoint_page.dart';
import 'nmp_client.dart';
import 'ui_tokens.dart';

/// Pure-neutral Codex/ChatGPT-style light theme matching the desktop reference:
/// crisp white canvas, cool-gray sidebar, hairline borders, and smooth page
/// transitions across every platform.
ThemeData buildNekomataTheme() {
  final scheme = const ColorScheme.light(
    primary: NekomataColors.primary,
    onPrimary: Colors.white,
    primaryContainer: NekomataColors.userBubble,
    onPrimaryContainer: NekomataColors.textPrimary,
    secondary: NekomataColors.textSecondary,
    onSecondary: Colors.white,
    secondaryContainer: NekomataColors.sidebarSelected,
    onSecondaryContainer: NekomataColors.textPrimary,
    tertiary: NekomataColors.statusAmber,
    onTertiary: Colors.white,
    tertiaryContainer: NekomataColors.statusAmberBg,
    onTertiaryContainer: NekomataColors.statusAmber,
    error: NekomataColors.statusRed,
    onError: Colors.white,
    errorContainer: NekomataColors.statusRedBg,
    onErrorContainer: NekomataColors.statusRed,
    surface: NekomataColors.canvas,
    onSurface: NekomataColors.textPrimary,
    onSurfaceVariant: NekomataColors.textSecondary,
    surfaceContainerLow: NekomataColors.sidebar,
    surfaceContainer: NekomataColors.surfaceSubtle,
    surfaceContainerHigh: NekomataColors.sidebarHover,
    surfaceContainerHighest: NekomataColors.sidebarSelected,
    outline: NekomataColors.textMuted,
    outlineVariant: NekomataColors.border,
  );
  const border = NekomataColors.border;
  return ThemeData(
    colorScheme: scheme,
    scaffoldBackgroundColor: NekomataColors.canvas,
    useMaterial3: true,
    pageTransitionsTheme: const PageTransitionsTheme(
      builders: {
        TargetPlatform.windows: NekomataPageTransitionsBuilder(),
        TargetPlatform.macOS: NekomataPageTransitionsBuilder(),
        TargetPlatform.linux: NekomataPageTransitionsBuilder(),
        TargetPlatform.android: NekomataPageTransitionsBuilder(),
        TargetPlatform.iOS: NekomataPageTransitionsBuilder(),
      },
    ),
    appBarTheme: const AppBarTheme(
      backgroundColor: NekomataColors.canvas,
      surfaceTintColor: Colors.transparent,
      elevation: 0,
      scrolledUnderElevation: 0,
      centerTitle: false,
      titleTextStyle: TextStyle(
        fontSize: 14.5,
        fontWeight: FontWeight.w600,
        color: NekomataColors.textPrimary,
      ),
    ),
    dividerTheme: const DividerThemeData(color: border, thickness: 1, space: 1),
    cardTheme: CardThemeData(
      color: NekomataColors.canvas,
      surfaceTintColor: Colors.transparent,
      elevation: 0,
      margin: EdgeInsets.zero,
      shape: RoundedRectangleBorder(
        borderRadius: BorderRadius.circular(12),
        side: const BorderSide(color: border),
      ),
    ),
    inputDecorationTheme: InputDecorationTheme(
      filled: true,
      fillColor: NekomataColors.canvas,
      isDense: true,
      contentPadding: const EdgeInsets.symmetric(horizontal: 12, vertical: 10),
      border: OutlineInputBorder(
        borderRadius: BorderRadius.circular(10),
        borderSide: const BorderSide(color: border),
      ),
      enabledBorder: OutlineInputBorder(
        borderRadius: BorderRadius.circular(10),
        borderSide: const BorderSide(color: border),
      ),
      focusedBorder: OutlineInputBorder(
        borderRadius: BorderRadius.circular(10),
        borderSide: const BorderSide(color: NekomataColors.primary, width: 1.4),
      ),
    ),
    textButtonTheme: TextButtonThemeData(
      style: TextButton.styleFrom(
        foregroundColor: NekomataColors.textSecondary,
        minimumSize: const Size(0, 32),
        padding: const EdgeInsets.symmetric(horizontal: 10),
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(8)),
        tapTargetSize: MaterialTapTargetSize.shrinkWrap,
      ),
    ),
    filledButtonTheme: FilledButtonThemeData(
      style: FilledButton.styleFrom(
        backgroundColor: NekomataColors.primary,
        foregroundColor: Colors.white,
        minimumSize: const Size(0, 36),
        padding: const EdgeInsets.symmetric(horizontal: 14),
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(10)),
      ),
    ),
    iconButtonTheme: IconButtonThemeData(
      style: IconButton.styleFrom(
        foregroundColor: NekomataColors.textSecondary,
        shape: RoundedRectangleBorder(borderRadius: BorderRadius.circular(8)),
      ),
    ),
    tooltipTheme: TooltipThemeData(
      waitDuration: const Duration(milliseconds: 450),
      decoration: BoxDecoration(
        color: NekomataColors.textPrimary,
        borderRadius: BorderRadius.circular(6),
      ),
      textStyle: const TextStyle(fontSize: 11, color: Colors.white),
    ),
  );
}

class NekomataApp extends StatelessWidget {
  const NekomataApp({super.key});

  @override
  Widget build(BuildContext context) {
    return MaterialApp(
      title: 'Nekomata',
      debugShowCheckedModeBanner: false,
      theme: buildNekomataTheme(),
      home: const NekomataHome(),
    );
  }
}

/// Connects to a Core launched by the app, retrying while the foreground
/// service / child process is still binding its loopback port.
Future<NmpClientBase> connectBundledCore(
  BundledCoreEndpoint endpoint, {
  int attempts = 60,
  Duration delay = const Duration(milliseconds: 250),
}) async {
  Object? last;
  for (var i = 0; i < attempts; i++) {
    final client = NmpClient(
      host: endpoint.host,
      port: endpoint.port,
      bootstrapToken: endpoint.token.isEmpty ? null : endpoint.token,
    );
    try {
      await client.connect();
      return client;
    } catch (e) {
      last = e;
      await client.close();
      if (i + 1 < attempts) await Future<void>.delayed(delay);
    }
  }
  throw BundledCoreUnavailable('无法连接内置 Core：$last');
}

/// Root screen: on supported platforms it starts the Core shipped inside the
/// app and goes straight to chat. [EndpointPage] stays available as the
/// explicit remote mode; unsupported platforms start there directly.
class NekomataHome extends StatefulWidget {
  const NekomataHome({super.key, this.startCore, this.connectCore});

  /// Injection points used by widget tests and custom distributions.
  final Future<BundledCoreSession> Function()? startCore;
  final Future<NmpClientBase> Function(BundledCoreEndpoint)? connectCore;

  @override
  State<NekomataHome> createState() => _NekomataHomeState();
}

class _NekomataHomeState extends State<NekomataHome> {
  BundledCoreSession? _session;
  NmpClientBase? _client;
  bool _manual = !bundledCoreSupported;
  String? _error;

  @override
  void initState() {
    super.initState();
    if (!_manual) _boot();
  }

  Future<void> _boot() async {
    setState(() {
      _error = null;
    });
    BundledCoreSession? started;
    try {
      started = await (widget.startCore ?? startBundledCore)();
      final client = await (widget.connectCore ?? connectBundledCore)(
        started.endpoint,
      );
      if (!mounted) {
        await client.close();
        await started.stop();
        return;
      }
      setState(() {
        _session = started;
        _client = client;
      });
    } catch (e) {
      // A failed attach must not leave a half-started Core behind.
      await started?.stop();
      if (!mounted) return;
      setState(() {
        _error = e.toString();
      });
    }
  }

  @override
  void dispose() {
    _client?.close();
    _session?.stop();
    super.dispose();
  }

  Future<bool> _openUrl(Uri url) async {
    try {
      return await launchUrl(url, mode: LaunchMode.externalApplication);
    } catch (_) {
      return false;
    }
  }

  @override
  Widget build(BuildContext context) {
    final client = _client;
    if (client != null) {
      return CodexShell(
        client: client,
        openUrl: _openUrl,
        chatBuilder: (context, thread, {initialMessage}) => ChatPage(
          key: ValueKey('chat-${thread['id']}'),
          client: client,
          thread: thread,
          openUrl: _openUrl,
          initialMessage: initialMessage,
        ),
        draftChatBuilder: (context, ensureThread, workspacePicker) => ChatPage(
          client: client,
          thread: const {},
          openUrl: _openUrl,
          onCreateThread: ensureThread,
          emptyHeader: workspacePicker,
        ),
      );
    }
    if (_manual) return const EndpointPage();
    return _LaunchScreen(
      error: _error,
      onRetry: _boot,
      onManual: () => setState(() => _manual = true),
    );
  }
}

/// Minimal startup surface: the app starts its own Core, so the first screen
/// is a status line, not a connection form.
class _LaunchScreen extends StatelessWidget {
  const _LaunchScreen({
    required this.error,
    required this.onRetry,
    required this.onManual,
  });

  final String? error;
  final VoidCallback onRetry;
  final VoidCallback onManual;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    return Scaffold(
      body: Center(
        child: FadeSlideIn(
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 520),
            child: Padding(
              padding: const EdgeInsets.all(28),
              child: Column(
                mainAxisSize: MainAxisSize.min,
                children: [
                  Container(
                    width: 44,
                    height: 44,
                    decoration: BoxDecoration(
                      color: NekomataColors.textPrimary,
                      borderRadius: BorderRadius.circular(12),
                      boxShadow: [
                        BoxShadow(
                          color: Colors.black.withValues(alpha: 0.08),
                          blurRadius: 12,
                          offset: const Offset(0, 4),
                        ),
                      ],
                    ),
                    alignment: Alignment.center,
                    child: const Text(
                      'N',
                      style: TextStyle(
                        color: Colors.white,
                        fontSize: 18,
                        fontWeight: FontWeight.w700,
                      ),
                    ),
                  ),
                  const SizedBox(height: 18),
                  const Text(
                    'Nekomata',
                    style: TextStyle(
                      fontSize: 20,
                      fontWeight: FontWeight.w600,
                      letterSpacing: -0.3,
                    ),
                  ),
                  const SizedBox(height: 10),
                  AnimatedSwitcher(
                    duration: const Duration(milliseconds: 220),
                    child: error == null
                        ? Column(
                            key: const ValueKey('launching'),
                            mainAxisSize: MainAxisSize.min,
                            children: [
                              const SizedBox(
                                width: 18,
                                height: 18,
                                child: CircularProgressIndicator(
                                  strokeWidth: 2,
                                ),
                              ),
                              const SizedBox(height: 12),
                              Text(
                                '正在启动内置 Core…',
                                style: TextStyle(
                                  fontSize: 13,
                                  color: scheme.outline,
                                ),
                              ),
                            ],
                          )
                        : Column(
                            key: const ValueKey('launch-error'),
                            mainAxisSize: MainAxisSize.min,
                            children: [
                              Text(
                                '无法启动内置 Core',
                                style: TextStyle(
                                  fontSize: 14,
                                  fontWeight: FontWeight.w600,
                                  color: scheme.error,
                                ),
                              ),
                              const SizedBox(height: 8),
                              Container(
                                width: double.infinity,
                                padding: const EdgeInsets.all(10),
                                decoration: BoxDecoration(
                                  color: NekomataColors.sidebar,
                                  borderRadius: BorderRadius.circular(8),
                                  border: Border.all(
                                    color: NekomataColors.border,
                                  ),
                                ),
                                child: SelectableText(
                                  error!,
                                  style: TextStyle(
                                    fontSize: 11.5,
                                    height: 1.4,
                                    color: scheme.onSurfaceVariant,
                                    fontFamily: 'Consolas',
                                    fontFamilyFallback: const [
                                      'Menlo',
                                      'monospace',
                                    ],
                                  ),
                                ),
                              ),
                              const SizedBox(height: 16),
                              Row(
                                mainAxisAlignment: MainAxisAlignment.center,
                                children: [
                                  FilledButton.icon(
                                    onPressed: onRetry,
                                    icon: const Icon(Icons.refresh, size: 18),
                                    label: const Text('重试'),
                                  ),
                                  const SizedBox(width: 10),
                                  TextButton(
                                    onPressed: onManual,
                                    child: const Text('连接远程 Core'),
                                  ),
                                ],
                              ),
                              const SizedBox(height: 10),
                              Text(
                                '自包含版本应包含内置 Core；源码运行时请先执行 '
                                'scripts/build-app.sh，或设置 NEKOMATA_CORE_BIN。',
                                textAlign: TextAlign.center,
                                style: TextStyle(
                                  fontSize: 11.5,
                                  color: scheme.outline,
                                ),
                              ),
                            ],
                          ),
                  ),
                ],
              ),
            ),
          ),
        ),
      ),
    );
  }
}

