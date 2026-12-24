import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/foundation.dart';

import 'client.dart';

const appVersion = String.fromEnvironment('LAZ_VERSION', defaultValue: 'dev');
const releases = 'https://github.com/somekikikiss/laz/releases/latest';

/// Состояние окна: опрашивает службу раз в секунду и отправляет ей команды.
class Store extends ChangeNotifier {
  Store(this.backend, {this.mobile = false});
  final Backend backend;
  final bool mobile;

  Json status = {};
  bool loaded = false, online = false, busy = false, updating = false, updateFailed = false;
  String? notice, updateMessage;
  bool updateFound = false;
  List<String> logs = [];
  Json? site;
  Timer? _timer;
  bool _polling = false;

  Json get settings => (status['settings'] as Json?) ?? {};
  /// Меняется каждую секунду, поэтому отдельно: иначе с ним перерисовывалось бы всё окно.
  final traffic = ValueNotifier<Json>({});

  void _accept(Json s) {
    final t = (s['traffic'] as Json?) ?? {};
    if (!mapEquals(t, traffic.value)) traffic.value = t;
    status = {...s}..remove('traffic');
  }

  List<Json> list(String key) => ((status[key] as List?) ?? []).cast<Json>();
  String get phase => status['phase'] as String? ?? 'off';
  bool get outdated => !mobile && online && appVersion != 'dev' && status['version'] != appVersion;
  Json? get current {
    final id = status['${phase == 'off' ? 'selected' : 'current'}_id'];
    final all = list('servers');
    return all.where((s) => s['id'] == id).firstOrNull ?? all.firstOrNull;
  }

  void start() {
    refresh();
    resume();
  }

  void resume() => _timer ??= Timer.periodic(const Duration(seconds: 1), (_) => refresh());

  /// Когда окна не видно, опрашивать службу незачем.
  void pause() {
    _timer?.cancel();
    _timer = null;
  }

  @override
  void dispose() {
    pause();
    super.dispose();
  }

  Future<void> refresh() async {
    if (_polling) return;
    _polling = true;
    final before = jsonEncode([status, online, loaded]);
    final r = await backend.call({'cmd': 'status'});
    _polling = false;
    loaded = true;
    online = r['status'] != null;
    if (online) _accept(r['status'] as Json);
    if (!online && r['offline'] != true && r['error'] != null) notice = r['error'] as String;
    if (outdated && !updating && !updateFailed) unawaited(_selfUpdate());
    if (before != jsonEncode([status, online, loaded])) notifyListeners();
  }

  Future<void> _selfUpdate() async {
    updating = true;
    notifyListeners();
    final ok = await backend.selfUpdate();
    for (var i = 0; ok && i < 30 && (outdated || !online); i++) {
      await Future<void>.delayed(const Duration(milliseconds: 500));
      final r = await backend.call({'cmd': 'status'});
      online = r['status'] != null;
      if (online) status = r['status'] as Json;
    }
    updateFailed = !ok || outdated;
    updating = false;
    notifyListeners();
  }

  Future<bool> send(Json request) async {
    if (busy) return false;
    busy = true;
    notifyListeners();
    final r = await backend.call(request);
    busy = false;
    if (r['status'] != null) _accept(r['status'] as Json);
    if (r['logs'] != null) logs = (r['logs'] as List).cast<String>();
    if (r['check'] != null) site = r['check'] as Json;
    final text = (r['error'] ?? r['info'] ?? '') as String;
    if (text.isNotEmpty) notice = text;
    notifyListeners();
    return r['error'] == null;
  }

  Future<void> toggle() => send({'cmd': phase == 'off' ? 'connect' : 'disconnect'});
  Future<void> change(Json patch) => send({'cmd': 'settings', 'settings': {...settings, ...patch}});
  Future<void> setRules(List<Json> rules) => send({'cmd': 'rules', 'rules': rules});

  Future<void> install() async {
    busy = true;
    notifyListeners();
    try {
      await backend.install();
      updateFailed = false;
    } on Object catch (e) {
      notice = '$e';
    }
    busy = false;
    await refresh();
    notifyListeners();
  }

  /// Спрашивает GitHub о последнем выпуске. Ничего о пользователе не передаёт.
  Future<void> checkVersion() async {
    updateMessage = 'Проверяю…';
    notifyListeners();
    final client = HttpClient()
      ..userAgent = 'laz'
      ..connectionTimeout = const Duration(seconds: 10);
    try {
      final req = await client.getUrl(Uri.parse('https://api.github.com/repos/somekikikiss/laz/releases/latest'));
      final res = await req.close().timeout(const Duration(seconds: 15));
      if (res.statusCode == 404) {
        updateMessage = 'Выпусков пока нет';
      } else if (res.statusCode != 200) {
        updateMessage = 'GitHub ответил ${res.statusCode}';
      } else {
        final body = jsonDecode(await res.transform(utf8.decoder).join()) as Json;
        final tag = (body['tag_name'] as String).replaceFirst('v', '');
        updateFound = newer(tag, appVersion);
        updateMessage = updateFound ? 'Вышла версия $tag' : 'Стоит последняя версия';
      }
    } on Object {
      updateMessage = 'Не удалось связаться с GitHub';
    } finally {
      client.close(force: true);
    }
    notifyListeners();
  }
}

bool newer(String a, String b) {
  List<int>? parse(String v) {
    final p = v.split('.').map(int.tryParse).toList();
    return p.length == 3 && !p.contains(null) ? p.cast<int>() : null;
  }

  final x = parse(a), y = parse(b);
  if (x == null || y == null) return false;
  for (var i = 0; i < 3; i++) {
    if (x[i] != y[i]) return x[i] > y[i];
  }
  return false;
}

String size(num? bytes) {
  var v = (bytes ?? 0).toDouble();
  const units = ['Б', 'КБ', 'МБ', 'ГБ', 'ТБ'];
  var i = 0;
  while (v >= 1000 && i < units.length - 1) {
    v /= 1000;
    i++;
  }
  final text = v.toStringAsFixed(i == 0 || v >= 100 ? 0 : 1).replaceFirst('.', ',');
  return '${text.endsWith(',0') ? text.substring(0, text.length - 2) : text} ${units[i]}';
}
