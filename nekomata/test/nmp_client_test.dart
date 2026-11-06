import 'package:flutter_test/flutter_test.dart';
import 'package:nekomata/nmp_client.dart';

void main() {
  group('NmpClient TLS scope', () {
    test('TCP+TLS fails closed instead of silently plaintext', () async {
      final client = NmpClient(host: '127.0.0.1', port: 1, tls: true);
      await expectLater(
        client.connect(),
        throwsA(isA<UnsupportedError>()),
      );
    });
  });
}
