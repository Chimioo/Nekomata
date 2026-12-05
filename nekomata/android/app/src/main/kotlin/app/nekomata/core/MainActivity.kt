package app.nekomata.core

import android.content.Intent
import android.os.Build
import io.flutter.embedding.android.FlutterActivity
import io.flutter.embedding.engine.FlutterEngine
import io.flutter.plugin.common.MethodChannel
import java.net.ServerSocket
import java.util.UUID

/**
 * Hosts the Flutter UI and the `app.nekomata/core` method channel.
 *
 * The UI never asks the user for a host/port in the bundled build: `start`
 * fires [CoreService] (which execs `nativeLibraryDir/libnekomata.so`), mints
 * the per-boot bootstrap token, and returns `{host, port, token}` so the
 * normal NMP client can attach over loopback. `stop` is best-effort for a
 * future "shut down local Core" action.
 */
class MainActivity : FlutterActivity() {
    override fun configureFlutterEngine(flutterEngine: FlutterEngine) {
        super.configureFlutterEngine(flutterEngine)
        MethodChannel(
            flutterEngine.dartExecutor.binaryMessenger,
            CHANNEL,
        ).setMethodCallHandler { call, result ->
            when (call.method) {
                "start" -> result.success(startBundledCore())
                "stop" -> {
                    stopService(Intent(this, CoreService::class.java))
                    CoreService.currentPort = 0
                    CoreService.currentToken = ""
                    result.success(null)
                }
                else -> result.notImplemented()
            }
        }
    }

    private fun startBundledCore(): Map<String, Any> {
        // Reuse the live endpoint: CoreService ignores new extras while its
        // child is running, so handing Dart a fresh port would break attach.
        val runningPort = CoreService.currentPort
        val runningToken = CoreService.currentToken
        if (runningPort > 0 && runningToken.isNotEmpty()) {
            return mapOf(
                "host" to "127.0.0.1",
                "port" to runningPort,
                "token" to runningToken,
            )
        }
        val port = ServerSocket(0).use { it.localPort }
        val token = UUID.randomUUID().toString()
        // Publish before the async service start so an immediate retry sees
        // the same endpoint the Core will bind.
        CoreService.currentPort = port
        CoreService.currentToken = token
        val intent = Intent(this, CoreService::class.java)
            .putExtra(CoreService.EXTRA_PORT, port)
            .putExtra(CoreService.EXTRA_BOOTSTRAP_TOKEN, token)
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            startForegroundService(intent)
        } else {
            startService(intent)
        }
        return mapOf("host" to "127.0.0.1", "port" to port, "token" to token)
    }

    companion object {
        private const val CHANNEL = "app.nekomata/core"
    }
}
