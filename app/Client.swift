import AppKit
import Foundation

struct Server: Codable, Identifiable, Equatable {
    var id, subId, name, address, transport: String
    var delayMs: Int
}

struct Subscription: Codable, Identifiable, Equatable {
    var id, name, host, error: String
    var updatedAt: String
}

struct Rule: Codable, Equatable {
    var action, value: String
    var enabled: Bool
}

struct Settings: Codable, Equatable {
    var killSwitch = true, autoSelect = true, ruDirect = true, global = false
    var bypassHosts: [String] = []
    var subHours = 12
    var dnsProtect = false, geoAuto = true
}

struct Status: Codable, Equatable {
    var phase = "off", message = "", selectedId = "", currentId = ""
    var since = 0
    var killSwitchOn = false
    var servers: [Server] = []
    var subscriptions: [Subscription] = []
    var rules: [Rule] = []
    var settings = Settings()
    var version = ""
    var traffic = Traffic()
    var dnsOn = false, dnsError = ""
    var geoCheckedAt = 0, geoError = "", geoBusy = false
}

struct Traffic: Codable, Equatable {
    var down = 0, up = 0, downRate = 0, upRate = 0, directDown = 0, directUp = 0
}

struct SiteCheck: Codable, Equatable {
    var host, ip, route, reason: String
}

struct Request: Encodable {
    var cmd: String
    var id, text, name: String?
    var rules: [Rule]?
    var settings: Settings?
}

struct Response: Decodable {
    var error, info: String?
    var status: Status?
    var logs: [String]?
    var check: SiteCheck?
}

struct LazError: LocalizedError {
    var errorDescription: String?
    init(_ text: String) { errorDescription = text }
}

/// Один запрос к демону через unix-сокет. Блокирует поток, вызывать только в фоне.
func callDaemon(_ request: Request) throws -> Response {
    let path = ProcessInfo.processInfo.environment["LAZ_SOCKET"] ?? "/var/run/laz.sock"
    let fd = socket(AF_UNIX, SOCK_STREAM, 0)
    guard fd >= 0 else { throw LazError("не удалось создать сокет") }
    defer { close(fd) }
    var one: Int32 = 1
    setsockopt(fd, SOL_SOCKET, SO_NOSIGPIPE, &one, socklen_t(MemoryLayout<Int32>.size))
    var limit = timeval(tv_sec: 120, tv_usec: 0)
    setsockopt(fd, SOL_SOCKET, SO_RCVTIMEO, &limit, socklen_t(MemoryLayout<timeval>.size))

    var addr = sockaddr_un()
    addr.sun_family = sa_family_t(AF_UNIX)
    guard path.utf8.count < MemoryLayout.size(ofValue: addr.sun_path) else { throw LazError("слишком длинный путь к сокету") }
    withUnsafeMutableBytes(of: &addr.sun_path) { $0.copyBytes(from: path.utf8) }
    let connected = withUnsafePointer(to: &addr) {
        $0.withMemoryRebound(to: sockaddr.self, capacity: 1) { connect(fd, $0, socklen_t(MemoryLayout<sockaddr_un>.size)) }
    }
    guard connected == 0 else { throw LazError("служба Laz не запущена") }

    let encoder = JSONEncoder()
    encoder.keyEncodingStrategy = .convertToSnakeCase
    let body = try encoder.encode(request)
    try body.withUnsafeBytes { raw in
        var sent = 0
        while sent < raw.count {
            let n = write(fd, raw.baseAddress! + sent, raw.count - sent)
            guard n > 0 else { throw LazError("служба закрыла соединение") }
            sent += n
        }
    }
    var data = Data()
    var buffer = [UInt8](repeating: 0, count: 65536)
    while true {
        let n = read(fd, &buffer, buffer.count)
        guard n >= 0 else { throw LazError("служба не ответила вовремя") }
        if n == 0 { break }
        data.append(contentsOf: buffer[0..<n])
    }
    let decoder = JSONDecoder()
    decoder.keyDecodingStrategy = .convertFromSnakeCase
    let response = try decoder.decode(Response.self, from: data)
    if let error = response.error, !error.isEmpty { throw LazError(error) }
    return response
}

let appVersion = Bundle.main.infoDictionary?["CFBundleShortVersionString"] as? String ?? ""

/// Переводит «госуслуги.рф» в вид xn--…, который понимает служба. Остальное не меняет.
func asciiHost(_ text: String) -> String {
    let text = text.trimmingCharacters(in: .whitespaces)
    guard !text.allSatisfy(\.isASCII) else { return text }
    return URL(string: text.contains("://") ? text : "https://" + text)?.host() ?? text
}

@MainActor
final class Meter: ObservableObject {
    @Published var traffic = Traffic()
}

