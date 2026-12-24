import 'dart:async';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';

import 'client.dart';
import 'store.dart';
import 'theme.dart';

const _pages = [
  ('Подключение', 'VPN', Icons.power_settings_new),
  ('Серверы', 'Серверы', Icons.dns_outlined),
  ('Правила', 'Правила', Icons.alt_route),
  ('Настройки', 'Настройки', Icons.settings_outlined),
  ('Журнал', 'Журнал', Icons.notes),
];

(String, Color) look(Store s) => switch (s.phase) {
      _ when !s.online => ('Служба не запущена', dusk),
      'on' => ('Подключено', lemon),
      'connecting' => ('Подключаюсь', lemon),
      'reconnecting' => ('Восстанавливаю связь', lemon),
      _ => ('Отключено', dusk),
    };

class Shell extends StatefulWidget {
  const Shell({super.key, required this.store, this.page = 0});
  final Store store;
  final int page;
  @override
  State<Shell> createState() => _ShellState();
}

class _ShellState extends State<Shell> {
  late int page = widget.page;
  late final AppLifecycleListener _life;
  Store get store => widget.store;

  @override
  void initState() {
    super.initState();
    _life = AppLifecycleListener(onHide: store.pause, onShow: () => store..refresh()..resume());
    store.addListener(_notice);
  }

  @override
  void dispose() {
    _life.dispose();
    store.removeListener(_notice);
    super.dispose();
  }

  void _notice() {
    final text = store.notice;
    if (text == null || !mounted) return;
    store.notice = null;
    ScaffoldMessenger.of(context)
      ..clearSnackBars()
      ..showSnackBar(SnackBar(content: Text(text), duration: const Duration(seconds: 6), showCloseIcon: true));
  }

  void _go(int i) {
    setState(() => page = i);
    if (i == 4) store.send({'cmd': 'logs'});
  }

  @override
  Widget build(BuildContext context) => ListenableBuilder(
        listenable: store,
        builder: (context, _) {
          final wide = MediaQuery.sizeOf(context).width >= 640;
          final Widget body;
          if (!store.loaded) {
            body = const Center(child: CircularProgressIndicator());
          } else if (store.updating) {
            body = const _Center([CircularProgressIndicator(), Text('Обновляю службу. VPN вернётся через несколько секунд')]);
          } else if (!store.online || store.outdated) {
            body = InstallPage(store);
          } else {
            body = switch (page) {
              0 => HomePage(store),
              1 => ServersPage(store),
              2 => RulesPage(store),
              3 => SettingsPage(store),
              _ => LogsPage(store),
            };
          }
          return Scaffold(
            appBar: AppBar(
              title: Text(_pages[page].$1),
              bottom: PreferredSize(
                preferredSize: const Size.fromHeight(2),
                child: store.busy ? const LinearProgressIndicator(minHeight: 2) : const SizedBox(height: 2),
              ),
            ),
            body: SafeArea(
              child: Row(children: [
                if (wide)
                  NavigationRail(
                    selectedIndex: page,
                    onDestinationSelected: _go,
                    labelType: NavigationRailLabelType.all,
                    destinations: [for (final p in _pages) NavigationRailDestination(icon: Icon(p.$3), label: Text(p.$2))],
                  ),
                Expanded(child: body),
              ]),
            ),
            bottomNavigationBar: wide
                ? null
                : NavigationBar(
                    selectedIndex: page,
                    onDestinationSelected: _go,
                    destinations: [for (final p in _pages) NavigationDestination(icon: Icon(p.$3), label: p.$2)],
                  ),
          );
        },
      );
}

class _Center extends StatelessWidget {
  const _Center(this.children);
  final List<Widget> children;
  @override
  Widget build(BuildContext context) => Center(
        child: SingleChildScrollView(
          padding: const EdgeInsets.all(24),
          child: ConstrainedBox(
            constraints: const BoxConstraints(maxWidth: 380),
            child: Column(mainAxisSize: MainAxisSize.min, spacing: 16, children: children),
          ),
        ),
      );
}

Widget _hint(BuildContext context, String text) => Text(text,
    style: Theme.of(context).textTheme.bodySmall?.copyWith(color: Theme.of(context).colorScheme.onSurfaceVariant));

