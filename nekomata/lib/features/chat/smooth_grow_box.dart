import 'package:flutter/rendering.dart';
import 'package:flutter/scheduler.dart';
import 'package:flutter/widgets.dart';

import 'stream_speed.dart';

/// A [ScrollController] that supports driving continuous spring-follow
/// auto-scrolling through a native [ScrollActivity] (`_SpringFollowScrollActivity`),
/// avoiding per-frame `jumpTo` notification storms and letting user wheel/drag
/// gestures interrupt auto-following on the very first event without fighting.
class SmoothScrollController extends ScrollController {
  SmoothScrollController({
    super.initialScrollOffset,
    super.keepScrollOffset,
    super.debugLabel,
  });

  @override
  ScrollPosition createScrollPosition(
    ScrollPhysics physics,
    ScrollContext context,
    ScrollPosition? oldPosition,
  ) {
    return _SmoothScrollPosition(
      physics: physics,
      context: context,
      initialPixels: initialScrollOffset,
      keepScrollOffset: keepScrollOffset,
      oldPosition: oldPosition,
      debugLabel: debugLabel,
    );
  }

  /// Whether any attached position is currently driven by a spring-follow
  /// activity.
  bool get isSpringFollowing {
    for (final pos in positions) {
      if (pos is _SmoothScrollPosition && pos.isSpringFollowing) {
        return true;
      }
    }
    return false;
  }

  /// Starts (or keeps warm) a native critically-damped spring-follow activity
  /// on the attached scroll position.
  void startSpringFollow({
    required TickerProvider vsync,
    required SpringScrollFollower spring,
    required bool Function() keepAlive,
    VoidCallback? onUserInterrupt,
    VoidCallback? onSettled,
    int idleFramesBeforeStop = 8,
  }) {
    if (!hasClients) return;
    final pos = position;
    if (pos is _SmoothScrollPosition) {
      pos.startSpringFollow(
        vsync: vsync,
        spring: spring,
        keepAlive: keepAlive,
        onUserInterrupt: onUserInterrupt,
        onSettled: onSettled,
        idleFramesBeforeStop: idleFramesBeforeStop,
      );
    }
  }

  /// Stops an active spring-follow activity programmatically without firing
  /// `onUserInterrupt`.
  void stopSpringFollow() {
    for (final pos in positions) {
      if (pos is _SmoothScrollPosition) {
        pos.stopSpringFollow();
      }
    }
  }
}

class _SmoothScrollPosition extends ScrollPositionWithSingleContext {
  _SmoothScrollPosition({
    required super.physics,
    required super.context,
    super.initialPixels,
    super.keepScrollOffset,
    super.oldPosition,
    super.debugLabel,
  });

  _SpringFollowScrollActivity? _springActivity;

  bool get isSpringFollowing =>
      _springActivity != null && identical(activity, _springActivity);

  void startSpringFollow({
    required TickerProvider vsync,
    required SpringScrollFollower spring,
    required bool Function() keepAlive,
    VoidCallback? onUserInterrupt,
    VoidCallback? onSettled,
    required int idleFramesBeforeStop,
  }) {
    if (isSpringFollowing) {
      _springActivity!
        ..keepAlive = keepAlive
        ..onUserInterrupt = onUserInterrupt
        ..onSettled = onSettled
        ..resetIdleCounter();
      return;
    }
    final nextActivity = _SpringFollowScrollActivity(
      this,
      spring,
      vsync: vsync,
      keepAlive: keepAlive,
      onUserInterrupt: onUserInterrupt,
      onSettled: onSettled,
      idleFramesBeforeStop: idleFramesBeforeStop,
    );
    _springActivity = nextActivity;
    beginActivity(nextActivity);
  }

  void stopSpringFollow() {
    if (isSpringFollowing) {
      _springActivity!.markProgrammaticStop();
      _springActivity = null;
      goIdle();
    }
  }

  @override
  void pointerScroll(double delta) {
    if (delta < 0 && isSpringFollowing) {
      _springActivity!.notifyUserInterrupt();
      _springActivity = null;
    }
    super.pointerScroll(delta);
  }

