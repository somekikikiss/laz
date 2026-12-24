import SwiftUI

struct HomeView: View {
    @EnvironmentObject var store: Store
    @EnvironmentObject var updates: Updates

    var body: some View {
        let s = store.status, look = Look(store)
        VStack(spacing: 20) {
            PowerButton(light: look.light, waiting: s.phase == "connecting" || s.phase == "reconnecting") { store.toggle() }
                .disabled(s.servers.isEmpty || store.busy)
                .accessibilityLabel(s.phase == "off" ? "Подключить" : "Отключить")
                .help(s.phase == "off" ? "Подключить" : "Отключить")

            VStack(spacing: 4) {
                Text(look.title).font(.title2.weight(.semibold))
                if s.phase == "on" {
                    TimelineView(.periodic(from: .now, by: 1)) { t in
                        let time = Duration.seconds(max(0, Int(t.date.timeIntervalSince1970) - s.since))
                        Text(time.formatted(.time(pattern: .hourMinuteSecond))).monospacedDigit().foregroundStyle(.secondary)
                    }
                } else {
                    Text(s.message.isEmpty ? "Нажмите на знак, чтобы включить" : s.message).foregroundStyle(.secondary)
                }
            }

            VStack(spacing: 12) {
                if let server = store.current {
                    HStack {
                        VStack(alignment: .leading, spacing: 2) {
                            Text(server.name).fontWeight(.medium).lineLimit(1)
                            Text(server.transport).font(.caption).foregroundStyle(.secondary)
                        }
                        Spacer()
                        DelayView(ms: server.delayMs)
                    }
                    .padding(12)
                    .background(RoundedRectangle(cornerRadius: 10).fill(.quaternary.opacity(0.5)))
                } else {
                    Text("Добавьте сервер на странице «Серверы»").foregroundStyle(.secondary)
                }
                Picker("Режим", selection: Binding(get: { s.settings.global }, set: { v in store.change { $0.global = v } })) {
                    Text("По правилам").tag(false)
                    Text("Всё через VPN").tag(true)
                }
                .pickerStyle(.segmented).labelsHidden()
                // Место занято всегда, чтобы кнопка не прыгала.
                TrafficView(meter: store.meter).opacity(s.phase == "off" ? 0 : 1).accessibilityHidden(s.phase == "off")
                HStack(spacing: 16) {
                    if s.killSwitchOn { Label("Kill switch", systemImage: "lock.fill") }
                    if s.dnsOn { Label("DNS защищён", systemImage: "checkmark.shield.fill") }
                    if !s.killSwitchOn && !s.dnsOn { Text(" ") }
                }
                .font(.callout).foregroundStyle(.secondary)
            }
            .frame(width: 300)
        }
        .padding().frame(maxWidth: .infinity, maxHeight: .infinity)
        .overlay(alignment: .bottom) {
            if let version = updates.found { Link("Вышла версия \(version)", destination: Updates.page).font(.callout).padding(12) }
        }
    }
}

/// Скорость сейчас и объём с момента включения. Считается только трафик через VPN-сервер, прямой — отдельной строкой.
struct TrafficView: View {
    @ObservedObject var meter: Meter

    var body: some View {
        let traffic = meter.traffic
        VStack(spacing: 6) {
            HStack {
                column("arrow.down", "Принято через VPN", traffic.downRate, traffic.down)
                Divider().frame(height: 28)
                column("arrow.up", "Отправлено через VPN", traffic.upRate, traffic.up)
            }
            Text("и напрямую " + size(traffic.directDown + traffic.directUp)).font(.caption).foregroundStyle(.secondary).monospacedDigit()
        }
        .help("С момента включения VPN. Напрямую идут российские сайты и ваши правила.")
    }

    private func column(_ icon: String, _ name: String, _ rate: Int, _ total: Int) -> some View {
        VStack(spacing: 2) {
            Label(size(rate) + "/с", systemImage: icon).fontWeight(.medium)
            Text("через VPN " + size(total)).font(.caption).foregroundStyle(.secondary)
        }
        .monospacedDigit().frame(maxWidth: .infinity)
        .accessibilityElement(children: .ignore)
        .accessibilityLabel("\(name): \(size(total)), скорость \(size(rate)) в секунду")
    }

    private func size(_ bytes: Int) -> String {
        Int64(bytes).formatted(.byteCount(style: .decimal, spellsOutZero: false).locale(Locale(identifier: "ru_RU")))
    }
}

/// Знак Laz как выключатель: свет в проходе горит, когда VPN включён, и мерцает при подключении.
struct PowerButton: View {
    let light: Color, waiting: Bool
    let action: () -> Void
    @Environment(\.accessibilityReduceMotion) private var reduceMotion