class InstallPage extends StatelessWidget {
  const InstallPage(this.store, {super.key});
  final Store store;
  @override
  Widget build(BuildContext context) => _Center([
        const CircleAvatar(radius: 50, backgroundColor: night, child: CustomPaint(size: Size.square(56), painter: LogoPainter(dusk))),
        Text(store.outdated ? 'Обновите системную службу' : 'Нужна системная служба', style: Theme.of(context).textTheme.titleLarge),
        Text(
          store.outdated
              ? 'Сама она обновиться не смогла. Серверы и правила сохранятся, VPN прервётся на несколько секунд. Понадобятся права администратора.'
              : 'Она создаёт туннель и управляет маршрутами. Права администратора понадобятся один раз.',
          textAlign: TextAlign.center,
        ),
        FilledButton(
          onPressed: store.busy ? null : store.install,
          child: Text(store.outdated ? 'Обновить службу' : 'Установить службу'),
        ),
      ]);
}

class HomePage extends StatelessWidget {
  const HomePage(this.store, {super.key});
  final Store store;

  @override
  Widget build(BuildContext context) {
    final (title, light) = look(store);
    final s = store.status, off = store.phase == 'off', server = store.current;
    final muted = Theme.of(context).colorScheme.onSurfaceVariant;
    final message = s['message'] as String? ?? '';
    return _Center([
      PowerButton(
        light: light,
        waiting: store.phase == 'connecting' || store.phase == 'reconnecting',
        label: off ? 'Подключить' : 'Отключить',
        onTap: server == null || store.busy ? null : store.toggle,
      ),
      Column(children: [
        Text(title, style: Theme.of(context).textTheme.titleLarge),
        if (store.phase == 'on')
          Uptime(since: s['since'] as int? ?? 0)
        else
          Text(message.isEmpty ? 'Нажмите на знак, чтобы включить' : message, style: TextStyle(color: muted), textAlign: TextAlign.center),
      ]),
      if (server != null)
        Card.filled(
          margin: EdgeInsets.zero,
          child: ListTile(
            title: Text(server['name'] as String, maxLines: 1, overflow: TextOverflow.ellipsis),
            subtitle: Text(server['transport'] as String),
            trailing: Delay(server['delay_ms'] as int),
          ),
        )
      else
        Text('Добавьте сервер на странице «Серверы»', style: TextStyle(color: muted)),
      SegmentedButton<bool>(
        showSelectedIcon: false,
        segments: const [ButtonSegment(value: false, label: Text('По правилам')), ButtonSegment(value: true, label: Text('Всё через VPN'))],
        selected: {store.settings['global'] == true},
        onSelectionChanged: store.busy ? null : (v) => store.change({'global': v.first}),
      ),
      Visibility(
        visible: !off, // место занято всегда, чтобы кнопка не прыгала
        maintainSize: true,
        maintainAnimation: true,
        maintainState: true,
        child: ValueListenableBuilder(
          valueListenable: store.traffic,
          builder: (context, t, _) => Column(children: [
          Row(children: [
            _traffic(context, Icons.arrow_downward, t['down_rate'], t['down']),
            _traffic(context, Icons.arrow_upward, t['up_rate'], t['up']),
          ]),
          const SizedBox(height: 6),
          _hint(context, 'и напрямую ${size(((t['direct_down'] ?? 0) as num) + ((t['direct_up'] ?? 0) as num))}'),
          ]),
        ),
      ),
      if (!store.mobile)
        Row(mainAxisAlignment: MainAxisAlignment.center, spacing: 16, children: [
          if (s['kill_switch_on'] == true) _badge(Icons.lock, 'Kill switch', muted),
          if (s['dns_on'] == true) _badge(Icons.verified_user, 'DNS защищён', muted),
          if (s['kill_switch_on'] != true && s['dns_on'] != true) const Text(' '),
        ]),
    ]);
  }

  Widget _badge(IconData icon, String text, Color color) => Row(mainAxisSize: MainAxisSize.min, spacing: 4, children: [
        Icon(icon, size: 16, color: color),
        Text(text, style: TextStyle(color: color)),
      ]);

  Widget _traffic(BuildContext context, IconData icon, dynamic rate, dynamic total) => Expanded(
        child: Column(children: [
          Row(mainAxisAlignment: MainAxisAlignment.center, spacing: 4, children: [Icon(icon, size: 16), Text('${size(rate as num?)}/с')]),
          _hint(context, 'через VPN ${size(total as num?)}'),
        ]),
      );
}

class Uptime extends StatefulWidget {
  const Uptime({super.key, required this.since});
  final int since;
  @override
  State<Uptime> createState() => _UptimeState();
}

class _UptimeState extends State<Uptime> {
  late final _timer = Timer.periodic(const Duration(seconds: 1), (_) => setState(() {}));
  @override
  void initState() {
    super.initState();
    _timer;
  }

