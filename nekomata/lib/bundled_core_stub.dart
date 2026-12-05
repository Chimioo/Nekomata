import 'bundled_core_types.dart';

/// Web and other platforms without process spawning cannot host a Core.
bool get bundledCoreSupported => false;

Future<BundledCoreSession> startBundledCore() async {
  throw BundledCoreUnavailable(
    'This platform cannot launch a bundled Core; connect to a remote Core.',
  );
}
