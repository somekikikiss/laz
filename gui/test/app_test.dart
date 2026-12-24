import 'dart:io';

import 'package:flutter/material.dart';
import 'package:flutter/services.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:laz/client.dart';
import 'package:laz/pages.dart';
import 'package:laz/store.dart';
import 'package:laz/theme.dart';

Json sample(String phase) => {
      'phase': phase, 'message': '', 'selected_id': 'a', 'current_id': 'a', 'kill_switch_on': phase == 'on', 'dns_on': phase == 'on',
      'since': DateTime.now().millisecondsSinceEpoch ~/ 1000 - 3725, 'version': 'dev', 'dns_error': '', 'geo_error': '', 'geo_checked_at': 0, 'geo_busy': false,
      'servers': [
        {'id': 'a', 'sub_id': '', 'name': 'Германия', 'address': '192.0.2.1:443', 'transport': 'XHTTP · REALITY', 'delay_ms': 84},
        {'id': 'b', 'sub_id': '', 'name': 'Очень длинное имя сервера, которое не помещается', 'address': '192.0.2.2:443', 'transport': 'Vision · REALITY', 'delay_ms': -1},
      ],
      'subscriptions': <Json>[],
      'rules': [
        {'action': 'direct', 'value': 'domain:example.ru', 'enabled': true},
        {'action': 'proxy', 'value': 'geosite:steam', 'enabled': false},
      ],
      'settings': {'kill_switch': true, 'auto_select': true, 'ru_direct': true, 'global': false, 'bypass_hosts': ['192.0.2.9'], 'sub_hours': 12, 'dns_protect': true, 'geo_auto': true},
      'traffic': {'down': 52300000, 'up': 1200000, 'down_rate': 1250000, 'up_rate': 34000, 'direct_down': 8000000, 'direct_up': 100000},
    };

class Fake implements Backend {
  Fake(this.phase, {this.online = true});
  String phase;
  bool online;
  final sent = <Json>[];
  @override
  Future<Json> call(Json r) async {
    if (r['cmd'] != 'status') sent.add(r);
    if (r['cmd'] == 'connect') phase = 'on';
    if (!online) return {'error': 'нет службы', 'offline': true};
    return {'status': sample(phase), if (r['cmd'] == 'logs') 'logs': ['12:00:00 VPN подключён']};
  }

  @override
  Future<void> install() async => online = true;
  @override
  Future<bool> selfUpdate() async => false;
  @override
  Future<void> open(String url) async {}
}

Future<void> show(WidgetTester t, Store s, Size size, Brightness b, [int page = 0]) async {
  t.view.physicalSize = size * 2;
  t.view.devicePixelRatio = 2;
  addTearDown(t.view.reset);
  await s.refresh();
  await t.pumpWidget(MaterialApp(debugShowCheckedModeBanner: false, theme: theme(b), home: Shell(store: s, page: page)));
  await t.pump(const Duration(milliseconds: 300));
}

void main() {
  const desktop = Size(860, 640), phone = Size(360, 740);
  setUpAll(() async {
    final fonts = Platform.environment['FLUTTER_FONTS'];
    if (fonts == null) return;
    for (final (family, file) in [('Roboto', 'Roboto-Regular.ttf'), ('MaterialIcons', 'MaterialIcons-Regular.otf')]) {
      await (FontLoader(family)..addFont(File('$fonts/$file').readAsBytes().then((b) => ByteData.sublistView(b)))).load();
    }
  });

  for (final (name, size) in [('desktop', desktop), ('phone', phone)]) {
    for (var page = 0; page < 5; page++) {
      testWidgets('экран $page помещается: $name', (t) async {
        final s = Store(Fake('on'), mobile: size == phone);
        await show(t, s, size, page.isEven ? Brightness.light : Brightness.dark, page);
        expect(t.takeException(), isNull);
        if (Platform.environment['FLUTTER_FONTS'] != null) {
          await expectLater(find.byType(MaterialApp), matchesGoldenFile('shots/$name-$page.png'));
        }
        await t.pumpWidget(const SizedBox());
      });
    }
  }

  testWidgets('кнопка включает VPN', (t) async {
    final f = Fake('off');
    await show(t, Store(f), desktop, Brightness.light);
    expect(find.text('Отключено'), findsOneWidget);
    await t.tap(find.byType(PowerButton));
    await t.pump(const Duration(milliseconds: 300));
    expect(f.sent.single['cmd'], 'connect');
    expect(find.text('Подключено'), findsOneWidget);
    await t.pumpWidget(const SizedBox());
  });

  testWidgets('без службы предлагает установку', (t) async {
    await show(t, Store(Fake('off', online: false)), desktop, Brightness.dark);
    await t.tap(find.text('Установить службу'));
    await t.pump(const Duration(milliseconds: 300));
    expect(find.text('Отключено'), findsOneWidget);
    await t.pumpWidget(const SizedBox());
  });

  testWidgets('правило удаляется и отправляется целым списком', (t) async {
    final f = Fake('off');
    await show(t, Store(f), desktop, Brightness.light, 2);
    await t.tap(find.byTooltip('Удалить').first);
    await t.pump(const Duration(milliseconds: 300));
    expect((f.sent.single['rules'] as List).single['value'], 'geosite:steam');
  });

  test('размер и версии', () {
    expect([size(0), size(999), size(1500), size(52300000)], ['0 Б', '999 Б', '1,5 КБ', '52,3 МБ']);
    expect(newer('0.10.0', '0.9.9'), isTrue);
    expect(newer('0.4.0', '0.4.0'), isFalse);
    expect(newer('мусор', '0.4.0'), isFalse);
  });
}