  @override
  void dispose() {
    _timer.cancel();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) {
    final d = DateTime.now().difference(DateTime.fromMillisecondsSinceEpoch(widget.since * 1000));
    String two(int n) => n.toString().padLeft(2, '0');
    return Text(d.isNegative ? '0:00:00' : '${d.inHours}:${two(d.inMinutes % 60)}:${two(d.inSeconds % 60)}',
        style: TextStyle(color: Theme.of(context).colorScheme.onSurfaceVariant, fontFeatures: const [FontFeature.tabularFigures()]));
  }
}

class Delay extends StatelessWidget {
  const Delay(this.ms, {super.key});
  final int ms;
  @override
  Widget build(BuildContext context) {
    final dark = Theme.of(context).brightness == Brightness.dark;
    if (ms == 0) return const SizedBox.shrink();
    if (ms < 0) return Text('недоступен', style: TextStyle(color: Theme.of(context).colorScheme.error));
    final color = ms < 300 ? (dark ? Colors.green.shade300 : Colors.green.shade800) : (dark ? Colors.orange.shade300 : Colors.orange.shade900);
    return Text('$ms мс', style: TextStyle(color: color));
  }
}

class ServersPage extends StatelessWidget {
  const ServersPage(this.store, {super.key});
  final Store store;

  @override
  Widget build(BuildContext context) {
    final servers = store.list('servers'), subs = store.list('subscriptions');
    final own = servers.where((s) => (s['sub_id'] as String? ?? '').isEmpty).toList();
    return Scaffold(
      floatingActionButton: FloatingActionButton.extended(
        onPressed: () => showDialog<void>(context: context, builder: (_) => AddDialog(store)),
        icon: const Icon(Icons.add),
        label: const Text('Добавить'),
      ),
      body: ListView(padding: const EdgeInsets.fromLTRB(16, 8, 16, 96), children: [
        Wrap(spacing: 8, children: [
          TextButton.icon(
              onPressed: store.busy || servers.isEmpty ? null : () => store.send({'cmd': 'ping'}),
              icon: const Icon(Icons.speed),
              label: const Text('Проверить задержку')),
          if (subs.isNotEmpty)
            TextButton.icon(
                onPressed: store.busy ? null : () => store.send({'cmd': 'sub-update'}),
                icon: const Icon(Icons.refresh),
                label: const Text('Обновить подписки')),
        ]),
        if (own.isNotEmpty || subs.isEmpty) ..._section(context, 'Мои серверы', own, null),
        for (final sub in subs) ..._section(context, sub['name'] as String, servers.where((s) => s['sub_id'] == sub['id']).toList(), sub),
      ]),
    );
  }

  List<Widget> _section(BuildContext context, String title, List<Json> servers, Json? sub) => [
        Padding(
          padding: const EdgeInsets.only(top: 12),
          child: Row(children: [
            Expanded(child: Text(title, style: Theme.of(context).textTheme.titleSmall)),
            if (sub != null)
              TextButton(
                  onPressed: store.busy ? null : () => store.send({'cmd': 'sub-remove', 'id': sub['id']}), child: const Text('Удалить подписку')),
          ]),
        ),
        if ((sub?['error'] as String? ?? '').isNotEmpty)
          Text(sub!['error'] as String, style: TextStyle(color: Theme.of(context).colorScheme.error)),
        if (servers.isEmpty) const Padding(padding: EdgeInsets.symmetric(vertical: 16), child: Text('Пусто. Нажмите «Добавить».')),
        for (final s in servers)
          ListTile(
            contentPadding: EdgeInsets.zero,
            leading: Icon(s['id'] == store.status['selected_id'] ? Icons.check_circle : Icons.circle_outlined,
                color: s['id'] == store.status['selected_id'] ? Theme.of(context).colorScheme.primary : null),
            title: Text(s['name'] as String, maxLines: 1, overflow: TextOverflow.ellipsis),
            subtitle: Text('${s['address']} · ${s['transport']}', maxLines: 1, overflow: TextOverflow.ellipsis),
            trailing: Row(mainAxisSize: MainAxisSize.min, children: [
              Delay(s['delay_ms'] as int),
              if (sub == null)
                IconButton(
                    tooltip: 'Удалить',
                    onPressed: store.busy ? null : () => store.send({'cmd': 'remove', 'id': s['id']}),
                    icon: const Icon(Icons.delete_outline)),
            ]),
            onTap: store.busy ? null : () => store.send({'cmd': 'connect', 'id': s['id']}),
          ),
        if (servers.isNotEmpty) _hint(context, 'Нажмите на сервер, чтобы подключиться.'),
      ];
}