  @override
  void absorb(ScrollPosition other) {
    if (other is _SmoothScrollPosition) {
      other._springActivity?.markProgrammaticStop();
      other._springActivity = null;
    }
    super.absorb(other);
  }

  @override
  void dispose() {
    _springActivity?.markProgrammaticStop();
    _springActivity = null;
    super.dispose();
  }
}

class _SpringFollowScrollActivity extends ScrollActivity {
  _SpringFollowScrollActivity(
    super.delegate,
    this._spring, {
    required TickerProvider vsync,
    required this.keepAlive,
    this.onUserInterrupt,
    this.onSettled,
    required this.idleFramesBeforeStop,
  }) {
    _ticker = vsync.createTicker(_onTick)..start();
  }

  final SpringScrollFollower _spring;
  bool Function() keepAlive;
  VoidCallback? onUserInterrupt;
  VoidCallback? onSettled;
  final int idleFramesBeforeStop;

  late final Ticker _ticker;
  Duration? _lastElapsed;
  int _idleFrames = 0;
  bool _stoppedProgrammatically = false;
  bool _userInterruptNotified = false;
  bool _disposed = false;

  @override
  bool get isScrolling => true;

  @override
  bool get shouldIgnorePointer => false;

  @override
  double get velocity => _spring.velocity;

  void resetIdleCounter() {
    _idleFrames = 0;
  }

  void markProgrammaticStop() {
    _stoppedProgrammatically = true;
  }

  void notifyUserInterrupt() {
    _stoppedProgrammatically = true;
    if (!_userInterruptNotified) {
      _userInterruptNotified = true;
      onUserInterrupt?.call();
    }
  }

  void _onTick(Duration elapsed) {
    final prev = _lastElapsed;
    _lastElapsed = elapsed;
    if (prev == null || _disposed) return;

    final rawDt = (elapsed - prev).inMicroseconds / 1e6;
    if (rawDt <= 0) return;
    final dt = rawDt.clamp(0.0, 0.033);

    final pos = delegate as ScrollPosition;
    if (!pos.hasPixels || !pos.hasContentDimensions) return;

    final current = pos.pixels;
    final target = pos.maxScrollExtent;

    if (!_spring.isSettled(current, target)) {
      _idleFrames = 0;
      final next = _spring.step(current: current, target: target, dt: dt);
      final clamped = next.clamp(pos.minScrollExtent, pos.maxScrollExtent);
      if ((clamped - current).abs() > 0.01) {
        delegate.setPixels(clamped);
      }
      return;
    }

    if (keepAlive()) {
      _idleFrames = 0;
      return;
    }

    _idleFrames++;
    if (_idleFrames >= idleFramesBeforeStop) {
      _stoppedProgrammatically = true;
      _spring.reset();
      onSettled?.call();
      delegate.goIdle();
    }
  }

  @override
  void dispose() {
    _disposed = true;
    if (_ticker.isActive) {
      _ticker.stop();
    }
    _ticker.dispose();
    if (!_stoppedProgrammatically && !_userInterruptNotified) {
      _userInterruptNotified = true;
      onUserInterrupt?.call();
    }
    super.dispose();
  }
}

/// Continuously interpolates a streaming child's vertical height using a
/// critically-damped spring so discrete line wraps and block insertions glide
/// smoothly instead of shoving surrounding content in ~22px steps.
///
/// Layout sizing happens directly on [_RenderSmoothGrowBox] on each vsync tick
/// without triggering widget rebuilds (`setState`).
class SmoothGrowBox extends StatefulWidget {
  const SmoothGrowBox({
    super.key,
    required this.child,
    this.active = true,
    this.omega = 16.0,
    this.settleOmega = 24.0,
    this.maxAnimatedHeight,
  });

  final Widget child;

  /// Whether new height changes should be spring-smoothed. When false, any
  /// in-flight growth finishes swiftly at [settleOmega] and further static
  /// layouts snap immediately.
  final bool active;

  /// Base natural angular frequency while [active] is true.
  final double omega;

  /// Faster settling angular frequency once [active] becomes false.
  final double settleOmega;

  /// Optional height ceiling above which [SmoothGrowBox] passes through the
  /// child's natural height immediately (e.g., once a bounded scroll viewport
  /// takes over).
  final double? maxAnimatedHeight;

