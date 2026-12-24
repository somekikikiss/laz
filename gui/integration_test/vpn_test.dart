// Запускает scripts/test-android.sh на эмуляторе: настоящий VpnService и настоящий сервер.
import 'dart:convert';

import 'package:flutter/foundation.dart';
import 'package:flutter_test/flutter_test.dart';
import 'package:integration_test/integration_test.dart';
import 'package:laz/client.dart';

void main() {
  IntegrationTestWidgetsFlutterBinding.ensureInitialized();
  testWidgets('VPN подключается и отключается', (t) async {
    final b = AndroidBackend();
    Future<Json> ok(Json r) async {
      final reply = await b.call(r);
      expect(reply['error'], isNull);
      return reply['status'] as Json;
    }

    await ok({'cmd': 'add', 'text': utf8.decode(base64.decode(const String.fromEnvironment('LAZ_LINK')))});
    await ok({'cmd': 'connect'});
    Future<bool> wait(String phase) async {
      for (var i = 0; i < 60; i++) {
        if ((await ok({'cmd': 'status'}))['phase'] == phase) return true;
        await Future<void>.delayed(const Duration(milliseconds: 500));
      }
      return false;
    }

    if (!await wait('on')) fail('не подключился: ${(await b.call({'cmd': 'logs'}))['logs']}');
    debugPrint('LAZ-READY');
    await Future<void>.delayed(const Duration(seconds: 100)); // в это время скрипт проверяет сеть снаружи
    final logs = (await b.call({'cmd': 'logs'}))['logs'] as List;
    debugPrint('Журнал:\n${logs.join('\n')}\nконец журнала');
    expect((await ok({'cmd': 'status'}))['phase'], 'on');
    final s = await ok({'cmd': 'disconnect'});
    expect(s['phase'], 'off');
  }, timeout: const Timeout(Duration(minutes: 10)));
}