class AddDialog extends StatefulWidget {
  const AddDialog(this.store, {super.key});
  final Store store;
  @override
  State<AddDialog> createState() => _AddDialogState();
}

class _AddDialogState extends State<AddDialog> {
  final text = TextEditingController();
  @override
  void dispose() {
    text.dispose();
    super.dispose();
  }

  @override
  Widget build(BuildContext context) => AlertDialog(
        title: const Text('Добавить серверы'),
        content: SizedBox(
          width: 480,
          child: Column(mainAxisSize: MainAxisSize.min, crossAxisAlignment: CrossAxisAlignment.start, spacing: 12, children: [
            const Text('Вставьте ссылки vless:// по одной в строке или адрес подписки https://'),
            TextField(
                controller: text,
                maxLines: 5,
                autofocus: true,
                autocorrect: false,
                enableSuggestions: false, // ссылка — это ключ, клавиатуре незачем её запоминать
                keyboardType: TextInputType.multiline,
                decoration: const InputDecoration(border: OutlineInputBorder()),
                onChanged: (_) => setState(() {})),
            TextButton.icon(
                onPressed: () async {
                  final data = await Clipboard.getData(Clipboard.kTextPlain);
                  if (mounted) setState(() => text.text = data?.text ?? '');
                },
                icon: const Icon(Icons.content_paste),
                label: const Text('Вставить из буфера')),
          ]),
        ),
        actions: [
          TextButton(onPressed: () => Navigator.pop(context), child: const Text('Отмена')),
          FilledButton(
              onPressed: text.text.trim().isEmpty
                  ? null
                  : () {
                      final v = text.text.trim();
                      widget.store.send({'cmd': v.toLowerCase().startsWith('https://') ? 'sub-add' : 'add', 'text': v});
                      Navigator.pop(context);
                    },
              child: const Text('Добавить')),
        ],
      );
}

const _actions = {'proxy': 'Через VPN', 'direct': 'Напрямую', 'block': 'Блокировать'};

class RulesPage extends StatefulWidget {
  const RulesPage(this.store, {super.key});
  final Store store;
  @override
  State<RulesPage> createState() => _RulesPageState();
}

class _RulesPageState extends State<RulesPage> {
  final site = TextEditingController(), value = TextEditingController();
  String action = 'direct';
  Store get store => widget.store;

  @override
  void dispose() {
    site.dispose();
    value.dispose();
    super.dispose();
  }

  void _check() {
    if (site.text.trim().isNotEmpty) store.send({'cmd': 'check', 'text': site.text.trim()});
  }

  void _edit(void Function(List<Json>) change) {
    final rules = [for (final r in store.list('rules')) {...r}];
    change(rules);
    store.setRules(rules);
  }

  void _add() {
    final v = value.text.trim();
    if (v.isEmpty) return;
    _edit((r) => r.add({'action': action, 'value': v, 'enabled': true}));
    value.clear();
  }

  Widget _picker(String selected, ValueChanged<String>? onChanged) => DropdownButton<String>(
        value: selected,
        underline: const SizedBox.shrink(),
        items: [for (final e in _actions.entries) DropdownMenuItem(value: e.key, child: Text(e.value))],
        onChanged: onChanged == null ? null : (v) => onChanged(v!),
      );

