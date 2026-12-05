import 'dart:async';
import 'dart:convert';
import 'dart:io';
import 'dart:math';

import 'package:flutter/services.dart';

import 'bundled_core_types.dart';

/// Platforms where the UI can host a Core as a child process or Android
/// foreground service. iOS/web are remote-only: iOS forbids spawning bundled
/// executables, and web has no process API.
bool get bundledCoreSupported =>
    Platform.isWindows ||
    Platform.isLinux ||
    Platform.isMacOS ||
    Platform.isAndroid;

const _androidChannel = MethodChannel('app.nekomata/core');

Future<BundledCoreSession> startBundledCore() async {
  if (Platform.isAndroid) return _startAndroidCore();
  if (Platform.isWindows || Platform.isLinux || Platform.isMacOS) {
    return _startDesktopCore();
  }
  throw BundledCoreUnavailable(
    'This platform cannot launch a bundled Core; connect to a remote Core.',
  );
}

/// Port from a `nekomata serve: tcp=127.0.0.1:NNNN` readiness line.
/// Exposed for tests; returns null for unrelated log lines.
int? parseServeTcpPort(String line) {
  final match = RegExp(r'(?:^|\s)tcp=(\S+)\s*$').firstMatch(line.trim());
  if (match == null) return null;
  final uri = Uri.tryParse('tcp://${match.group(1)}');
  final port = uri?.port ?? 0;
  return port > 0 ? port : null;
}

/// Data root for the bundled Core (never the install directory).
///
/// Defaults to the same `~/.nekomata` as the CLI so provider/config edits are
/// shared. `NEKOMATA_HOME` wins (Core convention); `NEKOMATA_SUPPORT_DIR`
/// gives a fully portable/app-private profile.
String bundledCoreSupportDir() {
  final support = Platform.environment['NEKOMATA_SUPPORT_DIR'];
  if (support != null && support.trim().isNotEmpty) {
    return support.trim();
  }
  final home = Platform.environment['NEKOMATA_HOME'];
  if (home != null && home.trim().isNotEmpty) {
    return home.trim();
  }
  return _join(_userHome(), '.nekomata');
}

/// Default working directory exposed to the agent (override with
/// `NEKOMATA_PROJECT`).
String bundledCoreWorkspaceDir() {
  final override = Platform.environment['NEKOMATA_PROJECT'];
  if (override != null && override.trim().isNotEmpty) {
    return override.trim();
  }
  return _join(_userHome(), 'Nekomata');
}

Future<BundledCoreSession> _startAndroidCore() async {
  try {
    final result = await _androidChannel.invokeMapMethod<String, dynamic>(
      'start',
    );
    final port = result?['port'];
    final host = result?['host']?.toString() ?? '127.0.0.1';
    final token = result?['token']?.toString() ?? '';
    if (port is! num || port <= 0) {
      throw BundledCoreUnavailable('Android CoreService returned no port.');
    }
    return BundledCoreSession(
      BundledCoreEndpoint(host: host, port: port.toInt(), token: token),
      // The foreground service intentionally outlives the activity; Android
      // stops it on app teardown/swipe-away as configured by the system.
      onStop: () async {
        try {
          await _androidChannel.invokeMethod<void>('stop');
        } catch (_) {
          // Service may already be gone.
        }
      },
    );
  } on MissingPluginException {
    throw BundledCoreUnavailable(
      'This Android build has no embedded CoreService. Rebuild with '
      'scripts/build-app.sh android.',
    );
  } on PlatformException catch (e) {
    throw BundledCoreUnavailable('Android CoreService failed: ${e.message}');
  }
}

