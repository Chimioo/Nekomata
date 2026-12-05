import 'package:flutter/material.dart';

class ElicitDialog extends StatefulWidget {
  const ElicitDialog({super.key, required this.prompt, required this.options});
  final String prompt;
  final List<String> options;

  @override
  State<ElicitDialog> createState() => _ElicitDialogState();
}

class _ElicitDialogState extends State<ElicitDialog> {
  final _answer = TextEditingController();

  @override
  void dispose() {
    _answer.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: const Text('Input needed'),
      content: SizedBox(
        width: 320,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.stretch,
          children: [
            SelectableText(widget.prompt),
            if (widget.options.isNotEmpty) ...[
              const SizedBox(height: 12),
              for (final o in widget.options)
                Padding(
                  padding: const EdgeInsets.only(bottom: 8),
                  child: OutlinedButton(
                    onPressed: () => Navigator.pop(context, o),
                    child: Text(o),
                  ),
                ),
            ],
            TextField(
              controller: _answer,
              decoration: const InputDecoration(
                labelText: 'Answer',
                border: OutlineInputBorder(),
              ),
              onSubmitted: (v) => Navigator.pop(context, v),
            ),
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: () => Navigator.pop(context),
          child: const Text('Cancel'),
        ),
        FilledButton(
          onPressed: () => Navigator.pop(context, _answer.text),
          child: const Text('Send'),
        ),
      ],
    );
  }
}

/// Device-code login (Plan 09 §6 fallback): the Core already emitted
/// mcp/oauth{auth_url, fallback_code}; the user completes authorization on
/// any device and taps Check until the Core reports complete. [onOpen]
/// launches the system browser (injectable for tests); clipboard copy needs
/// no plugin since all strings render as [SelectableText].
class OAuthDialog extends StatefulWidget {
  const OAuthDialog({
    super.key,
    required this.server,
    required this.authUrl,
    required this.code,
    required this.onCheck,
    required this.onOpen,
  });
  final String server;
  final String authUrl;
  final String code;
  final Future<bool> Function() onCheck;
  final Future<bool> Function() onOpen;

  @override
  State<OAuthDialog> createState() => _OAuthDialogState();
}

class _OAuthDialogState extends State<OAuthDialog> {
  bool _checking = false;
  String? _status;

  Future<void> _check() async {
    setState(() {
      _checking = true;
      _status = null;
    });
    final done = await widget.onCheck();
    if (!mounted) return;
    setState(() => _checking = false);
    if (done) {
      Navigator.pop(context);
    } else {
      setState(
        () => _status =
            'Still waiting — complete authorization, then check again.',
      );
    }
  }

  Future<void> _open() async {
    setState(() {
      _checking = true;
      _status = null;
    });
    final ok = await widget.onOpen();
    if (!mounted) return;
    setState(() {
      _checking = false;
      if (!ok) {
        _status =
            'Could not open a browser — long-press to copy the URL instead.';
      }
    });
  }

  @override
  Widget build(BuildContext context) {
    return AlertDialog(
      title: Text('Authorize ${widget.server}'),
      content: SizedBox(
        width: 320,
        child: Column(
          mainAxisSize: MainAxisSize.min,
          crossAxisAlignment: CrossAxisAlignment.start,
          children: [
            const Text('Open this URL on any device:'),
            const SizedBox(height: 4),
            SelectableText(widget.authUrl),
            const SizedBox(height: 12),
            const Text('Enter this code:'),
            SelectableText(
              widget.code,
              style: const TextStyle(fontSize: 22, fontWeight: FontWeight.bold),
            ),
            if (_status != null) ...[
              const SizedBox(height: 12),
              Text(_status!),
            ],
          ],
        ),
      ),
      actions: [
        TextButton(
          onPressed: _checking ? null : () => Navigator.pop(context),
          child: const Text('Later'),
        ),
        TextButton(
          onPressed: _checking ? null : _open,
          child: const Text('Open browser'),
        ),
        FilledButton(
          onPressed: _checking ? null : _check,
          child: _checking
              ? const SizedBox(
                  width: 16,
                  height: 16,
                  child: CircularProgressIndicator(strokeWidth: 2),
                )
              : const Text('Check'),
        ),
      ],
    );
  }
}