  @override
  Widget build(BuildContext context) {
    final rules = store.list('rules'), result = store.site;
    final names = {'proxy': 'через VPN', 'direct': 'напрямую', 'block': 'заблокирован', 'other': 'через другой VPN'};
    return ListView(padding: const EdgeInsets.all(16), children: [
      TextField(
        controller: site,
        onSubmitted: (_) => _check(),
        autocorrect: false,
        decoration: InputDecoration(
            labelText: 'Куда пойдёт сайт?',
            hintText: 'youtube.com',
            border: const OutlineInputBorder(),
            suffixIcon: IconButton(tooltip: 'Проверить', icon: const Icon(Icons.search), onPressed: _check)),
      ),
      if (result != null)
        Card.filled(
          margin: const EdgeInsets.only(top: 12),
          child: ListTile(
            title: Text('${result['host']} — ${names[result['route']]}'),
            subtitle: Text([
              result['reason'],
              if ((result['ip'] as String? ?? '').isNotEmpty) result['ip'],
              if (store.phase != 'on') 'VPN сейчас выключен, так будет после подключения',
            ].join(' · ')),
          ),
        ),
      SwitchListTile(
        contentPadding: EdgeInsets.zero,
        title: const Text('Российские сайты и адреса напрямую'),
        value: store.settings['ru_direct'] == true,
        onChanged: store.busy ? null : (v) => store.change({'ru_direct': v}),
      ),
      const Divider(),
      TextField(
        controller: value,
        onSubmitted: (_) => _add(),
        autocorrect: false,
        decoration: const InputDecoration(labelText: 'Новое правило', hintText: 'example.ru, 10.0.0.0/8, geosite:steam', border: OutlineInputBorder()),
      ),
      Row(children: [
        _picker(action, (v) => setState(() => action = v)),
        const Spacer(),
        FilledButton.tonal(onPressed: store.busy ? null : _add, child: const Text('Добавить')),
      ]),
      if (rules.isEmpty) const Padding(padding: EdgeInsets.symmetric(vertical: 24), child: Center(child: Text('Своих правил пока нет'))),
      ReorderableListView.builder(
        shrinkWrap: true,
        physics: const NeverScrollableScrollPhysics(),
        buildDefaultDragHandles: false,
        itemCount: rules.length,
        onReorder: (from, to) => _edit((r) => r.insert(to > from ? to - 1 : to, r.removeAt(from))),
        itemBuilder: (context, i) {
          final r = rules[i], v = r['value'] as String;
          final name = Text(v.startsWith('domain:') ? v.substring(7) : v, overflow: TextOverflow.ellipsis);
          final pick = _picker(r['action'] as String, store.busy ? null : (a) => _edit((l) => l[i]['action'] = a));
          final narrow = MediaQuery.sizeOf(context).width < 640; // на телефоне действие под именем
          return Row(key: ValueKey('$i$v'), children: [
            ReorderableDragStartListener(index: i, child: const Padding(padding: EdgeInsets.all(12), child: Icon(Icons.drag_handle, size: 20))),
            Expanded(child: narrow ? Column(crossAxisAlignment: CrossAxisAlignment.start, children: [name, pick]) : name),
            if (!narrow) pick,
            Switch(value: r['enabled'] == true, onChanged: store.busy ? null : (e) => _edit((l) => l[i]['enabled'] = e)),
            IconButton(tooltip: 'Удалить', onPressed: store.busy ? null : () => _edit((l) => l.removeAt(i)), icon: const Icon(Icons.delete_outline)),
          ]);
        },
      ),
      const SizedBox(height: 8),
      _hint(context, 'Срабатывает первое подходящее правило. Домен действует и на поддомены. В режиме «Всё через VPN» правила «Напрямую» не работают.'),
    ]);
  }
}

class SettingsPage extends StatefulWidget {
  const SettingsPage(this.store, {super.key});
  final Store store;
  @override
  State<SettingsPage> createState() => _SettingsPageState();
}

class _SettingsPageState extends State<SettingsPage> {
  final host = TextEditingController();
  Store get store => widget.store;
  @override
  void dispose() {
    host.dispose();
    super.dispose();
  }

  Widget _switch(String key, String title, String hint) => SwitchListTile(
        contentPadding: EdgeInsets.zero,
        title: Text(title),
        subtitle: hint.isEmpty ? null : Text(hint),
        value: store.settings[key] == true,
        onChanged: store.busy ? null : (v) => store.change({key: v}),
      );

