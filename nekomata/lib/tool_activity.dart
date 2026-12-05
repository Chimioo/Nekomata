import 'dart:convert';

import 'package:flutter/material.dart';

import 'ui_tokens.dart';

/// One row in the chat transcript.
///
/// A `tool_call` absorbs its matching `tool_result` (same `call_id`) so the
/// transcript shows one compact line per tool use instead of two cards. This
/// mirrors the pi agent's collapsed tool rows: the call is visible, its input
/// and output stay hidden until the row is expanded.
class ChatEntry {
  ChatEntry(this.item);

  final Map<String, dynamic> item;
  Map<String, dynamic>? result;
}

String chatItemKind(Map<String, dynamic> item) =>
    item['kind']?.toString() ?? 'unknown';

Map<String, dynamic> chatItemPayload(Map<String, dynamic> item) {
  final payload = item['payload'];
  return payload is Map ? payload.cast<String, dynamic>() : <String, dynamic>{};
}

/// Groups transcript items, folding each tool result into its call.
///
/// Results without a preceding call stay as standalone entries so nothing is
/// lost on partial or replayed histories.
List<ChatEntry> buildChatEntries(List<Map<String, dynamic>> items) {
  final entries = <ChatEntry>[];
  final pendingCalls = <String, ChatEntry>{};
  for (final item in items) {
    final kind = chatItemKind(item);
    final payload = chatItemPayload(item);
    if (kind == 'tool_result') {
      final callId = payload['call_id']?.toString() ?? '';
      final call = pendingCalls[callId];
      if (call != null && call.result == null) {
        call.result = item;
        continue;
      }
    }
    final entry = ChatEntry(item);
    entries.add(entry);
    if (kind == 'tool_call') {
      final callId = payload['call_id']?.toString() ?? '';
      if (callId.isNotEmpty) pendingCalls[callId] = entry;
    }
  }
  return entries;
}

const _pathKeys = [
  'path',
  'file_path',
  'filePath',
  'file',
  'target',
  'filename',
];
const _patternKeys = ['pattern', 'query', 'glob', 'regex', 'q'];
const _commandKeys = ['command', 'cmd', 'script'];

String _firstString(Map<String, dynamic> args, List<String> keys) {
  for (final key in keys) {
    final value = args[key];
    if (value is String && value.trim().isNotEmpty) return value.trim();
  }
  return '';
}

String _oneLine(String text, [int max = 120]) {
  final line = text.replaceAll(RegExp(r'\s+'), ' ').trim();
  if (line.length <= max) return line;
  return '${line.substring(0, max - 1)}…';
}

Map<String, dynamic>? _decodeArgs(String raw) {
  final text = raw.trim();
  if (text.isEmpty) return null;
  try {
    final value = jsonDecode(text);
    if (value is Map) return value.cast<String, dynamic>();
  } catch (_) {
    return null;
  }
  return null;
}

/// A single-line description of a tool call's salient argument.
///
/// Prefers the field a human recognizes (`path`, `command`, `pattern`, …) and
/// falls back to compact `key=value` pairs. Returns an empty string when the
/// call has no useful arguments.
String summarizeToolArgs(String tool, String argsJson) {
  final args = _decodeArgs(argsJson);
  if (args == null || args.isEmpty) return '';

  final name = tool.toLowerCase();
  if (_commandKeys.any(name.contains) || name == 'shell' || name == 'bash') {
    final command = _firstString(args, _commandKeys);
    if (command.isNotEmpty) return _oneLine(command);
  }
  if (name.contains('grep')) {
    final pattern = _firstString(args, _patternKeys);
    final path = _firstString(args, _pathKeys);
    if (pattern.isNotEmpty) {
      return _oneLine(path.isEmpty ? pattern : '$pattern in $path');
    }
  }
  if (name.contains('glob') || name.contains('find') || name.contains('list')) {
    final pattern = _firstString(args, _patternKeys);
    final path = _firstString(args, _pathKeys);
    final value = pattern.isNotEmpty ? pattern : path;
    if (value.isNotEmpty) return _oneLine(value);
  }
  if (name.contains('fetch') || name.contains('http') || name.contains('url')) {
    final url = _firstString(args, const ['url', 'uri', 'endpoint']);
    if (url.isNotEmpty) return _oneLine(url);
  }
  final path = _firstString(args, _pathKeys);
  if (path.isNotEmpty) return _oneLine(path);

  final parts = <String>[];
  for (final entry in args.entries) {
    final value = entry.value;
    if (value is String || value is num || value is bool) {
      parts.add('${entry.key}=${_oneLine(value.toString(), 48)}');
    }
    if (parts.length == 2) break;
  }
  if (parts.isNotEmpty) return _oneLine(parts.join('  '));
  return '';
}