  @override
  State<SmoothGrowBox> createState() => _SmoothGrowBoxState();
}

class _SmoothGrowBoxState extends State<SmoothGrowBox>
    with SingleTickerProviderStateMixin {
  late final Ticker _ticker;
  Duration? _lastElapsed;
  late SpringScrollFollower _spring;
  _RenderSmoothGrowBox? _renderObj;
  bool _disableAnimations = false;

  @override
  void initState() {
    super.initState();
    _spring = SpringScrollFollower(omega: widget.omega);
    _ticker = createTicker(_onTick);
  }

  @override
  void didChangeDependencies() {
    super.didChangeDependencies();
    final disabled = MediaQuery.disableAnimationsOf(context);
    if (disabled != _disableAnimations) {
      _disableAnimations = disabled;
      if (disabled) {
        _stopTicking();
        _renderObj?.snapImmediate();
      }
    }
  }

  @override
  void didUpdateWidget(covariant SmoothGrowBox oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.omega != widget.omega ||
        oldWidget.settleOmega != widget.settleOmega ||
        oldWidget.active != widget.active) {
      final targetOmega = widget.active ? widget.omega : widget.settleOmega;
      if (_spring.omega != targetOmega) {
        final v = _spring.velocity;
        _spring = SpringScrollFollower(omega: targetOmega);
        if (v == 0) _spring.reset();
      }
    }
    if (!widget.active && oldWidget.active && (_renderObj?._animating ?? false)) {
      _startTicking();
    }
  }

  void _startTicking() {
    if (_disableAnimations || _ticker.isActive) return;
    _lastElapsed = null;
    _ticker.start();
  }

  void _stopTicking() {
    if (_ticker.isActive) {
      _ticker.stop();
    }
    _lastElapsed = null;
    _spring.reset();
  }

  void _onTick(Duration elapsed) {
    final prev = _lastElapsed;
    _lastElapsed = elapsed;
    if (prev == null) return;
    final dt = (elapsed - prev).inMicroseconds / 1e6;
    if (dt <= 0) return;

    final ro = _renderObj;
    if (!mounted || ro == null || _disableAnimations) {
      _stopTicking();
      return;
    }

    final target = ro._targetHeight;
    final current = ro._currentHeight;
    if (_spring.isSettled(current, target)) {
      ro._currentHeight = target;
      ro._animating = false;
      _stopTicking();
      ro.markNeedsLayout();
      return;
    }

    final next = _spring.step(current: current, target: target, dt: dt);
    if (_spring.isSettled(next, target)) {
      ro._currentHeight = target;
      ro._animating = false;
      _stopTicking();
    } else {
      ro._currentHeight = next;
    }
    ro.markNeedsLayout();
  }

  @override
  void dispose() {
    _renderObj = null;
    _ticker.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final effectiveActive = widget.active && !_disableAnimations;
    return _SmoothGrowRenderObjectWidget(
      active: effectiveActive,
      disableAnimations: _disableAnimations,
      maxAnimatedHeight: widget.maxAnimatedHeight,
      onAttach: (ro) => _renderObj = ro,
      onNeedsTick: _startTicking,
      onResetSpring: _stopTicking,
      child: widget.child,
    );
  }
}

class _SmoothGrowRenderObjectWidget extends SingleChildRenderObjectWidget {
  const _SmoothGrowRenderObjectWidget({
    required this.active,
    required this.disableAnimations,
    required this.maxAnimatedHeight,
    required this.onAttach,
    required this.onNeedsTick,
    required this.onResetSpring,
    required super.child,
  });

  final bool active;
  final bool disableAnimations;
  final double? maxAnimatedHeight;
  final ValueSetter<_RenderSmoothGrowBox?> onAttach;
  final VoidCallback onNeedsTick;
  final VoidCallback onResetSpring;

  @override
  _RenderSmoothGrowBox createRenderObject(BuildContext context) {
    final ro = _RenderSmoothGrowBox(
      active,
      disableAnimations,
      maxAnimatedHeight,
      onNeedsTick: onNeedsTick,
      onResetSpring: onResetSpring,
    );
    onAttach(ro);
    return ro;
  }