  @override
  Widget build(BuildContext context) {
    final s = store.status, hosts = ((store.settings['bypass_hosts'] as List?) ?? []).cast<String>();
    final dnsError = s['dns_error'] as String? ?? '', geoError = s['geo_error'] as String? ?? '';
    final geoAt = s['geo_checked_at'] as int? ?? 0;
    final red = TextStyle(color: Theme.of(context).colorScheme.error);
    Widget header(String t) => Padding(padding: const EdgeInsets.only(top: 20, bottom: 4), child: Text(t, style: Theme.of(context).textTheme.titleSmall));
    return ListView(padding: const EdgeInsets.all(16), children: [
      if (store.mobile)
        ListTile(
          contentPadding: EdgeInsets.zero,
          title: const Text('Kill switch'),
          subtitle: const Text('Пока Laz включён, мимо него ничего не уходит. Чтобы закрыть интернет и при выключенном Laz, включите в Android «Постоянная VPN» и «Блокировать соединения без VPN».'),
          trailing: TextButton(onPressed: () => store.backend.open('vpn-settings'), child: const Text('Открыть')),
        )
      else
        _switch('kill_switch', 'Kill switch', 'Если связь с сервером пропала, интернет закрыт, пока она не вернётся или вы не нажмёте «Отключить».'),
      _switch('auto_select', 'Автовыбор сервера', 'Переходит на самый быстрый живой сервер, когда текущий перестал отвечать.'),
      if (!store.mobile) ...[
        _switch('dns_protect', 'Защита DNS',
            'Названия зарубежных сайтов спрашиваются через VPN, их не видят провайдер и рабочая сеть. Если рабочий сайт перестал открываться, добавьте для него правило «Напрямую».'),
        if (dnsError.isNotEmpty) Text('Не включилась: $dnsError', style: red),
        header('Адреса мимо VPN и kill switch'),
        for (final h in hosts)
          Row(children: [
            Expanded(child: Text(h)),
            TextButton(onPressed: store.busy ? null : () => store.change({'bypass_hosts': [...hosts]..remove(h)}), child: const Text('Удалить')),
          ]),
        TextField(
          controller: host,
          decoration: InputDecoration(
              labelText: 'IPv4-адрес',
              helperText: 'Адрес сервера рабочего VPN, чтобы он не рвался вместе с этим.',
              suffixIcon: IconButton(
                  tooltip: 'Добавить',
                  icon: const Icon(Icons.add),
                  onPressed: () {
                    if (host.text.trim().isEmpty) return;
                    store.change({'bypass_hosts': [...hosts, host.text.trim()]});
                    host.clear();
                  })),
        ),
      ],
      header('Подписки'),
      Row(children: [
        const Expanded(child: Text('Обновлять')),
        DropdownButton<int>(
          value: const [0, 6, 12, 24].contains(store.settings['sub_hours']) ? store.settings['sub_hours'] as int : null,
          underline: const SizedBox.shrink(),
          items: [for (final h in [0, 6, 12, 24]) DropdownMenuItem(value: h, child: Text(h == 0 ? 'вручную' : 'каждые $h ч'))],
          onChanged: store.busy ? null : (v) => store.change({'sub_hours': v}),
        ),
      ]),
      header('Списки российских сайтов'),
      _switch('geo_auto', 'Обновлять раз в неделю', 'Около 30 МБ с GitHub. Новые списки работают со следующего подключения.'),
      Row(children: [
        Expanded(child: Text(geoAt == 0 ? 'Ещё не обновлялись, стоят из сборки' : 'Проверены ${_date(geoAt)}')),
        TextButton(
            onPressed: s['geo_busy'] == true || store.busy ? null : () => store.send({'cmd': 'geo-update'}),
            child: Text(s['geo_busy'] == true ? 'Обновляю…' : 'Обновить')),
      ]),
      if (geoError.isNotEmpty) Text(geoError, style: red),
      header('Версия'),
      Row(children: [
        Expanded(child: Text('Laz $appVersion${store.updateMessage == null ? '' : ' · ${store.updateMessage}'}')),
        if (store.updateFound) TextButton(onPressed: () => store.backend.open(releases), child: const Text('Открыть страницу')),
        TextButton(onPressed: store.checkVersion, child: const Text('Проверить')),
      ]),
      if (!store.mobile) ...[
        header('Служба'),
        Align(alignment: Alignment.centerLeft, child: OutlinedButton(onPressed: store.busy ? null : store.install, child: const Text('Переустановить'))),
      ],
    ]);
  }

  static String _date(int seconds) {
    final d = DateTime.fromMillisecondsSinceEpoch(seconds * 1000);
    String two(int n) => n.toString().padLeft(2, '0');
    return '${two(d.day)}.${two(d.month)}.${d.year} ${two(d.hour)}:${two(d.minute)}';
  }
}

class LogsPage extends StatelessWidget {
  const LogsPage(this.store, {super.key});
  final Store store;
  @override
  Widget build(BuildContext context) => Column(children: [
        Align(
            alignment: Alignment.centerRight,
            child: TextButton.icon(onPressed: () => store.send({'cmd': 'logs'}), icon: const Icon(Icons.refresh), label: const Text('Обновить'))),
        Expanded(
          child: SelectionArea(
            child: ListView.builder(
              reverse: true,
              padding: const EdgeInsets.all(16),
              itemCount: store.logs.length,
              itemBuilder: (_, i) => Text(store.logs[store.logs.length - 1 - i], style: Theme.of(context).textTheme.bodySmall),
            ),
          ),
        ),
      ]);
}