/// Pretty-printed tool arguments, or the raw JSON when it cannot be decoded.
String prettyToolArgs(String argsJson) {
  final text = argsJson.trim();
  if (text.isEmpty) return '';
  try {
    final value = jsonDecode(text);
    return const JsonEncoder.withIndent('  ').convert(value);
  } catch (_) {
    return text;
  }
}

/// Result body shown only after expanding a tool row.
String toolResultOutput(Map<String, dynamic>? result) {
  if (result == null) return '';
  final text = result['text']?.toString() ?? '';
  final error = result['error']?.toString() ?? '';
  if (text.trim().isNotEmpty) return text.trimRight();
  return error.trimRight();
}

/// One-line error text for a failed result, so failures stay visible while
/// outputs remain collapsed.
String toolResultError(Map<String, dynamic>? result) {
  if (result == null || result['ok'] == true) return '';
  final error = result['error']?.toString() ?? '';
  final text = result['text']?.toString() ?? '';
  return _oneLine(error.isNotEmpty ? error : text, 96);
}

/// `340ms`, `1.2s` or `1m 05s` — compact durations for collapsed rows.
String formatToolDuration(Object? latencyMs) {
  final ms = latencyMs is num
      ? latencyMs.toDouble()
      : double.tryParse('$latencyMs');
  if (ms == null || ms <= 0) return '';
  if (ms < 1000) return '${ms.round()}ms';
  final seconds = ms / 1000;
  if (seconds < 60) return '${seconds.toStringAsFixed(seconds < 10 ? 1 : 0)}s';
  final mins = seconds ~/ 60;
  final rest = (seconds % 60).round();
  return '${mins}m ${rest.toString().padLeft(2, '0')}s';
}

String formatTokenCount(Object? value) {
  final count = value is num ? value.toInt() : int.tryParse('$value') ?? 0;
  if (count < 1000) return '$count';
  if (count < 10000) return '${(count / 1000).toStringAsFixed(1)}k';
  if (count < 1000000) return '${(count / 1000).round()}k';
  return '${(count / 1000000).toStringAsFixed(1)}M';
}

/// Collapsed tool row: status, tool name, argument summary, duration.
/// Input and output are built only while [expanded] is true.
class ToolActivityRow extends StatelessWidget {
  const ToolActivityRow({
    super.key,
    required this.activityId,
    required this.tool,
    required this.argsJson,
    required this.result,
    required this.expanded,
    required this.onToggle,
  });

  final String activityId;
  final String tool;
  final String argsJson;
  final Map<String, dynamic>? result;
  final bool expanded;
  final VoidCallback onToggle;

  bool get _ok => result?['ok'] == true;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final summary = summarizeToolArgs(tool, argsJson);
    final error = toolResultError(result);
    final duration = formatToolDuration(result?['latency_ms']);
    final statusColor = result == null
        ? NekomataColors.statusAmber
        : (_ok ? NekomataColors.statusGreen : scheme.error);

