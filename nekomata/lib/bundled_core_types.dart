/// A loopback endpoint exposed by an app-bundled Core.
class BundledCoreEndpoint {
  const BundledCoreEndpoint({
    required this.host,
    required this.port,
    required this.token,
  });

  final String host;
  final int port;

  /// Per-boot UI bootstrap token. Empty means the Core runs without one
  /// (remote/dev builds); the bundled app always mints a token.
  final String token;

  @override
  String toString() => '$host:$port';
}

/// Owns the bundled Core process for the lifetime of the UI.
class BundledCoreSession {
  BundledCoreSession(this.endpoint, {this.onStop});

  final BundledCoreEndpoint endpoint;
  final Future<void> Function()? onStop;

  Future<void> stop() async {
    await onStop?.call();
  }
}

/// Raised when the platform cannot launch an embedded Core or the binary is
/// missing/stale. The UI falls back to the manual "connect to remote" page.
class BundledCoreUnavailable implements Exception {
  BundledCoreUnavailable(this.message);

  final String message;

  @override
  String toString() => message;
}
