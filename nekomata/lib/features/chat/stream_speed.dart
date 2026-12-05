import 'dart:collection';
import 'dart:math' as math;

/// Estimates the approximate LLM token count for a text chunk.
///
/// Uses a lightweight heuristic suitable for mixed CJK and Latin/code text:
/// CJK ideographs/kana/hangul average ~0.85 tokens each, while Latin/ASCII
/// characters average ~0.25 tokens each (~4 chars per token).
double estimateTokens(String text) {
  if (text.isEmpty) return 0;
  var cjk = 0;
  var other = 0;
  for (final code in text.runes) {
    if (_isCjk(code)) {
      cjk++;
    } else {
      other++;
    }
  }
  final est = cjk * 0.85 + other * 0.25;
  return math.max(0.25, est);
}

bool _isCjk(int code) {
  return (code >= 0x4E00 && code <= 0x9FFF) || // CJK Unified Ideographs
      (code >= 0x3400 && code <= 0x4DBF) || // CJK Extension A
      (code >= 0x3040 && code <= 0x30FF) || // Hiragana & Katakana
      (code >= 0xAC00 && code <= 0xD7AF); // Hangul Syllables
}

class _DeltaSample {
  const _DeltaSample(this.at, this.chars, this.tokens);
  final DateTime at;
  final int chars;
  final double tokens;
}

/// Measures real-time token and character emission speed from streaming deltas
/// using a sliding time window and dual-rate exponential moving average (EMA).
///
/// Feeding the cushioned, smoothed character rate into
/// `GptMarkdown.charactersPerSecond` lets the reveal ticker glide continuously
/// across bursty SSE chunks with a small fluid reservoir, preventing the
/// start-stop stutter that happens when a naive reveal drains every chunk to 0.
class StreamSpeedEstimator {
  StreamSpeedEstimator({
    DateTime Function()? clock,
    this.window = const Duration(milliseconds: 1600),
    this.defaultCharsPerSecond = 64.0,
    this.minCharsPerSecond = 20.0,
    this.maxCharsPerSecond = 800.0,
  }) : _clock = clock ?? DateTime.now;

  final DateTime Function() _clock;
  final Duration window;
  final double defaultCharsPerSecond;
  final double minCharsPerSecond;
  final double maxCharsPerSecond;

  // Dual-stage smoothing: fast tracks rate changes quickly, slow damps jitter.
  static const double _fastAlpha = 0.28;
  static const double _slowAlpha = 0.14;
  // Keep ~88% of the observed burst rate as baseline so a small fluid cushion
  // bridges network jitter between SSE packets (RevealEngine's lag adaptation
  // automatically catches up whenever the cushion grows beyond 0.4s).
  static const double _fluidCushion = 0.88;
  static const double _minElapsedSeconds = 0.12;

  final Queue<_DeltaSample> _samples = Queue<_DeltaSample>();
  int _windowChars = 0;
  double _windowTokens = 0;
  double _charsPerSecond = 0;
  double _smoothCharsPerSecond = 0;
  double _tokensPerSecond = 0;

  /// Current smoothed token output rate (tokens/sec), or 0 before enough
  /// samples have been observed.
  double get tokensPerSecond => _tokensPerSecond;

  /// Current smoothed, cushioned character reveal rate (chars/sec), clamped to
  /// `[minCharsPerSecond, maxCharsPerSecond]`.
  double get revealCharsPerSecond {
    if (_smoothCharsPerSecond <= 0) return defaultCharsPerSecond;
    return (_smoothCharsPerSecond * _fluidCushion).clamp(
      minCharsPerSecond,
      maxCharsPerSecond,
    );
  }