    var body: some View {
        Button(action: action) {
            TimelineView(.animation(minimumInterval: 1 / 20, paused: !waiting || reduceMotion)) { t in
                let wave = (sin(t.date.timeIntervalSinceReferenceDate * 4) + 1) / 2
                ZStack {
                    Circle().fill(Theme.night)
                    Circle().strokeBorder(Theme.dusk, lineWidth: 1) // иначе в тёмной теме круг сливается с фоном
                    Logo(light: light.opacity(!waiting ? 1 : reduceMotion ? 0.5 : 0.2 + 0.8 * wave)).frame(width: 78, height: 78)
                }
            }
            .frame(width: 152, height: 152)
            .contentShape(Circle())
        }
        .buttonStyle(.plain)
    }
}

struct DelayView: View {
    let ms: Int
    var body: some View {
        if ms > 0 {
            Text("\(ms) мс").monospacedDigit().foregroundStyle(ms < 300 ? .green : .orange)
        } else if ms < 0 {
            Text("недоступен").foregroundStyle(.red)
        }
    }
}

struct ServersView: View {
    @EnvironmentObject var store: Store
    @State private var adding = false

    var body: some View {
        List {
            section("Мои серверы", store.status.servers.filter { $0.subId.isEmpty }, sub: nil)
            ForEach(store.status.subscriptions) { sub in
                section(sub.name, store.status.servers.filter { $0.subId == sub.id }, sub: sub)
            }
        }
        .toolbar {
            Button("Проверить", systemImage: "speedometer") { store.send(Request(cmd: "ping")) }
                .disabled(store.busy || store.status.servers.isEmpty).help("Замерить задержку всех серверов")
            Button("Обновить", systemImage: "arrow.clockwise") { store.send(Request(cmd: "sub-update")) }
                .disabled(store.busy || store.status.subscriptions.isEmpty).help("Обновить подписки")
            Button("Добавить", systemImage: "plus") { adding = true }.help("Добавить сервер или подписку")
        }
        .sheet(isPresented: $adding) { AddView() }
    }

    @ViewBuilder
    private func section(_ title: String, _ servers: [Server], sub: Subscription?) -> some View {
        if sub != nil || !servers.isEmpty || store.status.subscriptions.isEmpty {
            Section {
                if servers.isEmpty { Text("Пусто. Нажмите «+», чтобы добавить сервер.").foregroundStyle(.secondary) }
                ForEach(servers) { s in
                    HStack {
                        Image(systemName: s.id == store.status.selectedId ? "checkmark.circle.fill" : "circle")
                            .foregroundStyle(s.id == store.status.selectedId ? Color.accentColor : .secondary)
                        VStack(alignment: .leading) {
                            Text(s.name)
                            Text("\(s.address) · \(s.transport)").font(.caption).foregroundStyle(.secondary)
                        }
                        Spacer()
                        DelayView(ms: s.delayMs)
                        Button("Подключить") { store.send(Request(cmd: "connect", id: s.id)) }.disabled(store.busy)
                        if sub == nil {
                            Button("Удалить", systemImage: "trash") { store.send(Request(cmd: "remove", id: s.id)) }
                                .labelStyle(.iconOnly).buttonStyle(.borderless)
                        }
                    }
                }
            } header: {
                HStack {
                    Text(title)
                    if let sub, !sub.error.isEmpty { Text(sub.error).foregroundStyle(.orange).lineLimit(1).help(sub.error) }
                    Spacer()
                    if let sub { Button("Удалить подписку") { store.send(Request(cmd: "sub-remove", id: sub.id)) }.buttonStyle(.borderless) }
                }
            }
        }
    }
}

struct AddView: View {
    @EnvironmentObject var store: Store
    @Environment(\.dismiss) private var dismiss
    @State private var text = ""

    private var isSubscription: Bool { text.trimmingCharacters(in: .whitespacesAndNewlines).lowercased().hasPrefix("https://") }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Text("Добавить серверы").font(.headline)
            Text("Вставьте ссылки vless:// по одной в строке или адрес подписки https://").foregroundStyle(.secondary)
            TextEditor(text: $text).font(.body.monospaced()).frame(height: 140).border(.separator)
            Text("При загрузке подписки ID и модель Мака не передаются.").font(.caption).foregroundStyle(.secondary)
            HStack {
                Button("Вставить из буфера") { text = NSPasteboard.general.string(forType: .string) ?? "" }
                Spacer()
                Button("Отмена", role: .cancel) { dismiss() }.keyboardShortcut(.cancelAction)
                Button("Добавить") {
                    store.send(Request(cmd: isSubscription ? "sub-add" : "add", text: text))
                    dismiss()
                }
                .keyboardShortcut(.defaultAction)
                .disabled(text.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty)
            }
        }
        .padding(20).frame(width: 520)
    }
}

