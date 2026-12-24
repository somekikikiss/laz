import SwiftUI

/// Проверяет, вышла ли новая версия Laz на GitHub. Сама ничего не скачивает и не ставит.
@MainActor
final class Updates: ObservableObject {
    nonisolated static let repo = "somekikikiss/laz"
    static let page = URL(string: "https://github.com/\(repo)/releases/latest")!

    @Published var found: String? // номер новой версии
    @Published var message = ""
    @Published var busy = false
    @AppStorage("updatesAuto") var auto = true
    @AppStorage("updatesCheckedAt") private var checkedAt = 0.0

    init(polling: Bool = true) {
        guard polling else { return }
        Task { [weak self] in
            while let self {
                if self.auto, Date.now.timeIntervalSince1970 - self.checkedAt > 24 * 3600 { await self.check() }
                try? await Task.sleep(for: .seconds(3600))
            }
        }
    }

    func check() async {
        guard !busy else { return }
        busy = true
        defer { busy = false }
        do {
            let latest = try await Self.latest()
            checkedAt = Date.now.timeIntervalSince1970
            guard let latest else {
                (found, message) = (nil, "Выпусков на GitHub пока нет")
                return
            }
            let newer = latest.compare(appVersion, options: .numeric) == .orderedDescending
            (found, message) = newer ? (latest, "Вышла версия \(latest)") : (nil, "У вас последняя версия")
        } catch {
            message = "Проверить не удалось: \(error.localizedDescription)"
        }
    }

    /// Возвращает номер последнего выпуска или nil, если выпусков нет.
    private static func latest() async throws -> String? {
        struct Release: Decodable { var tagName: String }
        var request = URLRequest(url: URL(string: "https://api.github.com/repos/\(repo)/releases/latest")!, timeoutInterval: 15)
        request.setValue("Laz", forHTTPHeaderField: "User-Agent")
        let (data, response) = try await URLSession(configuration: .ephemeral).data(for: request)
        switch (response as? HTTPURLResponse)?.statusCode {
        case 200:
            let decoder = JSONDecoder()
            decoder.keyDecodingStrategy = .convertFromSnakeCase
            return clean(try decoder.decode(Release.self, from: data).tagName)
        case 404: // репозиторий закрыт: без входа GitHub его не показывает
            return try await Task.detached { try viaGitHubCLI() }.value
        case let code:
            throw LazError("GitHub ответил \(code ?? 0)")
        }
    }

    private nonisolated static func clean(_ tag: String) -> String {
        let tag = tag.trimmingCharacters(in: .whitespacesAndNewlines)
        return tag.hasPrefix("v") ? String(tag.dropFirst()) : tag
    }

    /// Спрашивает через программу gh, если она установлена. Токен остаётся у неё, Laz его не видит.
    private nonisolated static func viaGitHubCLI() throws -> String? {
        guard let gh = ["/opt/homebrew/bin/gh", "/usr/local/bin/gh"].first(where: FileManager.default.isExecutableFile) else {
            throw LazError("репозиторий закрыт, нужна программа gh со входом в GitHub")
        }
        let p = Process(), out = Pipe(), err = Pipe()
        p.executableURL = URL(fileURLWithPath: gh)
        p.arguments = ["api", "repos/\(repo)/releases/latest", "--jq", ".tag_name"]
        (p.standardOutput, p.standardError) = (out, err)
        try p.run()
        DispatchQueue.global().asyncAfter(deadline: .now() + 20) { if p.isRunning { p.terminate() } }
        let text = String(decoding: out.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self)
        let problem = String(decoding: err.fileHandleForReading.readDataToEndOfFile(), as: UTF8.self)
        p.waitUntilExit()
        if p.terminationStatus == 0 { return clean(text) }
        if problem.contains("404") { return nil }
        throw LazError("программа gh не получила ответ, попробуйте позже или проверьте вход в GitHub")
    }
}
