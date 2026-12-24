import 'dart:async';
import 'dart:convert';
import 'dart:io';

import 'package:flutter/services.dart';

typedef Json = Map<String, dynamic>;

/// Связь со службой. На компьютере — через `laz rpc`, на Android — напрямую с ядром в приложении.
abstract class Backend {
  Future<Json> call(Json request);

  /// Ставит или обновляет службу с правами администратора.
  Future<void> install();

  /// Обновляет службу без пароля. false — не вышло, нужна обычная установка.
  Future<bool> selfUpdate();
  Future<void> open(String url);

  static Backend forPlatform() => Platform.isAndroid ? AndroidBackend() : DesktopBackend();
}

class DesktopBackend implements Backend {
  Process? _process;
  final _waiting = <Completer<Json>>[];

  static String get _dir => '${File(Platform.resolvedExecutable).parent.path}${Platform.pathSeparator}service';
  static String get _laz => '$_dir${Platform.pathSeparator}${Platform.isWindows ? 'laz.exe' : 'laz'}';

  Future<Process> _start() async {
    final p = await Process.start(_laz, ['rpc']);
    void closed(_) {
      if (!identical(_process, p)) return;
      _process = null;
      final left = List.of(_waiting);
      _waiting.clear();
      for (final c in left) {
        c.complete({'error': 'Связь со службой прервалась', 'offline': true});
      }
    }

    p.stdout.transform(utf8.decoder).transform(const LineSplitter()).listen(
          (line) => _waiting.removeAt(0).complete(jsonDecode(line) as Json),
          onDone: () => closed(null),
          onError: closed,
        );
    p.stderr.drain<void>();
    p.stdin.done.catchError((_) {});
    return p;
  }

  Future<void> _lock = Future.value();

  @override
  Future<Json> call(Json request) {
    final c = Completer<Json>();
    // Ответы приходят в порядке запросов, поэтому и отправляем строго по очереди.
    _lock = _lock.then((_) async {
      try {
        final p = _process ??= await _start();
        _waiting.add(c);
        p.stdin.add(utf8.encode('${jsonEncode(request)}\n'));
        await p.stdin.flush();
      } on Object catch (e) {
        _waiting.remove(c);
        if (!c.isCompleted) c.complete({'error': 'Не удалось запустить laz: $e', 'offline': true});
      }
    });
    return c.future;
  }

  @override
  Future<void> install() async {
    final ProcessResult r;
    if (Platform.isWindows) {
      final sid = ((await Process.run(_laz, ['whoami'])).stdout as String).trim();
      // Путь передаём через окружение, а не в тексте команды: в нём могут быть кавычки.
      r = await Process.run(
        '${Platform.environment['SystemRoot']}\\System32\\WindowsPowerShell\\v1.0\\powershell.exe',
        ['-NoProfile', '-NonInteractive', '-Command',
          r'$p = Start-Process -FilePath $env:LAZ_EXE -ArgumentList install,$env:LAZ_SID -Verb RunAs -WindowStyle Hidden -Wait -PassThru; exit $p.ExitCode'],
        environment: {'LAZ_EXE': _laz, 'LAZ_SID': sid},
      );
    } else {
      final uid = ((await Process.run('id', ['-u'])).stdout as String).trim();
      r = await Process.run('pkexec', ['$_dir/install.sh', uid]);
    }
    if (r.exitCode != 0) {
      final text = '${r.stderr}'.trim();
      throw 'Служба не установилась${text.isEmpty ? '' : ': ${text.split('\n').last}'}';
    }
  }

  @override
  Future<bool> selfUpdate() async => (await call({'cmd': 'update', 'text': _dir}))['error'] == null;

  @override
  Future<void> open(String url) => Platform.isWindows
      ? Process.run('${Platform.environment['SystemRoot']}\\System32\\rundll32.exe', ['url.dll,FileProtocolHandler', url])
      : Process.run('xdg-open', [url]);
}

class AndroidBackend implements Backend {
  static const _channel = MethodChannel('laz');

  @override
  Future<Json> call(Json request) async {
    try {
      final reply = await _channel.invokeMethod<Uint8List>('call', utf8.encode(jsonEncode(request)));
      return jsonDecode(utf8.decode(reply!)) as Json;
    } on PlatformException catch (e) {
      return {'error': e.message ?? 'Ошибка Android'};
    }
  }

  @override
  Future<void> install() async {}
  @override
  Future<bool> selfUpdate() async => false;
  @override
  Future<void> open(String url) => _channel.invokeMethod('open', url);
}