    return AnimatedContainer(
      duration: const Duration(milliseconds: 180),
      curve: Curves.easeOutCubic,
      margin: const EdgeInsets.symmetric(vertical: 2),
      decoration: BoxDecoration(
        color: expanded ? NekomataColors.surfaceSubtle : Colors.transparent,
        borderRadius: BorderRadius.circular(10),
        border: Border.all(
          color: expanded ? NekomataColors.border : Colors.transparent,
        ),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        mainAxisSize: MainAxisSize.min,
        children: [
          InkWell(
            onTap: onToggle,
            borderRadius: BorderRadius.circular(9),
            hoverColor: NekomataColors.sidebarHover.withValues(alpha: 0.7),
            child: Padding(
              padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 6),
              child: Row(
                children: [
                  SizedBox(
                    width: 16,
                    child: Center(
                      child: result == null
                          ? PulseDot(color: statusColor, size: 7, active: true)
                          : Icon(
                              _ok ? Icons.check : Icons.close,
                              size: 14,
                              color: statusColor,
                            ),
                    ),
                  ),
                  const SizedBox(width: 4),
                  Text(
                    tool,
                    style: const TextStyle(
                      fontSize: 12.5,
                      fontWeight: FontWeight.w600,
                      color: NekomataColors.textPrimary,
                      fontFamily: 'Consolas',
                      fontFamilyFallback: ['Menlo', 'monospace'],
                    ),
                  ),
                  if (summary.isNotEmpty) ...[
                    const SizedBox(width: 8),
                    Expanded(
                      child: Text(
                        summary,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        style: const TextStyle(
                          fontSize: 12,
                          color: NekomataColors.textSecondary,
                        ),
                      ),
                    ),
                  ] else
                    const Spacer(),
                  if (error.isNotEmpty) ...[
                    const SizedBox(width: 8),
                    Flexible(
                      child: Text(
                        error,
                        maxLines: 1,
                        overflow: TextOverflow.ellipsis,
                        textAlign: TextAlign.right,
                        style: TextStyle(fontSize: 11.5, color: scheme.error),
                      ),
                    ),
                  ],
                  if (duration.isNotEmpty) ...[
                    const SizedBox(width: 8),
                    Text(
                      duration,
                      style: const TextStyle(
                        fontSize: 11,
                        color: NekomataColors.textHint,
                        fontFeatures: [FontFeature.tabularFigures()],
                      ),
                    ),
                  ],
                  const SizedBox(width: 4),
                  AnimatedRotation(
                    turns: expanded ? 0.5 : 0,
                    duration: const Duration(milliseconds: 180),
                    curve: Curves.easeOutCubic,
                    child: const Icon(
                      Icons.expand_more,
                      size: 15,
                      color: NekomataColors.textHint,
                    ),
                  ),
                ],
              ),
            ),
          ),
          AnimatedSize(
            duration: const Duration(milliseconds: 200),
            curve: Curves.easeOutCubic,
            alignment: Alignment.topCenter,
            child: expanded
                ? Padding(
                    padding: const EdgeInsets.fromLTRB(26, 0, 8, 8),
                    child: _ToolDetail(argsJson: argsJson, result: result),
                  )
                : const SizedBox.shrink(),
          ),
        ],
      ),
    );
  }
}

class _ToolDetail extends StatelessWidget {
  const _ToolDetail({required this.argsJson, required this.result});

