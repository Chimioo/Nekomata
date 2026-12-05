import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import 'nmp_client.dart';
import 'ui_tokens.dart';

enum AutocompleteMode { command, mention }

class AutocompleteTrigger {
  const AutocompleteTrigger({
    required this.mode,
    required this.start,
    required this.end,
    required this.query,
  });

  final AutocompleteMode mode;

  /// Index of `/` or `@` in the text.
  final int start;

  /// Cursor offset (exclusive end of the trigger token).
  final int end;

  /// Substring after `/` or `@` up to [end].
  final String query;

  @override
  bool operator ==(Object other) =>
      other is AutocompleteTrigger &&
      other.mode == mode &&
      other.start == start &&
      other.end == end &&
      other.query == query;

  @override
  int get hashCode => Object.hash(mode, start, end, query);
}

const String _mentionBoundaryChars = ' \t\n\r([{<';

/// Detects whether the cursor is currently inside a `/` slash command or `@`
/// resource mention token, matching opencode's rules:
/// - `/` only triggers at the start of the prompt (ignoring leading spaces)
///   and before any whitespace after `/`.
/// - `@` triggers at index 0 or after whitespace / `([{<`, and before any
///   whitespace after `@` (so `user@example.com` is ignored).
AutocompleteTrigger? detectAutocompleteTrigger(String text, int cursorOffset) {
  if (cursorOffset < 0 || cursorOffset > text.length) return null;
  final before = text.substring(0, cursorOffset);

  // 1. Slash command at the start of the prompt.
  final trimmedLeft = before.trimLeft();
  if (trimmedLeft.startsWith('/')) {
    final slashIdx = before.length - trimmedLeft.length;
    final afterSlash = before.substring(slashIdx + 1);
    if (!RegExp(r'\s').hasMatch(afterSlash)) {
      return AutocompleteTrigger(
        mode: AutocompleteMode.command,
        start: slashIdx,
        end: cursorOffset,
        query: afterSlash,
      );
    }
  }

  // 2. @-mention at a word boundary.
  for (var i = before.length - 1; i >= 0; i--) {
    final ch = before[i];
    if (RegExp(r'\s').hasMatch(ch)) {
      break;
    }
    if (ch == '@') {
      final atBoundary =
          i == 0 || _mentionBoundaryChars.contains(before[i - 1]);
      if (!atBoundary) return null;
      return AutocompleteTrigger(
        mode: AutocompleteMode.mention,
        start: i,
        end: cursorOffset,
        query: before.substring(i + 1),
      );
    }
  }

  return null;
}

class AutocompleteItem {
  const AutocompleteItem({
    required this.id,
    required this.title,
    required this.insertText,
    this.subtitle = '',
    this.badge = '',
    this.autoSubmitOnEnter = false,
  });

  final String id;
  final String title;
  final String insertText;
  final String subtitle;
  final String badge;

  /// When true, pressing Enter or clicking executes immediately after filling.
  final bool autoSubmitOnEnter;
}

class SlashCommandSpec {
  const SlashCommandSpec({
    required this.name,
    required this.description,
    this.aliases = const [],
    this.argHint = '',
    this.hasArg = false,
  });

  final String name;
  final String description;
  final List<String> aliases;
  final String argHint;
  final bool hasArg;
}

const List<SlashCommandSpec> builtInSlashCommands = [
  SlashCommandSpec(
    name: 'help',
    description: '显示所有可用斜杠命令',
  ),
  SlashCommandSpec(
    name: 'compact',
    description: '压缩当前对话历史',
    argHint: '[focus]',
    hasArg: true,
  ),
  SlashCommandSpec(
    name: 'doctor',
    description: '运行 Core 自检诊断报告',
  ),
  SlashCommandSpec(
    name: 'interrupt',
    description: '中断当前正在执行的回合',
    aliases: ['stop'],
  ),
];

