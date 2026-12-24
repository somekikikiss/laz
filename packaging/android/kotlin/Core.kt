package local.laz.app

import android.content.Context
import android.net.ConnectivityManager
import android.net.Network
import android.net.NetworkCapabilities
import android.util.Log
import org.json.JSONObject
import java.io.File
import java.util.concurrent.Executors

/** Ядро на Go (liblaz.so). Все вызовы идут по очереди в одном фоновом потоке. */
object Core {
    init { System.loadLibrary("laz") }

    @JvmStatic private external fun start(dir: String, xray: String, version: String)
    @JvmStatic private external fun call(request: ByteArray): ByteArray
    @JvmStatic external fun network(id: String)
    @JvmStatic external fun tun(fd: Int)

    private val worker = Executors.newSingleThreadExecutor()
    private var ready = false

    fun run(context: Context, work: () -> Unit) {
        val app = context.applicationContext
        worker.execute {
            if (!ready) prepare(app)
            work()
        }
    }

    /** Вызывать только внутри [run]. */
    fun send(request: ByteArray): ByteArray = call(request)

    fun send(vararg fields: Pair<String, Any>): JSONObject =
        JSONObject(String(call(JSONObject(mapOf(*fields)).toString().toByteArray())))

    private fun prepare(app: Context) {
        val info = app.packageManager.getPackageInfo(app.packageName, 0)
        // Списки сайтов лежат в сборке, а Xray читает их как обычные файлы.
        val stamp = File(app.filesDir, "assets-${info.lastUpdateTime}")
        if (!stamp.exists()) {
            for (name in listOf("geoip.dat", "geosite.dat")) {
                val temp = File(app.filesDir, "$name.new")
                app.assets.open(name).use { input -> temp.outputStream().use { input.copyTo(it) } }
                check(temp.renameTo(File(app.filesDir, name)))
            }
            app.filesDir.listFiles { f -> f.name.startsWith("assets-") }?.forEach { it.delete() }
            stamp.createNewFile()
        }
        // Приложение исключено из своего VPN, поэтому сеть по умолчанию для него — настоящая.
        app.getSystemService(ConnectivityManager::class.java)
            .registerDefaultNetworkCallback(object : ConnectivityManager.NetworkCallback() {
                private var current: Network? = null
                // Вызывается сразу после подключения сети и при каждом изменении её свойств.
                override fun onCapabilitiesChanged(network: Network, caps: NetworkCapabilities) {
                    if (network == current || caps.hasTransport(NetworkCapabilities.TRANSPORT_VPN)) return
                    Log.i("Laz", "сеть $current -> $network")
                    current = network
                    Core.network(network.toString())
                }
                override fun onLost(network: Network) { if (network == current) { current = null; Core.network("") } }
            })
        start(app.filesDir.path, File(app.applicationInfo.nativeLibraryDir, "libxray.so").path, info.versionName ?: "")
        ready = true
    }
}
