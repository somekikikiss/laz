package local.laz.app

import android.Manifest
import android.app.Activity
import android.content.Intent
import android.net.Uri
import android.net.VpnService
import android.os.Build
import android.provider.Settings
import io.flutter.embedding.android.FlutterActivity
import io.flutter.embedding.engine.FlutterEngine
import io.flutter.plugin.common.MethodChannel
import org.json.JSONObject

class MainActivity : FlutterActivity() {
    private var asking: Pair<String, MethodChannel.Result>? = null

    override fun configureFlutterEngine(flutterEngine: FlutterEngine) {
        super.configureFlutterEngine(flutterEngine)
        MethodChannel(flutterEngine.dartExecutor.binaryMessenger, "laz").setMethodCallHandler { call, result ->
            when (call.method) {
                "call" -> handle(call.arguments as ByteArray, result)
                "open" -> {
                    val target = call.arguments as String
                    startActivity(if (target == "vpn-settings") Intent(Settings.ACTION_VPN_SETTINGS) else Intent(Intent.ACTION_VIEW, Uri.parse(target)))
                    result.success(null)
                }
                else -> result.notImplemented()
            }
        }
    }

    private fun handle(request: ByteArray, result: MethodChannel.Result) {
        val json = JSONObject(String(request))
        when (json.optString("cmd")) {
            "connect" -> connect(json.optString("id"), result)
            "disconnect" -> {
                expect(result)
                startService(LazVpnService.intent(this, LazVpnService.STOP))
            }
            else -> Core.run(this) {
                val reply = Core.send(request)
                runOnUiThread { result.success(reply) }
            }
        }
    }

    private fun connect(id: String, result: MethodChannel.Result) {
        if (Build.VERSION.SDK_INT >= 33) requestPermissions(arrayOf(Manifest.permission.POST_NOTIFICATIONS), 2)
        val question = VpnService.prepare(this)
        if (question != null) {
            asking = id to result
            @Suppress("DEPRECATION") startActivityForResult(question, 1)
            return
        }
        expect(result)
        startForegroundService(LazVpnService.intent(this, null).putExtra("id", id))
    }

    private fun expect(result: MethodChannel.Result) {
        LazVpnService.waiting = { reply -> runOnUiThread { result.success(reply) } }
    }

    @Deprecated("Deprecated in Java")
    override fun onActivityResult(requestCode: Int, resultCode: Int, data: Intent?) {
        super.onActivityResult(requestCode, resultCode, data)
        val (id, result) = asking?.takeIf { requestCode == 1 } ?: return
        asking = null
        if (resultCode == Activity.RESULT_OK) connect(id, result) else result.error("denied", "Android не разрешил включить VPN", null)
    }
}