  /// Records an incoming [delta] chunk and updates the speed estimates.
  void addDelta(String delta) {
    if (delta.isEmpty) return;
    final now = _clock();
    final chars = delta.length;
    final tokens = estimateTokens(delta);

    _samples.addLast(_DeltaSample(now, chars, tokens));
    _windowChars += chars;
    _windowTokens += tokens;

    final cutoff = now.subtract(window);
    while (_samples.length > 2 && _samples.first.at.isBefore(cutoff)) {
      final old = _samples.removeFirst();
      _windowChars -= old.chars;
      _windowTokens -= old.tokens;
    }

    if (_samples.length < 2) return;
    final elapsedSec =
        now.difference(_samples.first.at).inMicroseconds / 1000000.0;
    if (elapsedSec < _minElapsedSeconds) return;

    final rawChars = _windowChars / elapsedSec;
    final rawTokens = _windowTokens / elapsedSec;

    if (_charsPerSecond <= 0) {
      _charsPerSecond = rawChars;
      _smoothCharsPerSecond = rawChars;
      _tokensPerSecond = rawTokens;
    } else {
      _charsPerSecond += _fastAlpha * (rawChars - _charsPerSecond);
      _smoothCharsPerSecond +=
          _slowAlpha * (_charsPerSecond - _smoothCharsPerSecond);
      _tokensPerSecond += _fastAlpha * (rawTokens - _tokensPerSecond);
    }
  }

  /// Clears all samples and resets the estimated speeds.
  void reset() {
    _samples.clear();
    _windowChars = 0;
    _windowTokens = 0;
    _charsPerSecond = 0;
    _smoothCharsPerSecond = 0;
    _tokensPerSecond = 0;
  }
}

/// Analytical 2nd-order critically-damped harmonic spring for C1-continuous,
/// zero-overshoot, refresh-rate-independent scroll following.
///
/// Unlike first-order exponential decay (`pos += gap * factor`), which produces
/// an abrupt velocity spike every time a new line wraps, a critically-damped
/// spring accelerates smoothly from its current velocity and glides onto the
/// target extent at any display refresh rate (60Hz / 120Hz / 144Hz / 240Hz).
class SpringScrollFollower {
  SpringScrollFollower({
    this.omega = 15.0,
    double? maxOmega,
    this.adaptiveGapStart = 48.0,
    this.adaptiveGapSpan = 180.0,
  }) : maxOmega = maxOmega ?? omega;

  /// Base natural angular frequency in rad/s for small line-by-line tracking.
  /// Higher values tighten tracking while remaining strictly critically damped
  /// (zero oscillation/overshoot).
  final double omega;

  /// Upper natural angular frequency in rad/s when the follower falls behind
  /// by more than [adaptiveGapStart] + [adaptiveGapSpan] logical pixels.
  final double maxOmega;

  /// Gap (in logical pixels) below which [omega] is used unmodified.
  final double adaptiveGapStart;

  /// Gap span (in logical pixels) over which frequency ramps smoothly from
  /// [omega] to [maxOmega] via C1 smoothstep.
  final double adaptiveGapSpan;

  double _velocity = 0;

  /// Current spring velocity in logical pixels per second.
  double get velocity => _velocity;

  double _effectiveOmega(double absGap) {
    if (maxOmega <= omega || absGap <= adaptiveGapStart || adaptiveGapSpan <= 0) {
      return omega;
    }
    final t = ((absGap - adaptiveGapStart) / adaptiveGapSpan).clamp(0.0, 1.0);
    final smooth = t * t * (3.0 - 2.0 * t);
    return omega + (maxOmega - omega) * smooth;
  }

  /// Whether the follower has come to rest on its target.
  bool isSettled(double current, double target) =>
      (target - current).abs() < 0.15 && _velocity.abs() < 1.0;

  /// Advances [current] toward [target] over [dt] seconds and returns the
  /// next scroll offset.
  double step({
    required double current,
    required double target,
    required double dt,
  }) {
    if (dt <= 0) return current;
    final clampedDt = dt.clamp(0.0, 0.05);
    final displacement = current - target;
    if (displacement.abs() < 0.15 && _velocity.abs() < 1.0) {
      _velocity = 0;
      return target;
    }
    final w = _effectiveOmega(displacement.abs());
    final expTerm = math.exp(-w * clampedDt);
    final c2 = _velocity + w * displacement;
    final nextDisp = (displacement + c2 * clampedDt) * expTerm;
    _velocity = (_velocity - c2 * w * clampedDt) * expTerm;
    final next = target + nextDisp;
    // Clamp tiny floating-point drift past target in either direction.
    if ((displacement < 0 && next > target) ||
        (displacement > 0 && next < target)) {
      _velocity = 0;
      return target;
    }
    return next;
  }

  /// Clears stored momentum (e.g. when the user scrolls away or switches threads).
  void reset() {
    _velocity = 0;
  }
}
