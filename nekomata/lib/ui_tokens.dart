import 'package:flutter/material.dart';

/// Pure-neutral Codex/ChatGPT desktop palette matching the reference UI:
/// crisp white canvas, cool neutral sidebar/rail, hairline borders, and soft
/// sky-blue user bubbles with zero Material seed tint on neutral surfaces.
class NekomataColors {
  const NekomataColors._();

  static const canvas = Color(0xFFFFFFFF);
  static const sidebar = Color(0xFFF7F7F8);
  static const sidebarHover = Color(0xFFEEEEF0);
  static const sidebarSelected = Color(0xFFE7E9EC);
  static const surfaceSubtle = Color(0xFFF9FAFB);
  static const border = Color(0xFFE6E8EC);
  static const borderSubtle = Color(0xFFEFEFF2);
  static const composerBorder = Color(0xFFDDE1E7);
  static const composerFocusBorder = Color(0xFF93C5FD);

  static const primary = Color(0xFF2563EB);
  static const primarySoft = Color(0xFFEFF6FF);
  static const userBubble = Color(0xFFEAF2FF);
  static const userBubbleBorder = Color(0xFFD5E5FD);

  static const textPrimary = Color(0xFF111827);
  static const textSecondary = Color(0xFF4B5563);
  static const textMuted = Color(0xFF6B7280);
  static const textHint = Color(0xFF9CA3AF);

  static const statusGreen = Color(0xFF16A34A);
  static const statusAmber = Color(0xFFD97706);
  static const statusAmberBg = Color(0xFFFFF7ED);
  static const statusAmberBorder = Color(0xFFFED7AA);
  static const statusRed = Color(0xFFDC2626);
  static const statusRedBg = Color(0xFFFEF2F2);

  // Refined cool indigo-slate accents for chain-of-thought / thinking UI.
  static const thinkingAccent = Color(0xFF4F46E5);
  static const thinkingBg = Color(0xFFF8FAFC);
  static const thinkingBorder = Color(0xFFE2E8F0);
  static const thinkingPillBg = Color(0xFFEEF2FF);
  static const thinkingPillBorder = Color(0xFFC7D2FE);
}

/// Smooth fade + subtle horizontal slide page transition for desktop/mobile.
class NekomataPageTransitionsBuilder extends PageTransitionsBuilder {
  const NekomataPageTransitionsBuilder();

  @override
  Widget buildTransitions<T>(
    PageRoute<T> route,
    BuildContext context,
    Animation<double> animation,
    Animation<double> secondaryAnimation,
    Widget child,
  ) {
    final curved = CurvedAnimation(
      parent: animation,
      curve: Curves.easeOutCubic,
      reverseCurve: Curves.easeInCubic,
    );
    return FadeTransition(
      opacity: curved,
      child: SlideTransition(
        position: Tween<Offset>(
          begin: const Offset(0.025, 0),
          end: Offset.zero,
        ).animate(curved),
        child: child,
      ),
    );
  }
}

/// Subtle entrance animation (fade + slight upward settle) for newly mounted
/// cards, bubbles, and hero sections. Runs once and settles cleanly; when
/// [animate] is false (e.g. historical messages during scroll), renders [child]
/// directly with zero animation overhead.
class FadeSlideIn extends StatefulWidget {
  const FadeSlideIn({
    super.key,
    required this.child,
    this.duration = const Duration(milliseconds: 200),
    this.offsetY = 6.0,
    this.animate = true,
  });

  final Widget child;
  final Duration duration;
  final double offsetY;
  final bool animate;

  @override
  State<FadeSlideIn> createState() => _FadeSlideInState();
}

class _FadeSlideInState extends State<FadeSlideIn>
    with SingleTickerProviderStateMixin {
  AnimationController? _ctrl;
  CurvedAnimation? _curved;
  bool _started = false;

  @override
  void initState() {
    super.initState();
    if (widget.animate) {
      _ctrl = AnimationController(vsync: this, duration: widget.duration);
      _curved = CurvedAnimation(parent: _ctrl!, curve: Curves.easeOutCubic);
    }
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    if (!_started && _ctrl != null) {
      _started = true;
      if (MediaQuery.disableAnimationsOf(context)) {
        _ctrl!.value = 1.0;
      } else {
        _ctrl!.forward();
      }
    }
  }

  @override
  void dispose() {
    _curved?.dispose();
    _ctrl?.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final curved = _curved;
    if (!widget.animate || curved == null) {
      return widget.child;
    }
    return AnimatedBuilder(
      animation: curved,
      builder: (context, child) {
        final t = curved.value;
        return Opacity(
          opacity: t,
          child: Transform.translate(
            offset: Offset(0, (1 - t) * widget.offsetY),
            child: child,
          ),
        );
      },
      child: widget.child,
    );
  }
}

/// Status indicator dot with a smooth glow/scale transition when [active]
/// changes. Uses finite animations so widget tests settle cleanly.
class PulseDot extends StatelessWidget {
  const PulseDot({
    super.key,
    required this.color,
    this.size = 8,
    this.active = false,
  });

  final Color color;
  final double size;
  final bool active;

