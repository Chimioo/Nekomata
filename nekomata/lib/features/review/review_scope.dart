import 'package:flutter/widgets.dart';

import 'diff_model.dart';

/// Exposes the right-side Review panel state and toggle callback from
/// [CodexShell] down to [ChatPage] without changing `chatBuilder`'s signature.
class ReviewPanelScope extends InheritedWidget {
  const ReviewPanelScope({
    super.key,
    required this.isOpen,
    required this.diff,
    required this.loading,
    required this.onToggle,
    required this.onRefresh,
    required super.child,
  });

  final bool isOpen;
  final ReviewDiffResult? diff;
  final bool loading;
  final VoidCallback onToggle;
  final VoidCallback onRefresh;

  static ReviewPanelScope? maybeOf(BuildContext context) {
    return context.dependOnInheritedWidgetOfExactType<ReviewPanelScope>();
  }

  @override
  bool updateShouldNotify(ReviewPanelScope oldWidget) {
    return isOpen != oldWidget.isOpen ||
        loading != oldWidget.loading ||
        diff != oldWidget.diff;
  }
}