struct RulesView: View {
    @EnvironmentObject var store: Store
    @State private var value = ""
    @State private var action = "direct"

    @State private var site = ""

    private static let actions = [("proxy", "Через VPN"), ("direct", "Напрямую"), ("block", "Блокировать")]

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            HStack {
                TextField("Куда пойдёт сайт? Например, youtube.com", text: $site).onSubmit(check)
                Button("Проверить", action: check).disabled(site.isEmpty || store.checking)
            }
            if let result = store.site { SiteCheckView(result: result, connected: store.status.phase == "on") }
            Divider()
            Toggle("Российские сайты и адреса напрямую",
                   isOn: Binding(get: { store.status.settings.ruDirect }, set: { v in store.change { $0.ruDirect = v } }))
            HStack {
                TextField("example.ru, 10.0.0.0/8, geosite:steam", text: $value).onSubmit(add)
                actionPicker($action)
                Button("Добавить", action: add).disabled(value.isEmpty || store.busy)
            }
            List {
                ForEach(Array(store.status.rules.enumerated()), id: \.offset) { i, rule in
                    HStack {
                        Toggle("Включено", isOn: Binding(get: { rule.enabled }, set: { v in edit { $0[i].enabled = v } })).labelsHidden()
                        Text(rule.value.hasPrefix("domain:") ? String(rule.value.dropFirst(7)) : rule.value).font(.body.monospaced())
                        Spacer()
                        actionPicker(Binding(get: { rule.action }, set: { v in edit { $0[i].action = v } }))
                        Button("Удалить", systemImage: "trash") { edit { $0.remove(at: i) } }.labelStyle(.iconOnly).buttonStyle(.borderless)
                    }
                    .disabled(store.busy)
                }
                .onMove { from, to in edit { $0.move(fromOffsets: from, toOffset: to) } }
            }
            .overlay { if store.status.rules.isEmpty { Text("Своих правил пока нет").foregroundStyle(.secondary) } }
            Text("Срабатывает первое подходящее правило, порядок меняется перетаскиванием. Домен действует и на поддомены. В режиме «Всё через VPN» правила «Напрямую» не работают.")
                .font(.caption).foregroundStyle(.secondary)
        }
        .padding()
    }

    private func actionPicker(_ selection: Binding<String>) -> some View {
        Picker("Действие", selection: selection) { ForEach(Self.actions, id: \.0) { Text($0.1).tag($0.0) } }
            .labelsHidden().frame(width: 140)
    }

    private func edit(_ change: (inout [Rule]) -> Void) {
        var rules = store.status.rules
        change(&rules)
        store.send(Request(cmd: "rules", rules: rules))
    }

    private func check() {
        if !site.isEmpty { store.check(site) }
    }

    private func add() {
        guard !value.isEmpty else { return }
        edit { $0.append(Rule(action: action, value: asciiHost(value), enabled: true)) }
        value = ""
    }
}

struct SiteCheckView: View {
    let result: SiteCheck, connected: Bool

    var body: some View {
        let (icon, title) = switch result.route {
        case "proxy": ("lock.fill", "через VPN")
        case "direct": ("arrow.right", "напрямую")
        case "block": ("nosign", "заблокирован")
        default: ("arrow.triangle.swap", "через другой VPN")
        }
        let details = result.reason + (result.ip.isEmpty ? "" : " · " + result.ip)
        VStack(alignment: .leading, spacing: 2) {
            Label("\(result.host) — \(title)", systemImage: icon).fontWeight(.medium)
            Text(details.prefix(1).uppercased() + details.dropFirst())
                .font(.caption).foregroundStyle(.secondary)
            if !connected { Text("VPN сейчас выключен: так будет после подключения.").font(.caption).foregroundStyle(.secondary) }
        }
        .textSelection(.enabled)
        .padding(12).frame(maxWidth: .infinity, alignment: .leading)
        .background(RoundedRectangle(cornerRadius: 10).fill(.quaternary.opacity(0.5)))
        .accessibilityElement(children: .combine)
    }
}

struct SettingsView: View {
    @EnvironmentObject var store: Store
    @EnvironmentObject var updates: Updates
    @State private var host = ""
    @State private var confirmUninstall = false

    private func bind(_ key: WritableKeyPath<Settings, Bool>) -> Binding<Bool> {
        Binding(get: { store.status.settings[keyPath: key] }, set: { v in store.change { $0[keyPath: key] = v } })
    }

