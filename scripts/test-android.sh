#!/bin/bash
# Проверяет Laz на эмуляторе Android: настоящий VpnService, сервер на этой машине. Сначала build-gui.sh android-test.
set -euo pipefail
cd "$(dirname "$0")/.."
sdk=${ANDROID_HOME:-/usr/local/lib/android/sdk} image='system-images;android-34;google_apis;x86_64'
export PATH=$sdk/platform-tools:$sdk/emulator:$sdk/cmdline-tools/latest/bin:$PATH
export ANDROID_AVD_HOME=$HOME/.android/avd # иначе avdmanager и emulator могут искать устройство в разных папках
mkdir -p "$ANDROID_AVD_HOME"
sdkmanager --install emulator "$image" >/dev/null
scripts/fetch-xray.sh linux-amd64
x=build/xray-linux-amd64/xray keys=$($x x25519)
priv=$(sed -n '1s/.*: *//p' <<<"$keys") pub=$(sed -n '2s/.*: *//p' <<<"$keys") id=11111111-2222-3333-4444-555555555555
# Поиск имён сразу после подключения. Пакеты DNS пишутся ещё до включения VPN, настройки Android не трогаем.
record(){ adb shell "su 0 sh -c 'timeout 400 tcpdump -lni any \"port 53 or port 853 or udp port 443\" >/data/local/tmp/dump 2>/dev/null'" >/dev/null 2>&1 & }
measure(){ echo "--- $1"; adb shell su 0 sh -s <<'S' 2>&1 | tr -d '\r' | cut -c1-190
t(){ a=$(date +%s); r=$("$@" 2>&1 </dev/null | head -n 1); echo "$(date +%T) $(( $(date +%s)-a )) с: $* -> ${r:-соединился}"; }
settings get global private_dns_mode
for h in www.debian.org www.debian.org www.kernel.org www.gnu.org www.python.org www.apache.org; do t su 2000 nc -4 -w 20 $h 80; done
echo "резолвер:"; dumpsys dnsresolver | grep -iE 'netid|private|valid|1\.1\.1\.1|8\.8\.8\.8|timeout' | head -50
echo "пакеты:"; echo "мимо туннеля:"; grep -v ' tun0 ' /data/local/tmp/dump | grep -E '1\.1\.1\.1|8\.8\.8\.8' | cut -c1-120 | head -25
echo "в туннеле:"; grep ' tun0 ' /data/local/tmp/dump | cut -c1-120 | head -40
S
}
cat > build/srv.json <<J
{"log":{"loglevel":"warning","access":"$PWD/build/access.log"},"inbounds":[{"port":8443,"protocol":"vless","settings":{"decryption":"none","clients":[{"id":"$id","flow":"xtls-rprx-vision"}]},
"streamSettings":{"network":"raw","security":"reality","realitySettings":{"target":"www.cloudflare.com:443","serverNames":["www.cloudflare.com"],"privateKey":"$priv","shortIds":["ab"]}}}],
"outbounds":[{"protocol":"freedom"}]}
J
link=$(printf 'vless://%s@10.0.2.2:8443?type=tcp&security=reality&sni=www.cloudflare.com&pbk=%s&sid=ab&flow=xtls-rprx-vision#t' $id "$pub" | base64 -w0)
# Сборка идёт дольше всего, поэтому делаем её до запуска эмулятора.
(cd gui && flutter build apk --debug --target-platform android-x64 --target integration_test/vpn_test.dart --dart-define=LAZ_LINK="$link" | tail -5)
date +"%T приложение собрано"
echo no | avdmanager create avd -n laz -k "$image" -f >/dev/null
sed -i "/^disk.dataPartition.size/d" "$ANDROID_AVD_HOME/laz.avd/config.ini"; echo "disk.dataPartition.size=2G" >> "$ANDROID_AVD_HOME/laz.avd/config.ini"
emulator -avd laz -no-window -no-audio -no-snapshot -gpu swiftshader_indirect -no-boot-anim >build/emulator.log 2>&1 &
$x run -c build/srv.json > build/srv.log 2>&1 &
srv=$!
timeout 120 adb wait-for-device || { tail -20 build/emulator.log; exit 1; }
timeout 240 sh -c 'until [ "$(adb shell getprop sys.boot_completed | tr -d "\r")" = 1 ]; do sleep 2; done'
date +"%T эмулятор загрузился"
record
# Разрешение на VPN обычно даёт человек в окне Android; здесь выдаём его, как только приложение поставится.
(until adb shell appops set local.laz.app ACTIVATE_VPN allow 2>/dev/null && adb shell pm list packages | grep -q local.laz.app; do sleep 0.5; done
 adb shell pm grant local.laz.app android.permission.POST_NOTIFICATIONS) >/dev/null 2>&1 &