Future<BundledCoreSession> _startDesktopCore() async {
  final support = bundledCoreSupportDir();
  // Share ~/.nekomata with the CLI by default so provider/config edits made
  // in either place are visible to both. Set NEKOMATA_SUPPORT_DIR for an
  // app-private portable profile.
  final home = support;
  final workspace = bundledCoreWorkspaceDir();
  await Directory(home).create(recursive: true);
  await Directory(workspace).create(recursive: true);

  final exe = await _resolveCoreExecutable(support);
  final token = _newToken();
  final process = await Process.start(
    exe,
    [
      'serve',
      '--listen',
      '127.0.0.1:0',
      '--project',
      workspace,
      // The Core exits when this pipe closes, including an abrupt UI exit.
      '--exit-on-stdin-close',
    ],
    workingDirectory: workspace,
    environment: {
      ...Platform.environment,
      'NEKOMATA_HOME': home,
      'NEKOMATA_BOOTSTRAP_TOKEN': token,
    },
  );

  final logs = <String>[];
  void remember(String line) {
    logs.add(line);
    if (logs.length > 80) logs.removeAt(0);
  }

  var exited = false;
  final ready = Completer<int>();
  final stdoutSub = process.stdout
      .transform(utf8.decoder)
      .transform(const LineSplitter())
      .listen((line) {
        remember(line);
        final port = parseServeTcpPort(line);
        if (port != null && !ready.isCompleted) ready.complete(port);
      });
  final stderrSub = process.stderr
      .transform(utf8.decoder)
      .transform(const LineSplitter())
      .listen(remember);
  unawaited(
    process.exitCode.then((code) {
      exited = true;
      if (!ready.isCompleted) {
        ready.completeError(
          BundledCoreUnavailable(
            'Bundled Core exited ($code) before it was ready.\n${logs.join('\n')}',
          ),
        );
      }
    }),
  );

  Future<void> stop() async {
    // Closing stdin is the graceful path: --exit-on-stdin-close makes the
    // Core checkpoint and exit. The kill fallback covers a wedged process.
    try {
      await process.stdin.close();
    } catch (_) {
      // Already closed.
    }
    if (!exited) {
      await process.exitCode.timeout(
        const Duration(seconds: 3),
        onTimeout: () {
          process.kill(ProcessSignal.sigkill);
          return -1;
        },
      );
    }
    await stdoutSub.cancel();
    await stderrSub.cancel();
  }

  try {
    final port = await ready.future.timeout(
      const Duration(seconds: 20),
      onTimeout: () {
        throw BundledCoreUnavailable(
          'Bundled Core did not report a listening port within 20s.\n'
          '${logs.join('\n')}',
        );
      },
    );
    return BundledCoreSession(
      BundledCoreEndpoint(host: '127.0.0.1', port: port, token: token),
      onStop: stop,
    );
  } catch (_) {
    await stop();
    rethrow;
  }
}

Future<String> _resolveCoreExecutable(String support) async {
  final override = Platform.environment['NEKOMATA_CORE_BIN'];
  if (override != null && override.trim().isNotEmpty) {
    final file = File(override.trim());
    if (await file.exists()) return file.path;
    throw BundledCoreUnavailable(
      'NEKOMATA_CORE_BIN does not exist: ${file.path}',
    );
  }

  final name = Platform.isWindows ? 'nekomata_core.exe' : 'nekomata_core';
  final exeDir = File(Platform.resolvedExecutable).parent.path;
  for (final candidate in [
    _join(exeDir, name),
    _join(exeDir, 'core', name),
    _join(exeDir, '..', 'Resources', name),
  ]) {
    final file = File(candidate);
    if (await file.exists()) return file.path;
  }

  final os = Platform.isWindows
      ? 'windows'
      : Platform.isMacOS
      ? 'macos'
      : 'linux';
  final assetKey = 'assets/core/$os/$name';
  final ByteData data;
  try {
    data = await rootBundle.load(assetKey);
  } catch (_) {
    throw BundledCoreUnavailable(
      'Bundled Core is missing ($assetKey). Build the app with '
      'scripts/build-app.sh, or set NEKOMATA_CORE_BIN.',
    );
  }

  // Version the extraction directory by asset length so an app update never
  // has to overwrite a binary that a previous instance still has locked.
  final targetDir = Directory(
    _join(support, 'runtime', 'core', '$os-${data.lengthInBytes}'),
  );
  final target = File(_join(targetDir.path, name));
  if (!await target.exists() || await target.length() != data.lengthInBytes) {
    await targetDir.create(recursive: true);
    final tmp = File('${target.path}.tmp-$pid');
    await tmp.writeAsBytes(
      data.buffer.asUint8List(data.offsetInBytes, data.lengthInBytes),
      flush: true,
    );
    if (await target.exists()) {
      try {
        await target.delete();
      } catch (_) {
        // A running process holds the old file; fall through to rename error
        // and let the caller report a clear message.
      }
    }
    await tmp.rename(target.path);
  }
  if (!Platform.isWindows) {
    await Process.run('chmod', ['755', target.path]);
  }
  // Best-effort GC of older extracted versions (locked running files are
  // skipped; their parent directory is removed on a later launch).
  try {
    await for (final entry in targetDir.parent.list()) {
      if (entry is Directory && entry.path != targetDir.path) {
        final name = entry.path.split(Platform.pathSeparator).last;
        if (name.startsWith('$os-')) {
          try {
            await entry.delete(recursive: true);
          } catch (_) {
            // Still in use by an older instance.
          }
        }
      }
    }
  } catch (_) {
    // Runtime directory disappeared or is not readable.
  }
  return target.path;
}

String _newToken() {
  final random = Random.secure();
  final bytes = List<int>.generate(32, (_) => random.nextInt(256));
  return base64Url.encode(bytes).replaceAll('=', '');
}

String _userHome() {
  final home =
      Platform.environment['HOME'] ??
      Platform.environment['USERPROFILE'] ??
      Directory.systemTemp.path;
  return home;
}

String _join(String a, [String? b, String? c, String? d]) {
  final sep = Platform.pathSeparator;
  final parts = [a, ?b, ?c, ?d];
  return parts
      .map(
        (part) =>
            part.endsWith(sep) ? part.substring(0, part.length - 1) : part,
      )
      .join(sep);
}
