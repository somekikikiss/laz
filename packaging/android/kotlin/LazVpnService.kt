package local.laz.app

import android.app.Notification
import android.app.NotificationChannel
import android.app.NotificationManager
import android.app.PendingIntent
import android.content.Context
import android.content.Intent
import android.content.pm.ServiceInfo
import android.net.VpnService
import android.os.Build
import org.json.JSONObject

/** Держит туннель. Пока он открыт, весь трафик других программ идёт в него, даже если связь с сервером пропала. */
class LazVpnService : VpnService() {
    override fun onStartCommand(intent: Intent?, flags: Int, startId: Int): Int {
        if (intent?.action == STOP) {
            stop()
            return START_NOT_STICKY
        }
        show()
        // intent == null — Android перезапустил службу; действие VpnService — постоянная VPN.
        val id = intent?.getStringExtra("id") ?: ""
        Core.run(this) {
            val reply = try {
                if (!open) {
                    Core.tun(establish())
                    open = true
                }
                Core.send("cmd" to "connect", "id" to id)
            } catch (e: Exception) {
                JSONObject().put("error", "Туннель не открылся: ${e.message}")
            }
            if (reply.has("error")) close()
            waiting?.invoke(reply.toString().toByteArray())
            waiting = null
        }
        return START_STICKY
    }

    private fun establish(): Int {
        val builder = Builder()
            .setSession("Laz")
            .setMtu(1500)
            .addAddress("10.255.77.1", 30)
            .addRoute("0.0.0.0", 0) // IPv6 не добавлен, поэтому Android его блокирует и мимо туннеля он не уходит
            .addDnsServer("1.1.1.1")
            .addDnsServer("8.8.8.8")
            .addDisallowedApplication(packageName) // сам Xray выходит в сеть напрямую
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) builder.setMetered(false)
        return builder.establish()?.detachFd() ?: throw IllegalStateException("нет разрешения на VPN")
    }

    /** Вызывать только внутри [Core.run]. */
    private fun close() {
        Core.send("cmd" to "disconnect")
        Core.tun(-1)
        open = false
        stopForeground(STOP_FOREGROUND_REMOVE)
        stopSelf()
    }

    private fun stop() = Core.run(this) {
        close()
        waiting?.invoke(Core.send("cmd" to "status").toString().toByteArray())
        waiting = null
    }

    override fun onRevoke() = stop() // включили другую VPN или запретили эту

    private fun show() {
        val manager = getSystemService(NotificationManager::class.java)
        manager.createNotificationChannel(NotificationChannel("vpn", "Работа VPN", NotificationManager.IMPORTANCE_LOW))
        val immutable = PendingIntent.FLAG_IMMUTABLE
        val note = Notification.Builder(this, "vpn")
            .setSmallIcon(R.drawable.ic_status)
            .setContentTitle("Laz включён")
            .setOngoing(true)
            .setContentIntent(PendingIntent.getActivity(this, 0, Intent(this, MainActivity::class.java), immutable))
            .addAction(Notification.Action.Builder(null, "Отключить", PendingIntent.getService(this, 1, intent(this, STOP), immutable)).build())
            .build()
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.UPSIDE_DOWN_CAKE) {
            startForeground(1, note, ServiceInfo.FOREGROUND_SERVICE_TYPE_SYSTEM_EXEMPTED)
        } else {
            startForeground(1, note)
        }
    }

    companion object {
        const val STOP = "local.laz.app.STOP"
        @Volatile private var open = false
        /** Кто ждёт ответа на включение или выключение. */
        @Volatile var waiting: ((ByteArray) -> Unit)? = null

        fun intent(context: Context, action: String?) = Intent(context, LazVpnService::class.java).setAction(action)
    }
}