/// Filters and ranks slash commands for [query] (the text after `/`).
List<AutocompleteItem> filterSlashCommands(
  String query, {
  List<SlashCommandSpec> commands = builtInSlashCommands,
}) {
  final q = query.trim().toLowerCase();
  final scored = <(int, SlashCommandSpec)>[];

  for (final cmd in commands) {
    final name = cmd.name.toLowerCase();
    final desc = cmd.description.toLowerCase();
    int? rank;
    if (q.isEmpty) {
      rank = 0;
    } else if (name.startsWith(q)) {
      rank = 0;
    } else if (cmd.aliases.any((a) => a.toLowerCase().startsWith(q))) {
      rank = 1;
    } else if (name.contains(q) ||
        cmd.aliases.any((a) => a.toLowerCase().contains(q))) {
      rank = 2;
    } else if (desc.contains(q)) {
      rank = 3;
    }
    if (rank != null) {
      scored.add((rank, cmd));
    }
  }

  scored.sort((a, b) => a.$1.compareTo(b.$1));

  return scored.map((entry) {
    final cmd = entry.$2;
    final title = cmd.argHint.isEmpty
        ? '/${cmd.name}'
        : '/${cmd.name} ${cmd.argHint}';
    final aliasNote = cmd.aliases.isNotEmpty
        ? ' (${cmd.aliases.map((a) => '/$a').join(', ')})'
        : '';
    return AutocompleteItem(
      id: 'cmd:${cmd.name}',
      title: title,
      subtitle: '${cmd.description}$aliasNote',
      badge: cmd.hasArg ? '参数' : '命令',
      insertText: '/${cmd.name}${cmd.hasArg ? ' ' : ''}',
      autoSubmitOnEnter: !cmd.hasArg,
    );
  }).toList();
}

/// Converts raw `mcp/resource_list` entries into filtered [AutocompleteItem]s.
List<AutocompleteItem> filterMentionResources(
  String query,
  List<Map<String, dynamic>> resources,
) {
  final q = query.trim().toLowerCase();
  final items = <(int, AutocompleteItem)>[];
  final servers = <String>{};

  for (final r in resources) {
    final server = r['server']?.toString() ?? '';
    final name = r['name']?.toString() ?? '';
    final uri = r['uri']?.toString() ?? '';
    final desc = r['description']?.toString() ?? '';
    if (server.isNotEmpty) servers.add(server);

    final hasCleanName =
        server.isNotEmpty &&
        name.isNotEmpty &&
        !RegExp(r'\s').hasMatch(name);
    final mentionToken = hasCleanName ? '$server/$name' : uri;
    if (mentionToken.isEmpty || RegExp(r'\s').hasMatch(mentionToken)) {
      continue;
    }

    final display = hasCleanName ? '@$server/$name' : '@$uri';
    final sub = [
      if (desc.isNotEmpty) desc,
      if (uri.isNotEmpty && hasCleanName) uri,
    ].join(' · ');

    final rank = _scoreMention(
      q,
      token: mentionToken,
      name: name,
      server: server,
      uri: uri,
      desc: desc,
    );
    if (rank != null) {
      items.add((
        rank,
        AutocompleteItem(
          id: 'res:$server:$uri',
          title: display,
          subtitle: sub,
          badge: server.isNotEmpty ? server : 'MCP',
          insertText: '@$mentionToken ',
        ),
      ));
    }
  }

  // Also offer `@server/` directory listings when servers exist.
  final sortedServers = servers.toList()..sort();
  for (final server in sortedServers) {
    final token = '$server/';
    final rank = _scoreMention(
      q,
      token: token,
      name: server,
      server: server,
      uri: '',
      desc: '列出 $server 的所有资源',
    );
    if (rank != null) {
      items.add((
        rank + 1, // slightly after exact resource matches at the same tier
        AutocompleteItem(
          id: 'dir:$server',
          title: '@$server/',
          subtitle: '列出 $server 的资源目录',
          badge: '目录',
          insertText: '@$server/ ',
        ),
      ));
    }
  }

  items.sort((a, b) {
    final cmp = a.$1.compareTo(b.$1);
    if (cmp != 0) return cmp;
    return a.$2.title.compareTo(b.$2.title);
  });

  return items.map((e) => e.$2).toList();
}

int? _scoreMention(
  String q, {
  required String token,
  required String name,
  required String server,
  required String uri,
  required String desc,
}) {
  if (q.isEmpty) return 0;
  final t = token.toLowerCase();
  final n = name.toLowerCase();
  final s = server.toLowerCase();
  final u = uri.toLowerCase();
  final d = desc.toLowerCase();

  if (t.startsWith(q) || n.startsWith(q)) return 0;
  if (u.startsWith(q) || s.startsWith(q)) return 2;
  if (t.contains(q) || n.contains(q) || u.contains(q)) return 4;
  if (d.contains(q)) return 6;
  return null;
}

