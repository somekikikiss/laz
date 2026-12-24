import SwiftUI

@main
struct LazApp: App {
    @StateObject private var store = Store()
    @StateObject private var updates = Updates()

    var body: some Scene {
        Window("Laz", id: "main") {
            RootView().environmentObject(store).environmentObject(updates).frame(minWidth: 720, minHeight: 540)
        }
        MenuBarExtra {
            MenuContent().environmentObject(store)
        } label: {
            Image(nsImage: Look(store).menuIcon).accessibilityLabel("Laz: \(Look(store).title)")
        }
    }
}

/// Внешний вид состояния: одно место для окна и меню.
@MainActor
struct Look {
    let title: String, light: Color, menuIcon: NSImage

    init(_ store: Store) {
        guard store.online else {
            (title, light, menuIcon) = ("Служба не запущена", Theme.dusk, Self.dark)
            return
        }
        switch store.status.phase {
        case "on": (title, light, menuIcon) = ("Подключено", Theme.lemon, Self.lit)
        case "connecting": (title, light, menuIcon) = ("Подключаюсь", Theme.lemon, Self.half)
        case "reconnecting": (title, light, menuIcon) = ("Восстанавливаю связь", Theme.lemon, Self.half)
        default: (title, light, menuIcon) = ("Отключено", Theme.dusk, Self.dark)
        }
    }

    // Строка меню одноцветная, поэтому состояние видно по форме: контур, контур со светом, сплошной знак.
    private static let dark = glyph(solid: false, light: false)
    private static let half = glyph(solid: false, light: true)
    private static let lit = glyph(solid: true, light: false)

    private static func glyph(solid: Bool, light: Bool) -> NSImage {
        let image = NSImage(size: NSSize(width: 18, height: 18), flipped: true) { rect in
            guard let c = NSGraphicsContext.current?.cgContext else { return false }
            let box = rect.insetBy(dx: 1.5, dy: 1.5)
            c.setLineWidth(1.2)
            c.setLineJoin(.round)
            c.addPath(Gate().path(in: box).cgPath)
            c.drawPath(using: solid ? .fillStroke : .stroke)
            if light {
                c.addPath(Light().path(in: box).cgPath)
                c.fillPath()
            }
            return true
        }
        image.isTemplate = true
        return image
    }
}

struct MenuContent: View {
    @EnvironmentObject var store: Store
    @Environment(\.openWindow) private var openWindow

    var body: some View {
        Text(Look(store).title)
        if store.online {
            Button(store.status.phase == "off" ? "Подключить" : "Отключить") { store.toggle() }
                .disabled(store.status.servers.isEmpty)
            Menu("Сервер") {
                ForEach(store.status.servers) { s in
                    Button((s.id == store.status.selectedId ? "✓ " : "") + s.name) { store.send(Request(cmd: "connect", id: s.id)) }
                }
            }
            Toggle("Всё через VPN", isOn: Binding(get: { store.status.settings.global }, set: { v in store.change { $0.global = v } }))
        }
        Divider()
        Button("Открыть окно") {
            openWindow(id: "main")
            NSApp.activate()
        }
        // VPN держит служба, поэтому выход из приложения его не отключает.
        Button(store.status.phase == "off" ? "Выйти" : "Выйти (VPN останется включён)") { NSApp.terminate(nil) }
    }
}

enum Page: String, CaseIterable, Identifiable {
    case home = "Подключение", servers = "Серверы", rules = "Правила", settings = "Настройки", logs = "Журнал"
    var id: Self { self }
    var icon: String {
        switch self {
        case .home: "power"
        case .servers: "server.rack"
        case .rules: "arrow.triangle.branch"
        case .settings: "gearshape"
        case .logs: "text.alignleft"
        }
    }
}

struct RootView: View {
    @EnvironmentObject var store: Store
    @State private var page: Page? = .home

    var body: some View {
        NavigationSplitView {
            List(Page.allCases, selection: $page) { Label($0.rawValue, systemImage: $0.icon) }
                .navigationSplitViewColumnWidth(190)
        } detail: {
            Group {
                if !store.loaded {
                    ProgressView()
                } else if store.updating {
                    ProgressView("Обновляю службу. VPN вернётся через несколько секунд").controlSize(.large)
                } else if !store.online || store.outdated {
                    InstallView()
                } else {
                    switch page ?? .home {
                    case .home: HomeView()
                    case .servers: ServersView()
                    case .rules: RulesView()
                    case .settings: SettingsView()
                    case .logs: LogsView()
                    }
                }
            }
            .navigationTitle((page ?? .home).rawValue)
            .toolbar { if store.busy { ToolbarItem { ProgressView().controlSize(.small) } } }
        }
        .alert("Laz", isPresented: Binding(get: { store.notice != nil }, set: { if !$0 { store.notice = nil } })) {
            Button("Понятно") {}
        } message: {
            Text(store.notice ?? "")
        }
    }
}

struct InstallView: View {
    @EnvironmentObject var store: Store
    var body: some View {
        ContentUnavailableView {
            Label {
                Text(store.outdated ? "Обновите системную службу" : "Нужна системная служба")
            } icon: {
                Logo(light: Theme.dusk).frame(width: 56, height: 56).padding(22).background(Circle().fill(Theme.night))
            }
        } description: {
            Text(store.outdated
                ? "Сама она обновиться не смогла. Серверы и правила сохранятся, VPN прервётся на несколько секунд. macOS спросит пароль администратора."
                : "Она создаёт туннель и управляет маршрутами. macOS один раз спросит пароль администратора.")
        } actions: {
            Button(store.outdated ? "Обновить службу" : "Установить службу") { store.install() }.buttonStyle(.borderedProminent).disabled(store.busy)
        }
    }
}
