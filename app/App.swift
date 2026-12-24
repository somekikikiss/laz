import SwiftUI

@main
struct LazApp: App {
    @StateObject private var store = Store()

    var body: some Scene {
        Window("Laz", id: "main") {
            RootView().environmentObject(store).frame(minWidth: 720, minHeight: 480)
        }
        MenuBarExtra {
            MenuContent().environmentObject(store)
        } label: {
            Image(systemName: Look(store).menuIcon)
        }
    }
}

/// Внешний вид состояния: одно место для окна и меню.
@MainActor
struct Look {
    let title: String, color: Color, menuIcon: String

    init(_ store: Store) {
        guard store.online else {
            (title, color, menuIcon) = ("Служба не запущена", .secondary, "shield.slash")
            return
        }
        switch store.status.phase {
        case "on": (title, color, menuIcon) = ("Подключено", .green, "shield.fill")
        case "connecting": (title, color, menuIcon) = ("Подключаюсь", .orange, "shield.lefthalf.filled")
        case "reconnecting": (title, color, menuIcon) = ("Восстанавливаю связь", .orange, "shield.lefthalf.filled")
        default: (title, color, menuIcon) = ("Отключено", .secondary, "shield")
        }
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
                } else if !store.online {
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
            Label("Нужна системная служба", systemImage: "lock.shield")
        } description: {
            Text("Она создаёт туннель и управляет маршрутами. macOS один раз спросит пароль администратора.")
        } actions: {
            Button("Установить службу") { store.install() }.buttonStyle(.borderedProminent).disabled(store.busy)
        }
    }
}