/// Applies [item] to [controller], replacing `[trigger.start, trigger.end]`.
void applyAutocompleteSelection(
  TextEditingController controller,
  AutocompleteTrigger trigger,
  AutocompleteItem item,
) {
  final text = controller.text;
  final start = trigger.start.clamp(0, text.length);
  final end = trigger.end.clamp(start, text.length);
  final next = text.replaceRange(start, end, item.insertText);
  final cursor = start + item.insertText.length;
  controller.value = TextEditingValue(
    text: next,
    selection: TextSelection.collapsed(offset: cursor),
  );
}

/// Inserts `@` at the current cursor (adding a leading space if needed so it
/// sits on a word boundary) and focuses [focusNode].
void insertMentionTrigger(
  TextEditingController controller,
  FocusNode focusNode,
) {
  final value = controller.value;
  final text = value.text;
  final sel = value.selection;
  final start = sel.isValid ? sel.start.clamp(0, text.length) : text.length;
  final end = sel.isValid ? sel.end.clamp(start, text.length) : text.length;
  final needsSpace =
      start > 0 && !_mentionBoundaryChars.contains(text[start - 1]);
  final inserted = needsSpace ? ' @' : '@';
  final next = text.replaceRange(start, end, inserted);
  final cursor = start + inserted.length;
  controller.value = TextEditingValue(
    text: next,
    selection: TextSelection.collapsed(offset: cursor),
  );
  focusNode.requestFocus();
}

/// Wraps a composer widget to show an opencode-style `/` command and `@`
/// resource suggestion popup above it, with keyboard (`↑`/`↓`/`Tab`/`Enter`/
/// `Esc`) and mouse/touch support.
class ComposerAutocomplete extends StatefulWidget {
  const ComposerAutocomplete({
    super.key,
    required this.controller,
    required this.focusNode,
    required this.child,
    this.client,
    this.enableMentions = true,
    this.onSubmit,
  });

  final TextEditingController controller;
  final FocusNode focusNode;
  final Widget child;
  final NmpClientBase? client;
  final bool enableMentions;
  final VoidCallback? onSubmit;

  @override
  State<ComposerAutocomplete> createState() => _ComposerAutocompleteState();
}

class _ComposerAutocompleteState extends State<ComposerAutocomplete> {
  final _portal = OverlayPortalController();
  final _link = LayerLink();
  final _listScroll = ScrollController();

  AutocompleteTrigger? _trigger;
  AutocompleteTrigger? _dismissedTrigger;
  List<AutocompleteItem> _items = const [];
  int _selectedIndex = 0;
  double _width = 360;

  List<Map<String, dynamic>>? _cachedResources;
  bool _loadingResources = false;
  KeyEventResult Function(FocusNode, KeyEvent)? _prevOnKeyEvent;

  @override
  void initState() {
    super.initState();
    widget.controller.addListener(_onTextChanged);
    widget.focusNode.addListener(_onFocusChanged);
    _attachKeyHandler(widget.focusNode);
  }

  @override
  void didUpdateWidget(covariant ComposerAutocomplete oldWidget) {
    super.didUpdateWidget(oldWidget);
    if (oldWidget.controller != widget.controller) {
      oldWidget.controller.removeListener(_onTextChanged);
      widget.controller.addListener(_onTextChanged);
      WidgetsBinding.instance.addPostFrameCallback((_) {
        if (mounted) _recompute();
      });
    }
    if (oldWidget.focusNode != widget.focusNode) {
      oldWidget.focusNode.removeListener(_onFocusChanged);
      _detachKeyHandler(oldWidget.focusNode);
      widget.focusNode.addListener(_onFocusChanged);
      _attachKeyHandler(widget.focusNode);
    }
    if (oldWidget.client != widget.client) {
      _cachedResources = null;
    }
  }

  @override
  void dispose() {
    widget.controller.removeListener(_onTextChanged);
    widget.focusNode.removeListener(_onFocusChanged);
    _detachKeyHandler(widget.focusNode);
    _listScroll.dispose();
    super.dispose();
  }

  void _attachKeyHandler(FocusNode node) {
    _prevOnKeyEvent = node.onKeyEvent;
    node.onKeyEvent = _handleKeyEvent;
  }

  void _detachKeyHandler(FocusNode node) {
    if (node.onKeyEvent == _handleKeyEvent) {
      node.onKeyEvent = _prevOnKeyEvent;
    }
    _prevOnKeyEvent = null;
  }

