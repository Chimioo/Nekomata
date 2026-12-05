import 'dart:typed_data';

import 'package:flutter/material.dart';
import 'package:url_launcher/url_launcher.dart';

import '../../codex_shell.dart';
import '../../nmp_client.dart';
import '../../ui_tokens.dart';
import '../chat/chat_page.dart';

class EndpointPage extends StatefulWidget {
  const EndpointPage({super.key});

  @override
  State<EndpointPage> createState() => _EndpointPageState();
}

class _EndpointPageState extends State<EndpointPage> {
  final _host = TextEditingController(text: '127.0.0.1');
  final _port = TextEditingController(text: '7788');
  final _noiseLocal = TextEditingController();
  final _noisePeer = TextEditingController();
  final _bootstrap = TextEditingController();
  String _noiseMode = 'off';
  bool _ws = false;
  bool _busy = false;
  String _status = 'disconnected';
  String? _error;

  Future<bool> _openUrl(Uri url) async {
    try {
      return await launchUrl(url, mode: LaunchMode.externalApplication);
    } catch (_) {
      return false;
    }
  }

  @override
  void dispose() {
    _host.dispose();
    _port.dispose();
    _noiseLocal.dispose();
    _noisePeer.dispose();
    _bootstrap.dispose();
    super.dispose();
  }

  Uint8List? _parseKey(TextEditingController c, String label) {
    final t = c.text.trim();
    if (t.isEmpty) return null;
    try {
      return NmpClient.parseNoiseKey(t);
    } catch (_) {
      throw FormatException('$label: want 32 raw bytes, base64 or hex');
    }
  }

  Future<void> _connect() async {
    setState(() {
      _busy = true;
      _error = null;
    });
    late final Uint8List? localKey;
    late final Uint8List? peerKey;
    try {
      localKey = _parseKey(_noiseLocal, 'Local static key');
      peerKey = _parseKey(_noisePeer, 'Peer static');
    } catch (e) {
      setState(() {
        _busy = false;
        _error = e.toString();
      });
      return;
    }
    final client = NmpClient(
      host: _host.text.trim(),
      port: int.tryParse(_port.text.trim()) ?? 7788,
      useWebSocket: _ws,
      noiseMode: _noiseMode == 'off' ? null : _noiseMode,
      noiseStatic: localKey,
      noisePeerStatic: peerKey,
      bootstrapToken: _bootstrap.text.trim().isEmpty
          ? null
          : _bootstrap.text.trim(),
    );
    try {
      await client.connect();
      if (!mounted) return;
      await Navigator.of(context).push(
        MaterialPageRoute(
          builder: (_) => CodexShell(
            client: client,
            openUrl: _openUrl,
            chatBuilder: (context, thread, {initialMessage}) => ChatPage(
              key: ValueKey('chat-${thread['id']}'),
              client: client,
              thread: thread,
              openUrl: _openUrl,
              initialMessage: initialMessage,
            ),
            draftChatBuilder: (context, ensureThread, workspacePicker) =>
                ChatPage(
                  client: client,
                  thread: const {},
                  openUrl: _openUrl,
                  onCreateThread: ensureThread,
                  emptyHeader: workspacePicker,
                ),
          ),
        ),
      );
      setState(() => _status = 'disconnected');
    } catch (e) {
      setState(() => _error = e.toString());
    } finally {
      if (mounted) setState(() => _busy = false);
    }
  }

