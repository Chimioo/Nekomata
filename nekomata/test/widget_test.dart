import 'package:flutter_test/flutter_test.dart';
import 'package:nekomata/main.dart';

void main() {
  testWidgets('endpoint form renders', (tester) async {
    await tester.pumpWidget(const NekomataApp());
    expect(find.text('Connect to a Core'), findsOneWidget);
    expect(find.text('Connect'), findsOneWidget);
    expect(find.text('Host'), findsOneWidget);
  });
}
