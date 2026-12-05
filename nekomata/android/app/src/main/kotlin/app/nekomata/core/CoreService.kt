package app.nekomata.core

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.Service
import android.content.Context
import android.content.Intent
import android.os.Build
import android.os.IBinder
import android.util.Log
import java.io.File
import java.net.ServerSocket
import java.util.UUID

/**
 * Minimal M5 foreground-service shell (Plan 16 §3, default方案A).
 *
 * Launches the Core executable (`libnekomata.so`, built by
 * `scripts/build-android.sh` into jniLibs/arm64-v8a) via `Runtime.exec()` on
 * `nativeLibraryDir`, serving NMP on loopback with a random port. The UI
 * connects to that port with the existing TCP bearer (`EndpointPage`
 * host/port fields); no new transport is introduced here.
 *
 * Lifecycle: [onCreate] posts a persistent notification and calls
 * `startForeground`; [onStartCommand] (re)starts the Core process;
 * [onDestroy] destroys the child process and tears down the foreground
 * state so a kill → restart re-attaches via `thread/attach` (Plan 14 §7).
 * Storage is the app-private `filesDir` (SAF shared files stay on the
 * Flutter side via the blob channel); Keystore stays UI-owned (Plan 04 §4),
 * the Core never touches the Java Keystore. Root `su` is intentionally
 * unsupported here.
 *
 * M5 Keystore custody (Plan 04 §4 / 16 §3): per boot the service mints a
 * random [EXTRA_BOOTSTRAP_TOKEN], hands it to the UI via the start Intent
 * extra and to the Core via process environment
 * (`NEKOMATA_BOOTSTRAP_TOKEN`). The UI presents it at `initialize` (see
 * `gateway/bootstrap.go`); the Core holds it in memory only and never
 * logs it. A foreign loopback process cannot guess it, so it cannot
 * impersonate the UI to push secrets via `provider/setSecret`.
 */
class CoreService : Service() {
    private var core: Process? = null
    private var port: Int = 0
    private var bootstrapToken: String = ""

    override fun onBind(intent: Intent?): IBinder? = null

    override fun onCreate() {
        super.onCreate()
        ensureChannel()
        startForeground(NOTIF_ID, buildNotification("starting…"))
    }

    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        val wantPort = intent?.getIntExtra(EXTRA_PORT, 0) ?: 0
        if (core == null) {
            // Prefer the intent (normal UI start), then the endpoint already
            // published by MainActivity/currentPort, then a fresh one.
            port = if (wantPort > 0) wantPort
                   else if (currentPort > 0) currentPort
                   else pickPort()
            // Per-boot token, also visible to the UI via the start Intent.
            bootstrapToken = intent?.getStringExtra(EXTRA_BOOTSTRAP_TOKEN)
                ?.takeIf { it.isNotBlank() }
                ?: currentToken.takeIf { it.isNotBlank() }
                ?: UUID.randomUUID().toString()
            val ok = startCore(port, bootstrapToken)
            val mgr = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
            mgr.notify(NOTIF_ID, buildNotification(if (ok) "Core 127.0.0.1:$port" else "Core failed to start"))
            if (!ok) {
                currentPort = 0
                currentToken = ""
                stopSelf()
            }
        }
        // Kill → restart recovers via attach; keep the service alive.
        return START_STICKY
    }

    override fun onDestroy() {
        try {
            core?.destroy()
        } catch (_: Exception) {
        }
        core = null
        currentPort = 0
        currentToken = ""
        try {
            stopForeground(STOP_FOREGROUND_REMOVE)
        } catch (_: Exception) {
        }
        super.onDestroy()
    }

    private fun projectDir(): File {
        val dir = File(filesDir, "project")
        if (!dir.exists()) dir.mkdirs()
        return dir
    }

    private fun startCore(port: Int, token: String): Boolean {
        return try {
            val lib = File(applicationInfo.nativeLibraryDir, "libnekomata.so")
            if (!lib.exists()) return false
            // exec-from-nativeLibraryDir requires extractNativeLibs=true
            // (see AndroidManifest + doctor android-extract).
            val pb = ProcessBuilder(
                lib.absolutePath,
                "serve",
                "--listen", "127.0.0.1:$port",
                "--project", projectDir().absolutePath,
            )
            // Token via environment (never argv: argv leaks into logcat and
            // process listings); the Core reads NEKOMATA_BOOTSTRAP_TOKEN.
            pb.environment()["NEKOMATA_BOOTSTRAP_TOKEN"] = token
            pb.directory(projectDir())
            pb.redirectErrorStream(true)
            val process = pb.start()
            core = process
            currentPort = port
            currentToken = token
            // Drain the merged stdout/stderr: the Core logs readiness and tool
            // activity, and an unread pipe would eventually block it.
            Thread {
                try {
                    process.inputStream.bufferedReader().useLines { lines ->
                        lines.forEach { Log.i(TAG, it) }
                    }
                } catch (_: Exception) {
                } finally {
                    if (core === process) {
                        core = null
                        currentPort = 0
                        currentToken = ""
                        Log.i(TAG, "Core process exited")
                    }
                }
            }.apply {
                name = "nekomata-core-log"
                isDaemon = true
                start()
            }
            true
        } catch (e: Exception) {
            Log.e(TAG, "startCore failed", e)
            core = null
            false
        }
    }

    private fun pickPort(): Int {
        // Random loopback port, passed to Core via --listen (Plan 16 §3).
        // A TOCTOU race with another binder is acceptable for the shell;
        // a clash surfaces as a serve bind error in logcat.
        ServerSocket(0).use { return it.localPort }
    }

    private fun ensureChannel() {
        if (Build.VERSION.SDK_INT < Build.VERSION_CODES.O) return
        val mgr = getSystemService(Context.NOTIFICATION_SERVICE) as NotificationManager
        if (mgr.getNotificationChannel(CHANNEL_ID) == null) {
            mgr.createNotificationChannel(
                NotificationChannel(CHANNEL_ID, "Nekomata Core", NotificationManager.IMPORTANCE_LOW)
            )
        }
    }

    private fun buildNotification(text: String): Notification {
        val builder = if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            Notification.Builder(this, CHANNEL_ID)
        } else {
            @Suppress("DEPRECATION")
            Notification.Builder(this)
        }
        return builder
            .setContentTitle("Nekomata Core")
            .setContentText(text)
            .setSmallIcon(android.R.drawable.stat_notify_sync)
            .setOngoing(true)
            .build()
    }

    companion object {
        const val EXTRA_PORT = "nekomata_port"

        /** Per-boot loopback UI token (M5 Keystore custody). The UI reads
         * this extra from the start Intent and presents it at `initialize`;
         * the service passes the same value to the Core via environment. */
        const val EXTRA_BOOTSTRAP_TOKEN = "nekomata_bootstrap_token"

        /** Current endpoint, shared with MainActivity so a second
         * `start` from Dart reuses the running process instead of minting a
         * port/token the Core never saw. */
        @Volatile
        var currentPort: Int = 0

        @Volatile
        var currentToken: String = ""

        private const val TAG = "NekomataCore"
        private const val CHANNEL_ID = "nekomata-core"
        private const val NOTIF_ID = 1701
    }
}