@MainActor
final class Store: ObservableObject {
    @Published var status = Status()
    let meter = Meter()
    @Published var online = false
    @Published var loaded = false
    @Published var busy = false
    @Published var logs: [String] = []
    @Published var notice: String?
    @Published var outdated = false // служба осталась от другой версии приложения
    @Published var updating = false
    @Published var updateFailed = false // служба не смогла обновиться сама, нужен пароль
    @Published var site: SiteCheck?
    @Published var checking = false

    init() {
        Task { [weak self] in
            while let self {
                await self.refresh()
                try? await Task.sleep(for: .seconds(Self.windowVisible ? 1 : 5)) // значку в строке меню хватает и пяти
            }
        }
    }

    private static var windowVisible: Bool {
        NSApp?.windows.contains { $0.canBecomeMain && $0.occlusionState.contains(.visible) } ?? false
    }

    /// Трафик меняется каждую секунду, поэтому он отдельно: иначе вместе с ним перерисовывались бы всё окно и меню.
    private func accept(_ new: Status) {
        if new.traffic != meter.traffic { meter.traffic = new.traffic }
        var s = new
        s.traffic = Traffic()
        if s != status { status = s }
    }

    var current: Server? {
        status.servers.first { $0.id == (status.phase == "off" ? status.selectedId : status.currentId) }
    }

    func refresh() async {
        let result = await Task.detached { Result { try callDaemon(Request(cmd: "status")) } }.value
        switch result {
        case .success(let r):
            if let s = r.status { accept(s) }
            if !online { online = true }
            let old = r.status.map { $0.version != appVersion } ?? true
            if outdated != old { outdated = old }
        case .failure(let e):
            // Старая служба не знает новых полей, поэтому её ответ не разбирается.
            let old = e is DecodingError
            if outdated != old { outdated = old }
            if online { online = false }
        }
        if !loaded { loaded = true }
        updateServiceIfNeeded()
    }

    func send(_ request: Request) {
        busy = true
        Task {
            let result = await Task.detached { Result { try callDaemon(request) } }.value
            busy = false
            switch result {
            case .success(let r):
                if let s = r.status { accept(s) }
                if let l = r.logs { logs = l }
                if let i = r.info, !i.isEmpty { notice = i }
            case .failure(let e):
                notice = e.localizedDescription
                await refresh()
            }
        }
    }

    /// Просит службу обновиться до версии приложения. Пароль не нужен: она сама проверяет подпись сборки.
    private func updateServiceIfNeeded() {
        guard outdated, !updating, !updateFailed, !busy, let dir = Bundle.main.resourcePath else { return }
        updating = true
        Task {
            let request = Request(cmd: "update", text: dir + "/bin")
            var ok = await Task.detached { (try? callDaemon(request)) != nil }.value
            if ok {
                // Служба перезапускается; launchd может выждать до десяти секунд.
                ok = false
                for _ in 0..<30 where !ok {
                    try? await Task.sleep(for: .seconds(1))
                    await refresh()
                    ok = online && !outdated
                }
            }
            updateFailed = !ok
            updating = false
        }
    }

    func check(_ text: String) {
        checking = true
        Task {
            let request = Request(cmd: "check", text: asciiHost(text))
            let result = await Task.detached { Result { try callDaemon(request) } }.value
            checking = false
            switch result {
            case .success(let r): site = r.check
            case .failure(let e): site = nil; notice = e.localizedDescription
            }
        }
    }

    func toggle() { send(Request(cmd: status.phase == "off" ? "connect" : "disconnect")) }

    func change(_ edit: (inout Settings) -> Void) {
        var s = status.settings
        edit(&s)
        send(Request(cmd: "settings", settings: s))
    }

    /// Ставит или удаляет службу. Пароль спрашивает сама macOS, приложение его не видит.
    func runAsAdmin(script: String, args: [String]) {
        guard let path = Bundle.main.path(forResource: script, ofType: "sh") else {
            notice = "В приложении нет файла \(script).sh"
            return
        }
        busy = true
        Task {
            let error: String? = await Task.detached {
                let p = Process()
                p.executableURL = URL(fileURLWithPath: "/usr/bin/osascript")
                p.arguments = [
                    "-e", "on run argv",
                    "-e", "set c to \"/bin/bash\"",
                    "-e", "repeat with a in argv",
                    "-e", "set c to c & \" \" & quoted form of a",
                    "-e", "end repeat",
                    "-e", "do shell script c with administrator privileges",
                    "-e", "end run", path,
                ] + args
                let pipe = Pipe()
                p.standardError = pipe
                p.standardOutput = FileHandle.nullDevice
                do { try p.run() } catch { return error.localizedDescription }
                let out = pipe.fileHandleForReading.readDataToEndOfFile()
                p.waitUntilExit()
                if p.terminationStatus == 0 { return nil }
                let text = String(decoding: out, as: UTF8.self)
                return text.contains("-128") ? "Отменено" : text
            }.value
            busy = false
            updateFailed = false
            if let error { notice = error; updateFailed = true }
            await refresh()
        }
    }

    func install() {
        runAsAdmin(script: "install", args: [Bundle.main.resourcePath! + "/bin", String(getuid())])
    }
}