(cd gui && timeout 420 flutter test --reporter expanded integration_test/vpn_test.dart -d emulator-5554 --dart-define=LAZ_LINK="$link") > build/android-test.log 2>&1 &
t=$!
trap 'kill $srv 2>/dev/null; adb emu kill >/dev/null 2>&1 || true' EXIT
# curl в образе Android нет, поэтому открываем сайты по HTTP через nc.
web(){ local r; r=$(adb shell "(printf 'GET / HTTP/1.0\r\nHost: $1\r\n\r\n'; sleep ${2:-4}) | nc -w ${2:-4} $1 80" 2>&1 | head -c 200 | tr -d '\0'); [[ $r == HTTP/* ]] || { echo "ответ $1: ${r:-пусто}"; return 1; }; }
try(){ for _ in 1 2 3 4; do web "$1" 8 && return 0; done; return 1; } # эмулятор медленный, и связь может как раз переподключаться
threads(){ local pid; pid=$(adb shell pidof local.laz.app | tr -d '\r')
  [ -z "$pid" ] || { echo "потоки приложения:"; adb shell su 0 debuggerd -j $pid > build/threads.txt 2>&1
    awk 'BEGIN{RS="";ORS="\n\n"} /local\.laz|liblaz|pool-|"main"/' build/threads.txt | cut -c1-160 | head -80; }; }
bad(){ set +e; echo "ОШИБКА: $1"
  threads
  for _ in $(seq ${2:-120}); do kill -0 $t 2>/dev/null || break; sleep 1; done # тест сам напечатает журнал, но может и зависнуть
  echo "окно: $(adb shell dumpsys activity activities | grep -m1 -i resumedactivity)"; echo "разрешение: $(adb shell appops get local.laz.app ACTIVATE_VPN)"
  adb logcat -d | grep -iE 'Relaunch|ActivityTaskManager.*laz|Config changes|ANR in' | tail -20 | cut -c1-260
  tail -60 build/android-test.log; tail -20 build/access.log; adb logcat -d | grep -iE 'local.laz.app: |Laz  |Vpn  |libxray|flutter |AndroidRuntime' | tail -40; tail -20 build/srv.log; exit 1; }
for n in $(seq 200); do grep -q LAZ-READY build/android-test.log && break; kill -0 $t 2>/dev/null || bad "приложение завершилось"; sleep 1; [ $n = 200 ] && bad "VPN не поднялся за отведённое время" 1; done
tun=$(adb shell ip -o addr | sed -n 's/^[0-9]*: \(tun[0-9]*\) .*/\1/p' | head -1); echo "интерфейс: ${tun:-не виден}"
echo "ок: VPN поднялся"
sleep 3
measure "сразу после подключения" | tee build/dns.txt || true
! grep -q "nc: Timeout" build/dns.txt && echo "ок: имена находятся сразу после подключения" || bad "поиск имён зависает"
try www.wikipedia.org && echo "ок: сайт открывается" || bad "сайт через VPN"
grep -q wikipedia build/access.log && echo "ок: трафик пришёл на сервер" || bad "трафик мимо сервера"
try ya.ru || bad "ya.ru"
grep -q 'ya\.ru' build/access.log && bad "ya.ru пошёл через сервер" || echo "ок: ya.ru идёт напрямую"
kill -STOP $srv
web 1.0.0.1 && bad "без сервера трафик ушёл мимо" || echo "ок: без сервера наружу не пройти"
kill -CONT $srv
wait $t || bad "тест приложения"
[ -n "$(adb shell ip -o addr | grep "tun[0-9]")" ] && bad "туннель остался" || echo "ок: туннель закрыт"
tail -25 build/access.log; adb logcat -d -s Laz:I | tail; adb shell dumpsys connectivity | grep -E "^ *(NetworkAgentInfo|Active default)" | cut -c1-200
sed -n "/Журнал/,/конец журнала/p" build/android-test.log
echo "ок: приложение подключилось и отключилось"
