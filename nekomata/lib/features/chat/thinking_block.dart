import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:gpt_markdown/gpt_markdown.dart';

import '../../ui_tokens.dart';
import 'smooth_grow_box.dart';
import 'stream_speed.dart';

/// Formats a thinking duration in milliseconds into a compact human label
/// (`0.8s`, `3.4s`, `1m 05s`). Returns empty string for non-positive durations.
String formatThinkingDuration(int? ms) {
  if (ms == null || ms <= 0) return '';
  if (ms < 100) return '0.1s';
  final seconds = ms / 1000.0;
  if (seconds < 60) {
    return '${seconds.toStringAsFixed(seconds < 10 ? 1 : 0)}s';
  }
  final mins = seconds ~/ 60;
  final rest = (seconds % 60).round();
  return '${mins}m ${rest.toString().padLeft(2, '0')}s';
}

/// Extracts a concise single-line preview from a reasoning chain for display
/// beside the collapsed header.
String thinkingPreviewLine(String text, {int maxChars = 72}) {
  final cleaned = text
      .replaceAll(RegExp(r'[#*`>_~]+'), '')
      .replaceAll(RegExp(r'\s+'), ' ')
      .trim();
  if (cleaned.isEmpty) return '';
  if (cleaned.length <= maxChars) return cleaned;
  return '${cleaned.substring(0, maxChars - 1)}…';
}

/// Chain-of-thought (思维链) display card for both live streaming thinking
/// and completed/replayed reasoning items.
///
/// - While [isStreaming] is true: shows a shimmering header with a live
///   elapsed counter, and renders the live reasoning inside a compact
///   smooth-growing, spring-scrolled viewport with blur-in reveal animation.
/// - When finished: collapses cleanly (keeping content visible while sliding
///   closed) into a compact pill (`已深度思考 · 3.4s`) with zero running
///   tickers, expanding smoothly on tap to show the full Markdown-formatted
///   chain of thought and a copy action.
class ThinkingBlock extends StatefulWidget {
  const ThinkingBlock({
    super.key,
    required this.text,
    required this.expanded,
    required this.onToggle,
    this.isStreaming = false,
    this.durationMs,
    this.startedAt,
    this.charactersPerSecond = 80,
    this.onLinkTap,
  });

  final String text;
  final bool expanded;
  final VoidCallback onToggle;
  final bool isStreaming;
  final int? durationMs;
  final DateTime? startedAt;
  final double charactersPerSecond;
  final Future<void> Function(String url)? onLinkTap;

  @override
  State<ThinkingBlock> createState() => _ThinkingBlockState();
}