  @override
  void updateRenderObject(
    BuildContext context,
    _RenderSmoothGrowBox renderObject,
  ) {
    onAttach(renderObject);
    renderObject
      ..active = active
      ..disableAnimations = disableAnimations
      ..maxAnimatedHeight = maxAnimatedHeight
      ..onNeedsTick = onNeedsTick
      ..onResetSpring = onResetSpring;
  }

  @override
  void didUnmountRenderObject(_RenderSmoothGrowBox renderObject) {
    onAttach(null);
    super.didUnmountRenderObject(renderObject);
  }
}

class _RenderSmoothGrowBox extends RenderProxyBox {
  _RenderSmoothGrowBox(
    this._active,
    this._disableAnimations,
    this._maxAnimatedHeight, {
    required this.onNeedsTick,
    required this.onResetSpring,
  });

  bool _active;
  bool get active => _active;
  set active(bool value) {
    if (_active == value) return;
    _active = value;
  }

  bool _disableAnimations;
  bool get disableAnimations => _disableAnimations;
  set disableAnimations(bool value) {
    if (_disableAnimations == value) return;
    _disableAnimations = value;
    if (value) snapImmediate();
  }

  double? _maxAnimatedHeight;
  double? get maxAnimatedHeight => _maxAnimatedHeight;
  set maxAnimatedHeight(double? value) {
    if (_maxAnimatedHeight == value) return;
    _maxAnimatedHeight = value;
    markNeedsLayout();
  }

  VoidCallback onNeedsTick;
  VoidCallback onResetSpring;

  bool _hasLaidOut = false;
  double _lastMaxWidth = -1;
  double _currentHeight = 0;
  double _targetHeight = 0;
  bool _animating = false;

  final LayerHandle<ClipRectLayer> _clipRectLayer =
      LayerHandle<ClipRectLayer>();

  void snapImmediate() {
    if (!_hasLaidOut) return;
    _currentHeight = _targetHeight;
    _animating = false;
    markNeedsLayout();
  }

  @override
  void performLayout() {
    final c = child;
    if (c == null) {
      size = constraints.smallest;
      return;
    }

    c.layout(constraints, parentUsesSize: true);
    final naturalH = c.size.height;
    final boundedW = constraints.hasBoundedWidth;
    final widthChanged =
        _hasLaidOut &&
        boundedW &&
        _lastMaxWidth >= 0 &&
        (_lastMaxWidth - constraints.maxWidth).abs() > 1.0;

    final maxH = _maxAnimatedHeight;
    final pastCeiling =
        maxH != null && _currentHeight >= maxH - 0.5 && naturalH >= maxH;

    if (!_hasLaidOut ||
        _disableAnimations ||
        widthChanged ||
        pastCeiling ||
        (!_active && !_animating)) {
      _hasLaidOut = true;
      _lastMaxWidth = boundedW ? constraints.maxWidth : -1;
      _currentHeight = naturalH;
      _targetHeight = naturalH;
      _animating = false;
      onResetSpring();
      size = c.size;
      return;
    }

    _lastMaxWidth = boundedW ? constraints.maxWidth : -1;
    _targetHeight = naturalH;
    if ((_targetHeight - _currentHeight).abs() > 0.15) {
      _animating = true;
      onNeedsTick();
    }

    final h = _currentHeight.clamp(constraints.minHeight, constraints.maxHeight);
    size = Size(c.size.width, h);
  }

  @override
  void paint(PaintingContext context, Offset offset) {
    final c = child;
    if (c == null) {
      _clipRectLayer.layer = null;
      return;
    }
    if (size.height < c.size.height - 0.5) {
      _clipRectLayer.layer = context.pushClipRect(
        needsCompositing,
        offset,
        Offset.zero & size,
        (ctx, off) => ctx.paintChild(c, off),
        oldLayer: _clipRectLayer.layer,
      );
    } else {
      _clipRectLayer.layer = null;
      context.paintChild(c, offset);
    }
  }

  @override
  bool hitTestChildren(BoxHitTestResult result, {required Offset position}) {
    if (!size.contains(position)) return false;
    return super.hitTestChildren(result, position: position);
  }

  @override
  void dispose() {
    _clipRectLayer.layer = null;
    super.dispose();
  }
}