  void _onFocusChanged() {
    if (!widget.focusNode.hasFocus) {
      // Delay hiding slightly so pointer taps on overlay items still fire
      // before the portal unmounts.
      Future<void>.delayed(const Duration(milliseconds: 120), () {
        if (!mounted || widget.focusNode.hasFocus) return;
        if (_portal.isShowing) {
          _portal.hide();
          setState(() => _trigger = null);
        }
      });
    } else {
      _recompute();
    }
  }

  void _onTextChanged() {
    _recompute();
  }

  void _recompute() {
    final sel = widget.controller.selection;
    final offset = sel.isValid && sel.isCollapsed ? sel.baseOffset : -1;
    final next = detectAutocompleteTrigger(widget.controller.text, offset);

    if (next == null) {
      _dismissedTrigger = null;
      _setVisibleTrigger(null, const []);
      return;
    }

    if (next.mode == AutocompleteMode.mention && !widget.enableMentions) {
      _setVisibleTrigger(null, const []);
      return;
    }

    if (_dismissedTrigger != null &&
        _dismissedTrigger!.mode == next.mode &&
        _dismissedTrigger!.start == next.start &&
        _dismissedTrigger!.query == next.query) {
      return;
    }
    _dismissedTrigger = null;

    if (next.mode == AutocompleteMode.mention &&
        _cachedResources == null &&
        !_loadingResources &&
        widget.client != null) {
      _fetchResources();
    }

    final items = next.mode == AutocompleteMode.command
        ? filterSlashCommands(next.query)
        : filterMentionResources(next.query, _cachedResources ?? const []);

    _setVisibleTrigger(next, items);
  }

  Future<void> _fetchResources() async {
    final client = widget.client;
    if (client == null) return;
    _loadingResources = true;
    try {
      final res = await client.request('mcp/resource_list', {});
      final list = ((res['resources'] as List?) ?? [])
          .map((e) => (e as Map).cast<String, dynamic>())
          .toList();
      if (!mounted) return;
      _cachedResources = list;
      _loadingResources = false;
      _recompute();
    } catch (_) {
      if (!mounted) return;
      _cachedResources = const [];
      _loadingResources = false;
      _recompute();
    }
  }

  void _setVisibleTrigger(
    AutocompleteTrigger? next,
    List<AutocompleteItem> items,
  ) {
    final shouldShow = next != null;
    setState(() {
      _trigger = next;
      _items = items;
      if (_selectedIndex >= items.length) {
        _selectedIndex = items.isEmpty ? 0 : items.length - 1;
      }
      if (next != null && next.query.isEmpty) {
        _selectedIndex = 0;
      }
    });
    if (shouldShow && !_portal.isShowing) {
      _portal.show();
    } else if (!shouldShow && _portal.isShowing) {
      _portal.hide();
    }
  }

  KeyEventResult _handleKeyEvent(FocusNode node, KeyEvent event) {
    if (event is! KeyDownEvent && event is! KeyRepeatEvent) {
      return _prevOnKeyEvent?.call(node, event) ?? KeyEventResult.ignored;
    }

    final key = event.logicalKey;
    final isEnter =
        key == LogicalKeyboardKey.enter ||
        key == LogicalKeyboardKey.numpadEnter;
    final hw = HardwareKeyboard.instance;
    final shift = hw.isShiftPressed;

    if (_portal.isShowing && _trigger != null) {
      if (key == LogicalKeyboardKey.escape) {
        _dismissedTrigger = _trigger;
        _setVisibleTrigger(null, const []);
        return KeyEventResult.handled;
      }

      if (_items.isNotEmpty) {
        if (key == LogicalKeyboardKey.arrowDown) {
          setState(() {
            _selectedIndex = (_selectedIndex + 1) % _items.length;
          });
          _ensureSelectedVisible();
          return KeyEventResult.handled;
        }

        if (key == LogicalKeyboardKey.arrowUp) {
          setState(() {
            _selectedIndex =
                (_selectedIndex - 1 + _items.length) % _items.length;
          });
          _ensureSelectedVisible();
          return KeyEventResult.handled;
        }

        if (key == LogicalKeyboardKey.tab) {
          _accept(_items[_selectedIndex], allowAutoSubmit: false);
          return KeyEventResult.handled;
        }

        if (isEnter && !shift) {
          _accept(_items[_selectedIndex], allowAutoSubmit: true);
          return KeyEventResult.handled;
        }
      }
    }

    if (isEnter &&
        shift &&
        !hw.isControlPressed &&
        !hw.isAltPressed &&
        !hw.isMetaPressed &&
        widget.onSubmit != null) {
      final value = widget.controller.value;
      final sel = value.selection;
      final text = value.text;
      final start = sel.isValid ? sel.start.clamp(0, text.length) : text.length;
      final end = sel.isValid ? sel.end.clamp(start, text.length) : text.length;
      widget.controller.value = TextEditingValue(
        text: text.replaceRange(start, end, '\n'),
        selection: TextSelection.collapsed(offset: start + 1),
      );
      return KeyEventResult.handled;
    }

    if (event is KeyDownEvent &&
        isEnter &&
        !shift &&
        !hw.isControlPressed &&
        !hw.isAltPressed &&
        !hw.isMetaPressed &&
        widget.onSubmit != null) {
      final composing = widget.controller.value.composing;
      final isComposing = composing.isValid && !composing.isCollapsed;
      if (!isComposing) {
        widget.onSubmit!();
        return KeyEventResult.handled;
      }
    }

    return _prevOnKeyEvent?.call(node, event) ?? KeyEventResult.ignored;
  }