class _ThinkingBlockState extends State<ThinkingBlock>
    with TickerProviderStateMixin {
  final SmoothScrollController _viewportScroll = SmoothScrollController();
  Timer? _elapsedTimer;
  final ValueNotifier<int> _liveElapsedMs = ValueNotifier<int>(0);
  bool _userScrolledViewport = false;

  late final AnimationController _expandCtrl;
  late final CurvedAnimation _heightAnim;
  late final CurvedAnimation _opacityAnim;

  final SpringScrollFollower _viewportSpring = SpringScrollFollower(
    omega: 8.0,
    maxOmega: 16.0,
    adaptiveGapStart: 48.0,
    adaptiveGapSpan: 160.0,
  );

  bool _useCompactViewport = false;
  bool _didInitMotion = false;

  @override
  void initState() {
    super.initState();
    _useCompactViewport = widget.isStreaming;
    _expandCtrl = AnimationController(
      vsync: this,
      duration: const Duration(milliseconds: 300),
      reverseDuration: const Duration(milliseconds: 260),
      value: widget.expanded && !widget.isStreaming ? 1.0 : 0.0,
    );
    _heightAnim = CurvedAnimation(
      parent: _expandCtrl,
      curve: Curves.easeOutCubic,
      reverseCurve: Curves.easeInCubic,
    );
    _opacityAnim = CurvedAnimation(
      parent: _expandCtrl,
      curve: const Interval(0.15, 1.0, curve: Curves.easeOut),
      reverseCurve: const Interval(0.0, 0.75, curve: Curves.easeIn),
    );
    _expandCtrl.addStatusListener((status) {
      if (status == AnimationStatus.dismissed && mounted) {
        if (!widget.isStreaming && _useCompactViewport) {
          _useCompactViewport = false;
        }
        setState(() {});
      }
    });
    _syncElapsedTimer();
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    if (!_didInitMotion) {
      _didInitMotion = true;
      if (widget.expanded && widget.isStreaming) {
        if (MediaQuery.disableAnimationsOf(context)) {
          _expandCtrl.value = 1.0;
        } else {
          _expandCtrl.forward();
        }
      }
    }
  }

  @override
  void didUpdateWidget(covariant ThinkingBlock oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.isStreaming != widget.isStreaming ||
        oldWidget.startedAt != widget.startedAt) {
      _syncElapsedTimer();
    }

    if (widget.isStreaming) {
      _useCompactViewport = true;
    } else if (widget.expanded) {
      _useCompactViewport = false;
    }
    // When !widget.isStreaming && !widget.expanded, keep _useCompactViewport
    // as-is until _expandCtrl reaches dismissed so auto-collapse glides
    // smoothly from <=220px to 0 without exploding to full height mid-collapse.

    if (widget.expanded != oldWidget.expanded) {
      if (MediaQuery.disableAnimationsOf(context)) {
        _expandCtrl.value = widget.expanded ? 1.0 : 0.0;
        if (!widget.expanded && !widget.isStreaming) {
          _useCompactViewport = false;
        }
      } else if (widget.expanded) {
        _expandCtrl.forward();
      } else {
        _expandCtrl.reverse();
      }
    }

    if (widget.isStreaming &&
        widget.expanded &&
        widget.text.length > oldWidget.text.length &&
        !_userScrolledViewport) {
      _startViewportScrollFollow();
    }
    if (!widget.isStreaming && oldWidget.isStreaming) {
      _userScrolledViewport = false;
      _stopViewportScrollFollow();
    }
  }

  void _syncElapsedTimer() {
    _elapsedTimer?.cancel();
    _elapsedTimer = null;
    if (widget.isStreaming && widget.startedAt != null) {
      _liveElapsedMs.value =
          DateTime.now().difference(widget.startedAt!).inMilliseconds;
      _elapsedTimer = Timer.periodic(const Duration(milliseconds: 100), (_) {
        if (!mounted || !widget.isStreaming || widget.startedAt == null) {
          _elapsedTimer?.cancel();
          _elapsedTimer = null;
          return;
        }
        _liveElapsedMs.value =
            DateTime.now().difference(widget.startedAt!).inMilliseconds;
      });
    }
  }

  void _startViewportScrollFollow() {
    if (!mounted ||
        !widget.isStreaming ||
        !widget.expanded ||
        _userScrolledViewport) {
      return;
    }
    _viewportScroll.startSpringFollow(
      vsync: this,
      spring: _viewportSpring,
      keepAlive: () =>
          mounted &&
          widget.isStreaming &&
          widget.expanded &&
          !_userScrolledViewport,
      onUserInterrupt: () {
        _userScrolledViewport = true;
      },
      idleFramesBeforeStop: 6,
    );
  }

  void _stopViewportScrollFollow() {
    _viewportScroll.stopSpringFollow();
    _viewportSpring.reset();
  }

  @override
  void dispose() {
    _elapsedTimer?.cancel();
    _viewportScroll.stopSpringFollow();
    _heightAnim.dispose();
    _opacityAnim.dispose();
    _expandCtrl.dispose();
    _liveElapsedMs.dispose();
    _viewportScroll.dispose();
    super.dispose();
  }

  int? _effectiveDurationMs(int liveMs) {
    if (widget.isStreaming) {
      return liveMs > 0 ? liveMs : widget.durationMs;
    }
    return widget.durationMs ?? (liveMs > 0 ? liveMs : null);
  }

  @override
  Widget build(BuildContext context) {
    final preview = !widget.expanded && !widget.isStreaming
        ? thinkingPreviewLine(widget.text)
        : '';

    const thinkingTextStyle = TextStyle(
      fontSize: 12.5,
      height: 1.58,
      color: NekomataColors.textSecondary,
    );

    final showBody = widget.expanded || !_expandCtrl.isDismissed;

    return Padding(
      padding: const EdgeInsets.only(top: 4, bottom: 4),
      child: AnimatedContainer(
        duration: const Duration(milliseconds: 220),
        curve: Curves.easeOutCubic,
        decoration: BoxDecoration(
          color: widget.expanded || widget.isStreaming
              ? NekomataColors.thinkingBg
              : Colors.transparent,
          borderRadius: BorderRadius.circular(11),
          border: Border.all(
            color: widget.isStreaming
                ? NekomataColors.thinkingPillBorder
                : (widget.expanded
                      ? NekomataColors.thinkingBorder
                      : NekomataColors.borderSubtle),
          ),
        ),
        child: Column(
          crossAxisAlignment: CrossAxisAlignment.stretch,
          mainAxisSize: MainAxisSize.min,
          children: [
            InkWell(
              key: const ValueKey('thinking-header'),
              onTap: widget.onToggle,
              borderRadius: BorderRadius.circular(10),
              hoverColor: NekomataColors.sidebarHover.withValues(alpha: 0.65),
              child: Padding(
                padding: const EdgeInsets.symmetric(
                  horizontal: 10,
                  vertical: 7,
                ),
                child: Row(
                  children: [
                    _ThinkingLeadingIcon(active: widget.isStreaming),
                    const SizedBox(width: 7),
                    if (widget.isStreaming)
                      ShimmerText(
                        text: '正在深度思考',
                        active: true,
                        highlightColor: NekomataColors.thinkingAccent,
                        style: const TextStyle(
                          fontSize: 12,
                          fontWeight: FontWeight.w600,
                          color: NekomataColors.textSecondary,
                        ),
                      )
                    else
                      const Text(
                        '已深度思考',
                        style: TextStyle(
                          fontSize: 12,
                          fontWeight: FontWeight.w600,
                          color: NekomataColors.textSecondary,
                        ),
                      ),
                    ValueListenableBuilder<int>(
                      valueListenable: _liveElapsedMs,
                      builder: (context, liveMs, _) {
                        final durLabel = formatThinkingDuration(
                          _effectiveDurationMs(liveMs),
                        );
                        if (durLabel.isEmpty) return const SizedBox.shrink();
                        return Padding(
                          padding: const EdgeInsets.only(left: 6),
                          child: Text(
                            widget.isStreaming ? durLabel : '· $durLabel',
                            style: const TextStyle(
                              fontSize: 11.5,
                              color: NekomataColors.textMuted,
                              fontFeatures: [FontFeature.tabularFigures()],
                            ),
                          ),
                        );
                      },
                    ),
                    if (widget.isStreaming) ...[
                      const SizedBox(width: 8),
                      const StreamingDots(color: NekomataColors.thinkingAccent),
                    ],
                    if (preview.isNotEmpty) ...[
                      const SizedBox(width: 10),
                      Expanded(
                        child: Text(
                          preview,
                          maxLines: 1,
                          overflow: TextOverflow.ellipsis,
                          style: const TextStyle(
                            fontSize: 11.5,
                            color: NekomataColors.textHint,
                          ),
                        ),
                      ),
                    ] else
                      const Spacer(),
                    AnimatedRotation(
                      turns: widget.expanded ? 0.5 : 0.0,
                      duration: const Duration(milliseconds: 220),
                      curve: Curves.easeOutCubic,
                      child: const Icon(
                        Icons.expand_more,
                        size: 16,
                        color: NekomataColors.textHint,
                      ),
                    ),
                  ],
                ),
              ),
            ),
            if (showBody)
              AnimatedBuilder(
                animation: _expandCtrl,
                builder: (context, child) => ClipRect(
                  child: Align(
                    alignment: Alignment.topCenter,
                    heightFactor: _heightAnim.value.clamp(0.0, 1.0),
                    child: FadeTransition(opacity: _opacityAnim, child: child),
                  ),
                ),
                child: Padding(
                  padding: const EdgeInsets.fromLTRB(12, 0, 12, 10),
                  child: Container(
                    padding: const EdgeInsets.only(left: 11, top: 2),
                    decoration: BoxDecoration(
                      border: Border(
                        left: BorderSide(
                          color: widget.isStreaming
                              ? NekomataColors.thinkingAccent.withValues(
                                  alpha: 0.55,
                                )
                              : NekomataColors.thinkingBorder,
                          width: 2.2,
                        ),
                      ),
                    ),
                    child: Column(
                      crossAxisAlignment: CrossAxisAlignment.stretch,
                      mainAxisSize: MainAxisSize.min,
                      children: [
                        if (_useCompactViewport)
                          ConstrainedBox(
                            constraints: const BoxConstraints(maxHeight: 220),
                            child:
                                NotificationListener<ScrollMetricsNotification>(
                                  onNotification: (n) {
                                    if (widget.isStreaming &&
                                        widget.expanded &&
                                        !_userScrolledViewport &&
                                        (n.metrics.maxScrollExtent -
                                                n.metrics.pixels) >
                                            0.5) {
                                      _startViewportScrollFollow();
                                    }
                                    return false;
                                  },
                                  child: NotificationListener<ScrollNotification>(
                                    onNotification: (n) {
                                      if (n is ScrollUpdateNotification &&
                                          n.dragDetails != null) {
                                        final gap =
                                            n.metrics.maxScrollExtent -
                                            n.metrics.pixels;
                                        if (((n.scrollDelta ?? 0) < 0 ||
                                                gap > 24) &&
                                            !_userScrolledViewport) {
                                          _userScrolledViewport = true;
                                          _stopViewportScrollFollow();
                                        } else if ((n.scrollDelta ?? 0) > 0 &&
                                            gap <= 16 &&
                                            _userScrolledViewport) {
                                          _userScrolledViewport = false;
                                          _startViewportScrollFollow();
                                        }
                                      } else if (n is ScrollUpdateNotification &&
                                          (n.scrollDelta ?? 0) > 0 &&
                                          (n.metrics.maxScrollExtent -
                                                  n.metrics.pixels) <=
                                              16 &&
                                          _userScrolledViewport &&
                                          !_viewportScroll.isSpringFollowing) {
                                        _userScrolledViewport = false;
                                        _startViewportScrollFollow();
                                      }
                                      return false;
                                    },
                                    child: Stack(
                                      children: [
                                        SingleChildScrollView(
                                          controller: _viewportScroll,
                                          physics:
                                              const ClampingScrollPhysics(),
                                          child: SmoothGrowBox(
                                            active: widget.isStreaming,
                                            omega: 15.0,
                                            maxAnimatedHeight: 220.0,
                                            child: GptMarkdown(
                                              widget.text,
                                              style: thinkingTextStyle,
                                              animation:
                                                  GptMarkdownAnimation.blurIn,
                                              blockAnimation:
                                                  GptMarkdownBlockAnimation
                                                      .growIn,
                                              isStreaming: widget.isStreaming,
                                              charactersPerSecond:
                                                  widget.charactersPerSecond,
                                              revealFadeSeconds: 0.36,
                                              blockAnimationDuration:
                                                  const Duration(
                                                    milliseconds: 240,
                                                  ),
                                              blockAnimationCurve:
                                                  Curves.easeOutCubic,
                                              onLinkTap:
                                                  widget.onLinkTap == null
                                                  ? null
                                                  : (url, _) =>
                                                        widget.onLinkTap!(url),
                                            ),
                                          ),
                                        ),
                                        Positioned(
                                          top: 0,
                                          left: 0,
                                          right: 0,
                                          height: 22,
                                          child: IgnorePointer(
                                            child: ListenableBuilder(
                                              listenable: _viewportScroll,
                                              builder: (context, child) {
                                                final offset =
                                                    _viewportScroll.hasClients
                                                    ? _viewportScroll.offset
                                                    : 0.0;
                                                final strength = (offset / 18.0)
                                                    .clamp(0.0, 1.0);
                                                return Opacity(
                                                  opacity: strength,
                                                  child: child,
                                                );
                                              },
                                              child: DecoratedBox(
                                                decoration: BoxDecoration(
                                                  gradient: LinearGradient(
                                                    begin: Alignment.topCenter,
                                                    end: Alignment.bottomCenter,
                                                    colors: [
                                                      NekomataColors.thinkingBg,
                                                      NekomataColors.thinkingBg
                                                          .withValues(
                                                            alpha: 0.0,
                                                          ),
                                                    ],
                                                  ),
                                                ),
                                              ),
                                            ),
                                          ),
                                        ),
                                      ],
                                    ),
                                  ),
                                ),
                          )
                        else ...[
                          SelectionArea(
                            child: GptMarkdown(
                              widget.text,
                              style: thinkingTextStyle,
                              animation: GptMarkdownAnimation.none,
                              isStreaming: false,
                              onLinkTap: widget.onLinkTap == null
                                  ? null
                                  : (url, _) => widget.onLinkTap!(url),
                            ),
                          ),
                          if (widget.text.trim().isNotEmpty)
                            Padding(
                              padding: const EdgeInsets.only(top: 6),
                              child: Align(
                                alignment: Alignment.centerLeft,
                                child: InkWell(
                                  onTap: () {
                                    Clipboard.setData(
                                      ClipboardData(text: widget.text),
                                    );
                                    ScaffoldMessenger.of(context).showSnackBar(
                                      const SnackBar(
                                        content: Text('已复制思维链内容'),
                                        duration: Duration(milliseconds: 1200),
                                      ),
                                    );
                                  },
                                  borderRadius: BorderRadius.circular(6),
                                  child: const Padding(
                                    padding: EdgeInsets.symmetric(
                                      horizontal: 4,
                                      vertical: 2,
                                    ),
                                    child: Row(
                                      mainAxisSize: MainAxisSize.min,
                                      children: [
                                        Icon(
                                          Icons.copy_outlined,
                                          size: 12.5,
                                          color: NekomataColors.textHint,
                                        ),
                                        SizedBox(width: 4),
                                        Text(
                                          '复制思维链',
                                          style: TextStyle(
                                            fontSize: 11,
                                            color: NekomataColors.textHint,
                                          ),
                                        ),
                                      ],
                                    ),
                                  ),
                                ),
                              ),
                            ),
                        ],
                      ],
                    ),
                  ),
                ),
              ),
          ],
        ),
      ),
    );
  }
}

class _ThinkingLeadingIcon extends StatelessWidget {
  const _ThinkingLeadingIcon({required this.active});

  final bool active;

  @override
  Widget build(BuildContext context) {
    return AnimatedContainer(
      duration: const Duration(milliseconds: 220),
      curve: Curves.easeOutCubic,
      width: 20,
      height: 20,
      decoration: BoxDecoration(
        color: active
            ? NekomataColors.thinkingPillBg
            : NekomataColors.surfaceSubtle,
        borderRadius: BorderRadius.circular(6),
      ),
      child: Icon(
        Icons.psychology_outlined,
        size: 13.5,
        color: active ? NekomataColors.thinkingAccent : NekomataColors.textMuted,
      ),
    );
  }
}