  final String argsJson;
  final Map<String, dynamic>? result;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final args = prettyToolArgs(argsJson);
    final output = toolResultOutput(result);
    final hasArgs = args.isNotEmpty && args != '{}';
    if (!hasArgs && output.isEmpty) {
      return const SizedBox.shrink();
    }
    const mono = TextStyle(
      fontSize: 11.5,
      height: 1.45,
      fontFamily: 'Consolas',
      fontFamilyFallback: ['Menlo', 'monospace'],
    );
    return Container(
      padding: const EdgeInsets.fromLTRB(10, 8, 10, 9),
      decoration: BoxDecoration(
        color: scheme.surfaceContainerLow,
        borderRadius: BorderRadius.circular(8),
        border: Border.all(color: scheme.outlineVariant.withValues(alpha: 0.6)),
      ),
      child: Column(
        crossAxisAlignment: CrossAxisAlignment.stretch,
        mainAxisSize: MainAxisSize.min,
        children: [
          if (hasArgs) ...[
            Text(
              'input',
              style: TextStyle(
                fontSize: 10,
                letterSpacing: 0.4,
                color: scheme.outline,
                fontWeight: FontWeight.w600,
              ),
            ),
            const SizedBox(height: 3),
            SelectableText(args, style: mono.copyWith(color: scheme.onSurface)),
          ],
          if (hasArgs && output.isNotEmpty)
            Padding(
              padding: const EdgeInsets.symmetric(vertical: 7),
              child: Divider(
                height: 1,
                color: scheme.outlineVariant.withValues(alpha: 0.6),
              ),
            ),
          if (output.isNotEmpty) ...[
            Text(
              'output',
              style: TextStyle(
                fontSize: 10,
                letterSpacing: 0.4,
                color: scheme.outline,
                fontWeight: FontWeight.w600,
              ),
            ),
            const SizedBox(height: 3),
            ConstrainedBox(
              constraints: const BoxConstraints(maxHeight: 280),
              child: SingleChildScrollView(
                child: SelectableText(
                  output,
                  style: mono.copyWith(color: scheme.onSurfaceVariant),
                ),
              ),
            ),
          ],
        ],
      ),
    );
  }
}

/// Minimal expandable row for reasoning, compaction, hooks and unknown items.
/// [child] is only built while expanded, keeping the transcript quiet.
class CollapsibleInfoRow extends StatelessWidget {
  const CollapsibleInfoRow({
    super.key,
    required this.title,
    required this.expanded,
    required this.onToggle,
    required this.child,
    this.icon = Icons.notes_outlined,
    this.summary = '',
    this.tone,
  });

  final String title;
  final String summary;
  final IconData icon;
  final Color? tone;
  final bool expanded;
  final VoidCallback onToggle;
  final Widget child;

  @override
  Widget build(BuildContext context) {
    final scheme = Theme.of(context).colorScheme;
    final color = tone ?? NekomataColors.textSecondary;
    return Column(
      crossAxisAlignment: CrossAxisAlignment.stretch,
      mainAxisSize: MainAxisSize.min,
      children: [
        InkWell(
          onTap: onToggle,
          borderRadius: BorderRadius.circular(8),
          hoverColor: NekomataColors.sidebarHover.withValues(alpha: 0.7),
          child: Padding(
            padding: const EdgeInsets.symmetric(horizontal: 8, vertical: 6),
            child: Row(
              children: [
                Icon(icon, size: 14, color: NekomataColors.textMuted),
                const SizedBox(width: 7),
                Text(
                  title,
                  style: TextStyle(
                    fontSize: 12,
                    fontWeight: FontWeight.w600,
                    color: color,
                  ),
                ),
                if (summary.isNotEmpty) ...[
                  const SizedBox(width: 8),
                  Expanded(
                    child: Text(
                      summary,
                      maxLines: 1,
                      overflow: TextOverflow.ellipsis,
                      style: TextStyle(
                        fontSize: 12,
                        color: scheme.onSurfaceVariant,
                      ),
                    ),
                  ),
                ] else
                  const Spacer(),
                AnimatedRotation(
                  turns: expanded ? 0.5 : 0,
                  duration: const Duration(milliseconds: 180),
                  curve: Curves.easeOutCubic,
                  child: const Icon(
                    Icons.expand_more,
                    size: 15,
                    color: NekomataColors.textHint,
                  ),
                ),
              ],
            ),
          ),
        ),
        AnimatedSize(
          duration: const Duration(milliseconds: 200),
          curve: Curves.easeOutCubic,
          alignment: Alignment.topCenter,
          child: expanded
              ? Padding(
                  padding: const EdgeInsets.fromLTRB(29, 0, 6, 8),
                  child: DefaultTextStyle.merge(
                    style: TextStyle(
                      fontSize: 12,
                      height: 1.45,
                      color: scheme.onSurfaceVariant,
                    ),
                    child: Align(alignment: Alignment.centerLeft, child: child),
                  ),
                )
              : const SizedBox.shrink(),
        ),
      ],
    );
  }
}