  void _ensureSelectedVisible() {
    if (!_listScroll.hasClients) return;
    const itemHeight = 46.0;
    final targetTop = _selectedIndex * itemHeight;
    final targetBottom = targetTop + itemHeight;
    final viewTop = _listScroll.offset;
    final viewBottom = viewTop + _listScroll.position.viewportDimension;
    if (targetTop < viewTop) {
      _listScroll.jumpTo(targetTop);
    } else if (targetBottom > viewBottom) {
      _listScroll.jumpTo(targetBottom - _listScroll.position.viewportDimension);
    }
  }

  void _accept(AutocompleteItem item, {required bool allowAutoSubmit}) {
    final trig = _trigger;
    if (trig == null) return;
    applyAutocompleteSelection(widget.controller, trig, item);
    widget.focusNode.requestFocus();
    if (allowAutoSubmit && item.autoSubmitOnEnter && widget.onSubmit != null) {
      _setVisibleTrigger(null, const []);
      widget.onSubmit!();
      return;
    }
    _recompute();
  }

  Widget _buildOverlay(BuildContext context) {
    final trig = _trigger;
    if (trig == null) return const SizedBox.shrink();
    final isCommand = trig.mode == AutocompleteMode.command;

    return Positioned(
      width: _width,
      child: CompositedTransformFollower(
        link: _link,
        showWhenUnlinked: false,
        targetAnchor: Alignment.topLeft,
        followerAnchor: Alignment.bottomLeft,
        offset: const Offset(0, -6),
        child: Material(
          color: Colors.transparent,
          child: Container(
            key: ValueKey('autocomplete-popup-${trig.mode.name}'),
            constraints: const BoxConstraints(maxHeight: 260),
            decoration: BoxDecoration(
              color: NekomataColors.canvas,
              borderRadius: BorderRadius.circular(12),
              border: Border.all(color: NekomataColors.border),
              boxShadow: [
                BoxShadow(
                  color: Colors.black.withValues(alpha: 0.08),
                  blurRadius: 16,
                  offset: const Offset(0, 4),
                ),
              ],
            ),
            child: Column(
              mainAxisSize: MainAxisSize.min,
              crossAxisAlignment: CrossAxisAlignment.stretch,
              children: [
                Container(
                  padding: const EdgeInsets.symmetric(
                    horizontal: 12,
                    vertical: 6,
                  ),
                  decoration: const BoxDecoration(
                    color: NekomataColors.surfaceSubtle,
                    borderRadius: BorderRadius.vertical(
                      top: Radius.circular(11),
                    ),
                    border: Border(
                      bottom: BorderSide(color: NekomataColors.borderSubtle),
                    ),
                  ),
                  child: Row(
                    children: [
                      Icon(
                        isCommand ? Icons.terminal : Icons.alternate_email,
                        size: 13,
                        color: NekomataColors.textMuted,
                      ),
                      const SizedBox(width: 6),
                      Text(
                        isCommand ? '斜杠命令' : '提及资源 (@)',
                        style: const TextStyle(
                          fontSize: 11.5,
                          fontWeight: FontWeight.w600,
                          color: NekomataColors.textSecondary,
                        ),
                      ),
                      const Spacer(),
                      const Text(
                        '↑↓ 选择 · Tab 补全 · Enter 确认',
                        style: TextStyle(
                          fontSize: 10.5,
                          color: NekomataColors.textHint,
                        ),
                      ),
                    ],
                  ),
                ),
                if (_loadingResources && !isCommand && _items.isEmpty)
                  const Padding(
                    padding: EdgeInsets.all(14),
                    child: Row(
                      children: [
                        SizedBox(
                          width: 14,
                          height: 14,
                          child: CircularProgressIndicator(strokeWidth: 2),
                        ),
                        SizedBox(width: 8),
                        Text(
                          '正在加载 MCP 资源…',
                          style: TextStyle(
                            fontSize: 12.5,
                            color: NekomataColors.textMuted,
                          ),
                        ),
                      ],
                    ),
                  )
                else if (_items.isEmpty)
                  Padding(
                    padding: const EdgeInsets.all(14),
                    child: Text(
                      isCommand
                          ? '没有匹配的命令'
                          : '暂无匹配的 MCP 资源，可直接输入 @server/name 或 @uri',
                      style: const TextStyle(
                        fontSize: 12.5,
                        color: NekomataColors.textMuted,
                      ),
                    ),
                  )
                else
                  Flexible(
                    child: ListView.builder(
                      controller: _listScroll,
                      padding: const EdgeInsets.symmetric(vertical: 4),
                      shrinkWrap: true,
                      itemCount: _items.length,
                      itemBuilder: (context, index) {
                        final item = _items[index];
                        final selected = index == _selectedIndex;
                        return InkWell(
                          key: ValueKey('autocomplete-item-${item.id}'),
                          onTap: () => _accept(item, allowAutoSubmit: true),
                          onHover: (hovering) {
                            if (hovering && _selectedIndex != index) {
                              setState(() => _selectedIndex = index);
                            }
                          },
                          child: Container(
                            constraints: const BoxConstraints(minHeight: 44),
                            padding: const EdgeInsets.symmetric(
                              horizontal: 12,
                              vertical: 7,
                            ),
                            color: selected
                                ? NekomataColors.primarySoft
                                : Colors.transparent,
                            child: Row(
                              children: [
                                Expanded(
                                  child: Column(
                                    crossAxisAlignment:
                                        CrossAxisAlignment.start,
                                    mainAxisSize: MainAxisSize.min,
                                    children: [
                                      Text(
                                        item.title,
                                        maxLines: 1,
                                        overflow: TextOverflow.ellipsis,
                                        style: TextStyle(
                                          fontSize: 13,
                                          fontWeight: FontWeight.w600,
                                          fontFamily: 'monospace',
                                          color: selected
                                              ? NekomataColors.primary
                                              : NekomataColors.textPrimary,
                                        ),
                                      ),
                                      if (item.subtitle.isNotEmpty)
                                        Text(
                                          item.subtitle,
                                          maxLines: 1,
                                          overflow: TextOverflow.ellipsis,
                                          style: const TextStyle(
                                            fontSize: 11.5,
                                            color: NekomataColors.textMuted,
                                          ),
                                        ),
                                    ],
                                  ),
                                ),
                                if (item.badge.isNotEmpty) ...[
                                  const SizedBox(width: 8),
                                  Container(
                                    padding: const EdgeInsets.symmetric(
                                      horizontal: 6,
                                      vertical: 2,
                                    ),
                                    decoration: BoxDecoration(
                                      color: selected
                                          ? NekomataColors.canvas
                                          : NekomataColors.surfaceSubtle,
                                      borderRadius: BorderRadius.circular(6),
                                      border: Border.all(
                                        color: NekomataColors.border,
                                      ),
                                    ),
                                    child: Text(
                                      item.badge,
                                      style: const TextStyle(
                                        fontSize: 10.5,
                                        color: NekomataColors.textMuted,
                                      ),
                                    ),
                                  ),
                                ],
                              ],
                            ),
                          ),
                        );
                      },
                    ),
                  ),
              ],
            ),
          ),
        ),
      ),
    );
  }

  @override
  Widget build(BuildContext context) {
    return LayoutBuilder(
      builder: (context, constraints) {
        _width = constraints.maxWidth.isFinite ? constraints.maxWidth : 360;
        return CompositedTransformTarget(
          link: _link,
          child: OverlayPortal(
            controller: _portal,
            overlayChildBuilder: _buildOverlay,
            child: widget.child,
          ),
        );
      },
    );
  }
}
