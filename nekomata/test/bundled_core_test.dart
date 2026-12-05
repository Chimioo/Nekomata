import 'dart:io';

import 'package:flutter_test/flutter_test.dart';
import 'package:nekomata/bundled_core_io.dart';

void main() {
  group('bundled desktop core', () {
    test('parses the serve readiness line', () {
      expect(parseServeTcpPort('nekomata serve: tcp=127.0.0.1:61234'), 61234);
      expect(parseServeTcpPort('nekomata serve: tcp=[::1]:7788'), 7788);
      expect(parseServeTcpPort('nekomata serve: tcp=127.0.0.1:oops'), isNull);
      expect(parseServeTcpPort('noise static pubkey=abc'), isNull);
    });

    test('workspace override has a usable fallback', () {
      final dir = bundledCoreWorkspaceDir();
      expect(dir, isNotEmpty);
      if (!Platform.isWindows) {
        expect(dir, startsWith('/'));
      }
    });
  });
}