  @override
  Widget build(BuildContext context) {
    return Scaffold(
      appBar: AppBar(
        title: const Text('Nekomata'),
        bottom: const PreferredSize(
          preferredSize: Size.fromHeight(1),
          child: Divider(height: 1),
        ),
      ),
      body: Center(
        child: FadeSlideIn(
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 440),
            child: Container(
              margin: const EdgeInsets.all(20),
              decoration: BoxDecoration(
                color: NekomataColors.canvas,
                borderRadius: BorderRadius.circular(16),
                border: Border.all(color: NekomataColors.border),
                boxShadow: [
                  BoxShadow(
                    color: Colors.black.withValues(alpha: 0.03),
                    blurRadius: 16,
                    offset: const Offset(0, 4),
                  ),
                ],
              ),
              child: Material(
                type: MaterialType.transparency,
                child: ListView(
                  padding: const EdgeInsets.all(24),
                  shrinkWrap: true,
                  children: [
                  const Text(
                    'Connect to a Core',
                    style: TextStyle(
                      fontSize: 20,
                      fontWeight: FontWeight.w600,
                      color: NekomataColors.textPrimary,
                    ),
                  ),
                  const SizedBox(height: 6),
                  Text(
                    _status,
                    style: const TextStyle(
                      fontSize: 12.5,
                      color: NekomataColors.textMuted,
                    ),
                  ),
                  const SizedBox(height: 20),
                  TextField(
                    controller: _host,
                    decoration: const InputDecoration(
                      labelText: 'Host',
                      border: OutlineInputBorder(),
                    ),
                  ),
                  const SizedBox(height: 12),
                  TextField(
                    controller: _port,
                    keyboardType: TextInputType.number,
                    decoration: const InputDecoration(
                      labelText: 'Port',
                      border: OutlineInputBorder(),
                    ),
                  ),
                  const SizedBox(height: 8),
                  SwitchListTile(
                    value: _ws,
                    onChanged: (v) => setState(() => _ws = v),
                    title: const Text('Use WebSocket (/nmp)'),
                    contentPadding: EdgeInsets.zero,
                  ),
                  const SizedBox(height: 8),
                  DropdownButtonFormField<String>(
                    initialValue: _noiseMode,
                    decoration: const InputDecoration(
                      labelText: 'Noise E2E',
                      border: OutlineInputBorder(),
                    ),
                    items: const [
                      DropdownMenuItem(value: 'off', child: Text('Off')),
                      DropdownMenuItem(
                        value: 'xx',
                        child: Text('XX (opportunistic)'),
                      ),
                      DropdownMenuItem(
                        value: 'ik',
                        child: Text('IK (pinned peer)'),
                      ),
                    ],
                    onChanged: (v) => setState(() => _noiseMode = v ?? 'off'),
                  ),
                  if (_noiseMode != 'off') ...[
                    const SizedBox(height: 12),
                    TextField(
                      controller: _noiseLocal,
                      decoration: const InputDecoration(
                        labelText: 'Local static key (optional)',
                        hintText: 'base64 or hex; empty = ephemeral',
                        border: OutlineInputBorder(),
                      ),
                    ),
                  ],
                  if (_noiseMode == 'ik') ...[
                    const SizedBox(height: 12),
                    TextField(
                      controller: _noisePeer,
                      decoration: const InputDecoration(
                        labelText: 'Peer static (responder noise_pub)',
                        hintText: 'base64 or hex from serve log / pair QR',
                        border: OutlineInputBorder(),
                      ),
                    ),
                  ],
                  const SizedBox(height: 12),
                  TextField(
                    controller: _bootstrap,
                    decoration: const InputDecoration(
                      labelText: 'Bootstrap token (optional, M5)',
                      hintText:
                          'per-boot token from CoreService; empty = disabled',
                      border: OutlineInputBorder(),
                    ),
                  ),
                  const SizedBox(height: 18),
                  FilledButton.icon(
                    onPressed: _busy ? null : _connect,
                    icon: _busy
                        ? const SizedBox(
                            width: 18,
                            height: 18,
                            child: CircularProgressIndicator(
                              strokeWidth: 2,
                              color: Colors.white,
                            ),
                          )
                        : const Icon(Icons.link),
                    label: Text(_busy ? 'Connecting…' : 'Connect'),
                  ),
                  if (_error != null) ...[
                    const SizedBox(height: 16),
                    Text(
                      _error!,
                      style: TextStyle(
                        color: Theme.of(context).colorScheme.error,
                      ),
                    ),
                  ],
                ],
                ),
              ),
            ),
          ),
        ),
      ),
    );
  }
}