  @override
  Widget build(BuildContext context) {
    return AnimatedContainer(
      duration: const Duration(milliseconds: 220),
      curve: Curves.easeOutCubic,
      width: size,
      height: size,
      decoration: BoxDecoration(
        color: color,
        shape: BoxShape.circle,
        boxShadow: active
            ? [
                BoxShadow(
                  color: color.withValues(alpha: 0.35),
                  blurRadius: 6,
                  spreadRadius: 1.5,
                ),
              ]
            : const [],
      ),
    );
  }
}

/// Smooth three-dot breathing indicator shown while an assistant message is
/// actively streaming.
class StreamingDots extends StatefulWidget {
  const StreamingDots({super.key, this.color = NekomataColors.primary});

  final Color color;

  @override
  State<StreamingDots> createState() => _StreamingDotsState();
}

class _StreamingDotsState extends State<StreamingDots>
    with SingleTickerProviderStateMixin {
  late final AnimationController _ctrl;

  @override
  void initState() {
    super.initState();
    _ctrl = AnimationController(
      vsync: this,
      duration: const Duration(milliseconds: 1200),
    )..repeat();
  }

  @override
  void dispose() {
    _ctrl.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return AnimatedBuilder(
      animation: _ctrl,
      builder: (context, _) {
        return Row(
          mainAxisSize: MainAxisSize.min,
          children: List.generate(3, (i) {
            final phase = (_ctrl.value - i * 0.18) % 1.0;
            final pulse = phase < 0.5 ? phase * 2 : (1.0 - phase) * 2;
            final opacity = 0.28 + 0.72 * Curves.easeInOut.transform(pulse);
            return Container(
              width: 5,
              height: 5,
              margin: EdgeInsets.only(right: i == 2 ? 0 : 3),
              decoration: BoxDecoration(
                color: widget.color.withValues(alpha: opacity),
                shape: BoxShape.circle,
              ),
            );
          }),
        );
      },
    );
  }
}

/// Soft diagonal sheen sweep over a short status label while [active] is true.
/// Stops its animation controller immediately when [active] becomes false so
/// settled screens incur zero ticker overhead and widget tests settle cleanly.
class ShimmerText extends StatefulWidget {
  const ShimmerText({
    super.key,
    required this.text,
    required this.style,
    this.active = true,
    this.highlightColor = const Color(0xFF818CF8),
    this.maxLines,
    this.overflow,
  });

  final String text;
  final TextStyle style;
  final bool active;
  final Color highlightColor;
  final int? maxLines;
  final TextOverflow? overflow;

  @override
  State<ShimmerText> createState() => _ShimmerTextState();
}

class _ShimmerTextState extends State<ShimmerText>
    with SingleTickerProviderStateMixin {
  AnimationController? _ctrl;

  @override
  void initState() {
    super.initState();
    _syncController();
  }

  @override
  void didUpdateWidget(covariant ShimmerText oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.active != widget.active) {
      _syncController();
    }
  }

  void _syncController() {
    if (widget.active) {
      _ctrl ??= AnimationController(
        vsync: this,
        duration: const Duration(milliseconds: 1600),
      );
      if (!_ctrl!.isAnimating) _ctrl!.repeat();
    } else {
      _ctrl?.stop();
    }
  }

  @override
  void dispose() {
    _ctrl?.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final label = Text(
      widget.text,
      style: widget.style,
      maxLines: widget.maxLines,
      overflow: widget.overflow,
    );
    if (!widget.active ||
        _ctrl == null ||
        MediaQuery.disableAnimationsOf(context)) {
      return label;
    }
    final baseColor = widget.style.color ?? NekomataColors.textSecondary;
    return AnimatedBuilder(
      animation: _ctrl!,
      builder: (context, child) {
        final slide = -1.2 + 2.4 * _ctrl!.value;
        return ShaderMask(
          blendMode: BlendMode.srcIn,
          shaderCallback: (bounds) {
            return LinearGradient(
              begin: Alignment(slide - 0.6, 0),
              end: Alignment(slide + 0.6, 0),
              colors: [baseColor, widget.highlightColor, baseColor],
              stops: const [0.0, 0.5, 1.0],
            ).createShader(bounds);
          },
          child: child,
        );
      },
      child: label,
    );
  }
}

/// Compact response indicator shown between turn start and the first token.
/// Uses finite animations (matching [PulseDot] and [CodexStatusPill]) so
/// idle-waiting screens stay gentle and widget tests settle cleanly.
class WaitingResponseRow extends StatelessWidget {
  const WaitingResponseRow({super.key, this.thinkingMode = false});

  final bool thinkingMode;

  @override
  Widget build(BuildContext context) {
    final accent = thinkingMode
        ? NekomataColors.thinkingAccent
        : NekomataColors.primary;
    return FadeSlideIn(
      offsetY: 4,
      duration: const Duration(milliseconds: 220),
      child: Padding(
        padding: const EdgeInsets.fromLTRB(4, 10, 4, 8),
        child: Row(
          mainAxisSize: MainAxisSize.min,
          children: [
            PulseDot(color: accent, size: 7, active: true),
            const SizedBox(width: 8),
            Text(
              thinkingMode ? '正在启动思考…' : '正在响应…',
              style: const TextStyle(
                fontSize: 12.5,
                fontWeight: FontWeight.w500,
                color: NekomataColors.textMuted,
              ),
            ),
          ],
        ),
      ),
    );
  }
}
