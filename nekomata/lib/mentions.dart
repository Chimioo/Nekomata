// @-mentions of MCP resources in chat input (Plan 09 §4 `@` reference).
//
// A mention is `@` at a word boundary followed by non-space text: a full
// URI (`@ui://guide`), a server/name pair (`@docs/guide`), or a server
// directory (`@docs/`). Email-like `user@host` tokens (no boundary) are
// ignored. Trailing sentence punctuation is stripped. Resolution against
// `mcp/resource_list` + `mcp/resource_read` is injected by the caller so
// this module stays pure and unit-testable.
library;

import 'nmp_client.dart';

const int maxMentionChars = 4000;

/// Trailing sentence punctuation stripped from mentions.
const String _trailPunct = '.,;:!?)]}\'"';

/// Extracts @-mention URIs in order of appearance (duplicates removed).
List<String> extractMentions(String text) {
  final found = <String>[];
  final re = RegExp(r'(?:^|[\s\(\[{<])@(\S+)');
  for (final m in re.allMatches(text)) {
    var uri = m.group(1)!;
    while (uri.isNotEmpty && _trailPunct.contains(uri[uri.length - 1])) {
      uri = uri.substring(0, uri.length - 1);
    }
    if (uri.isNotEmpty && !found.contains(uri)) found.add(uri);
  }
  return found;
}

/// A parsed @-mention: either a full URI, or a server-scoped reference.
/// `server/name` addresses one resource by exact name; `server/` lists that
/// server's directory. Bare words without slashes keep the legacy exact-URI
/// match. Tokens containing "://" are always treated as full URIs.
class MentionRef {
  const MentionRef({this.uri, this.server, this.name, this.list = false});
  final String? uri;
  final String? server;
  final String? name;
  final bool list;
}

/// Splits a mention token (without the leading @) into a [MentionRef].
MentionRef parseMentionRef(String token) {
  if (token.contains('://')) return MentionRef(uri: token);
  final slash = token.indexOf('/');
  if (slash < 0) return MentionRef(uri: token);
  final server = token.substring(0, slash);
  final rest = token.substring(slash + 1);
  if (server.isEmpty || server.contains(':')) return MentionRef(uri: token);
  if (rest.isEmpty) return MentionRef(server: server, list: true);
  return MentionRef(server: server, name: rest);
}

/// Resolves each mention via [resolve] (content or null when unknown) and
/// appends a quoted context block per hit. Unresolved mentions are left in
/// place; their URIs are returned for the caller to disclose.
Future<ExpandedMessage> expandMentions(
  String text,
  Future<String?> Function(String uri) resolve,
) async {
  final mentions = extractMentions(text);
  if (mentions.isEmpty) return ExpandedMessage(text, const []);
  final buf = StringBuffer(text);
  final missing = <String>[];
  for (final uri in mentions) {
    final body = await resolve(uri);
    if (body == null) {
      missing.add(uri);
      continue;
    }
    var clipped = body;
    var note = '';
    if (clipped.length > maxMentionChars) {
      clipped = clipped.substring(0, maxMentionChars);
      note = '\n…[truncated ${body.length - maxMentionChars} chars]';
    }
    buf.write('\n\n[@$uri]\n$clipped$note');
  }
  return ExpandedMessage(buf.toString(), missing);
}

class ExpandedMessage {
  const ExpandedMessage(this.text, this.missing);
  final String text;
  final List<String> missing;
}

/// Resolves one @-mention against the MCP resource directory: exact URI
/// first, then server-scoped `server/name` (exact, then case-insensitive)
/// and `server/` directory listing. Unknown or failed lookups return null
/// so the mention is left in place and disclosed, never silently dropped.
Future<String?> resolveMention(NmpClientBase client, String token) async {
  Map<String, dynamic> list;
  try {
    list = await client.request('mcp/resource_list', {});
  } catch (_) {
    return null;
  }
  final resources = (list['resources'] as List? ?? [])
      .map((e) => (e as Map).cast<String, dynamic>())
      .toList();
  for (final r in resources) {
    if (r['uri']?.toString() == token) return _readMentionResource(client, r);
  }
  final ref = parseMentionRef(token);
  if (ref.uri != null || ref.server == null) return null;
  final mine = resources
      .where((r) => r['server']?.toString() == ref.server)
      .toList();
  if (mine.isEmpty) return null;
  if (ref.list) {
    final lines =
        mine.map((r) => '${r['name'] ?? r['uri']} — ${r['uri']}').toList()
          ..sort();
    return 'Resources on ${ref.server}:\n${lines.join('\n')}';
  }
  final name = ref.name;
  if (name == null) return null;
  for (final r in mine) {
    if (r['name']?.toString() == name) return _readMentionResource(client, r);
  }
  for (final r in mine) {
    if ((r['name']?.toString() ?? '').toLowerCase() == name.toLowerCase()) {
      return _readMentionResource(client, r);
    }
  }
  return null;
}

Future<String?> _readMentionResource(
  NmpClientBase client,
  Map<String, dynamic> r,
) async {
  final server = r['server']?.toString() ?? '';
  final uri = r['uri']?.toString() ?? '';
  if (server.isEmpty || uri.isEmpty) return null;
  try {
    final res = await client.request('mcp/resource_read', {
      'server': server,
      'uri': uri,
    });
    return res['text']?.toString();
  } catch (_) {
    return null;
  }
}
