import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:nekomata/bundled_core.dart';
import 'package:nekomata/main.dart';
import 'package:nekomata/nmp_client.dart';

class _FakeClient implements NmpClientBase {
  @override
  Stream<Map<String, dynamic>> get events => const Stream.empty();

  @override
  Future<Map<String, dynamic>> request(
    String method, [
    Map<String, dynamic> params = const {},
  ]) async {
    if (method == 'thread/list') return {'threads': <dynamic>[]};
    return <String, dynamic>{};
  }

  @override
  Future<void> close() async {}
}

void main() {
  testWidgets('endpoint form renders (remote mode)', (tester) async {
    await tester.pumpWidget(MaterialApp(home: const EndpointPage()));
    expect(find.text('Connect to a Core'), findsOneWidget);
    expect(find.text('Connect'), findsOneWidget);
    expect(find.text('Host'), findsOneWidget);
  });

  testWidgets('bundled mode starts the embedded Core and opens chat', (
    tester,
  ) async {
    var stopped = 0;
    await tester.pumpWidget(
      MaterialApp(
        home: NekomataHome(
          startCore: () async => BundledCoreSession(
            const BundledCoreEndpoint(
              host: '127.0.0.1',
              port: 7000,
              token: 'tok',
            ),
            onStop: () async => stopped++,
          ),
          connectCore: (_) async => _FakeClient(),
        ),
      ),
    );
    await tester.pumpAndSettle();
    expect(find.text('我们要做什么？'), findsOneWidget);
    expect(find.text('Connect to a Core'), findsNothing);
    expect(stopped, 0);
  });

  testWidgets('failed attach stops the half-started Core', (tester) async {
    var stopped = 0;
    await tester.pumpWidget(
      MaterialApp(
        home: NekomataHome(
          startCore: () async => BundledCoreSession(
            const BundledCoreEndpoint(
              host: '127.0.0.1',
              port: 7001,
              token: 'tok',
            ),
            onStop: () async => stopped++,
          ),
          connectCore: (_) async => throw BundledCoreUnavailable('no attach'),
        ),
      ),
    );
    await tester.pumpAndSettle();
    expect(find.text('无法启动内置 Core'), findsOneWidget);
    expect(stopped, 1);
  });

  testWidgets('failed bundled start offers retry and remote fallback', (
    tester,
  ) async {
    await tester.pumpWidget(
      MaterialApp(
        home: NekomataHome(
          startCore: () async =>
              throw BundledCoreUnavailable('bundled core missing'),
          connectCore: (_) async => _FakeClient(),
        ),
      ),
    );
    await tester.pumpAndSettle();
    expect(find.text('无法启动内置 Core'), findsOneWidget);
    expect(find.textContaining('bundled core missing'), findsOneWidget);
    await tester.tap(find.text('连接远程 Core'));
    await tester.pumpAndSettle();
    expect(find.text('Connect to a Core'), findsOneWidget);
  });
}