    var body: some View {
        Form {
            Section {
                Toggle("Kill switch", isOn: bind(\.killSwitch))
                Text("Если связь с сервером пропала, интернет закрыт, пока она не вернётся или вы не нажмёте «Отключить».")
                    .font(.caption).foregroundStyle(.secondary)
                Toggle("Автовыбор сервера", isOn: bind(\.autoSelect))
                Text("Переходит на самый быстрый живой сервер, когда текущий перестал отвечать.").font(.caption).foregroundStyle(.secondary)
            }
            Section {
                Toggle("Защита DNS", isOn: bind(\.dnsProtect))
                Text("Названия зарубежных сайтов спрашиваются через VPN, их не видят провайдер и рабочая сеть. Российские сайты и домены из правил «Напрямую» — как раньше. Если рабочий сайт перестал открываться, добавьте для него такое правило.")
                    .font(.caption).foregroundStyle(.secondary)
                if !store.status.dnsError.isEmpty {
                    Label("Не включилась: " + store.status.dnsError, systemImage: "exclamationmark.triangle").font(.caption).foregroundStyle(.red)
                }
            }
            Section("Адреса мимо VPN и kill switch") {
                ForEach(store.status.settings.bypassHosts, id: \.self) { h in
                    HStack {
                        Text(h).monospaced()
                        Spacer()
                        Button("Удалить") { store.change { $0.bypassHosts.removeAll { $0 == h } } }
                    }
                }
                HStack {
                    TextField("IPv4-адрес", text: $host)
                    Button("Добавить") {
                        let h = host
                        store.change { $0.bypassHosts.append(h) }
                        host = ""
                    }.disabled(host.isEmpty)
                }
                Text("Сюда нужно вписать адрес сервера рабочего VPN, чтобы он не рвался вместе с этим.").font(.caption).foregroundStyle(.secondary)
            }
            Section("Подписки") {
                Picker("Обновлять", selection: Binding(get: { store.status.settings.subHours }, set: { v in store.change { $0.subHours = v } })) {
                    Text("вручную").tag(0)
                    ForEach([6, 12, 24], id: \.self) { Text("каждые \($0) ч").tag($0) }
                }
            }
            Section("Списки российских сайтов") {
                Toggle("Обновлять раз в неделю", isOn: bind(\.geoAuto))
                HStack {
                    Text(store.status.geoCheckedAt == 0 ? "Ещё не обновлялись, стоят из сборки"
                        : "Проверены " + Date(timeIntervalSince1970: TimeInterval(store.status.geoCheckedAt))
                            .formatted(.dateTime.day().month().hour().minute().locale(Locale(identifier: "ru_RU"))))
                    Spacer()
                    if store.status.geoBusy { ProgressView().controlSize(.small) }
                    Button("Обновить") { store.send(Request(cmd: "geo-update")) }.disabled(store.status.geoBusy || store.busy)
                }
                if !store.status.geoError.isEmpty { Text(store.status.geoError).font(.caption).foregroundStyle(.red) }
                Text("Около 30 МБ с GitHub. Новые списки начинают работать со следующего подключения.").font(.caption).foregroundStyle(.secondary)
            }
            Section("Версия") {
                Toggle("Проверять обновления раз в день", isOn: $updates.auto)
                HStack {
                    Text("Laz \(appVersion)")
                    if !updates.message.isEmpty { Text(updates.message).foregroundStyle(.secondary) }
                    Spacer()
                    if updates.busy { ProgressView().controlSize(.small) }
                    if updates.found != nil { Link("Открыть страницу", destination: Updates.page) }
                    Button("Проверить") { Task { await updates.check() } }.disabled(updates.busy)
                }
            }
            Section("Служба") {
                HStack {
                    Button("Переустановить") { store.install() }
                    Button("Удалить…", role: .destructive) { confirmUninstall = true }
                }.disabled(store.busy)
            }
        }
        .formStyle(.grouped)
        .confirmationDialog("Удалить службу Laz?", isPresented: $confirmUninstall) {
            Button("Удалить, серверы оставить") { store.runAsAdmin(script: "uninstall", args: []) }
            Button("Удалить вместе с серверами и правилами", role: .destructive) { store.runAsAdmin(script: "uninstall", args: ["--purge"]) }
        } message: {
            Text("VPN отключится, сетевые настройки вернутся к обычным.")
        }
    }
}

struct LogsView: View {
    @EnvironmentObject var store: Store
    var body: some View {
        ScrollView {
            Text(store.logs.joined(separator: "\n")).font(.caption.monospaced()).textSelection(.enabled)
                .frame(maxWidth: .infinity, alignment: .leading).padding()
        }
        .defaultScrollAnchor(.bottom)
        .toolbar { Button("Обновить", systemImage: "arrow.clockwise") { store.send(Request(cmd: "logs")) } }
        .onAppear { store.send(Request(cmd: "logs")) }
    }
}
