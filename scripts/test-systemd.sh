#!/bin/bash
# Проверяет установку службы через systemd и защиту DNS через systemd-resolved: контейнер с настоящим systemd
# и публичным DNS-сервером, рядом контейнер с VPN-сервером.
set -uo pipefail
cd "$(dirname "$0")/.."
arch=$(docker info --format '{{.Architecture}}'); [ "$arch" = x86_64 ] && arch=amd64 || arch=arm64
scripts/fetch-xray.sh linux-$arch || exit 1
d=build/systemd-test; mkdir -p $d
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -ldflags "-X main.version=0.0.1" -o $d/laz ./cmd/laz || exit 1
cp build/xray-linux-$arch/{xray,geoip.dat,geosite.dat} packaging/linux/{laz.service,install.sh,uninstall.sh} $d/
net=laz-sd-$$ srv=laz-sd-srv-$$ cli=laz-sd-cli-$$ failed=0
trap 'docker rm -f $srv $cli >/dev/null 2>&1; docker network rm $net >/dev/null 2>&1' EXIT
docker build -q -t laz-test-systemd - >/dev/null <<'D' || exit 1
FROM debian:13-slim
RUN apt-get update -qq && apt-get install -yqq --no-install-recommends systemd systemd-resolved dbus iproute2 nftables curl ca-certificates procps >/dev/null && useradd -u 1000 me && useradd -u 1001 other
CMD ["/lib/systemd/systemd"]
D
docker network create $net >/dev/null || exit 1
run=(docker run -d --network "$net" --sysctl net.ipv6.conf.all.disable_ipv6=1 -v "$PWD/$d:/laz:ro")
"${run[@]}" --name $srv laz-test-systemd sleep 600 >/dev/null
"${run[@]}" --name $cli --privileged --cgroupns=private --tmpfs /run --tmpfs /tmp laz-test-systemd >/dev/null || exit 1

keys=$(docker exec $srv /laz/xray x25519); priv=$(sed -n '1s/.*: *//p' <<<"$keys") pub=$(sed -n '2s/.*: *//p' <<<"$keys") id=11111111-2222-3333-4444-555555555555
ip=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' $srv)
docker exec -i $srv sh -c 'cat > /tmp/c.json' <<J
{"log":{"loglevel":"warning","access":"/tmp/access"},"inbounds":[{"port":443,"protocol":"vless","settings":{"decryption":"none","clients":[{"id":"$id","flow":"xtls-rprx-vision"}]},
"streamSettings":{"network":"raw","security":"reality","realitySettings":{"target":"www.cloudflare.com:443","serverNames":["www.cloudflare.com"],"privateKey":"$priv","shortIds":["ab"]}}}],
"outbounds":[{"protocol":"freedom"}]}
J
docker exec -d $srv /laz/xray run -c /tmp/c.json

c="docker exec $cli" laz="docker exec -u me $cli /usr/lib/laz/laz"
# Без grep -q: он закрывает поток раньше времени, и с pipefail удачная проверка иногда выглядит провалом.
has(){ [[ $($laz status 2>/dev/null) == *"$1"* ]]; }
ok(){ echo "ок: $1"; }
bad(){ failed=$((failed+1)); echo "ОШИБКА: $1"; $laz status; $laz logs | tail -n 12; }
on(){ for _ in $(seq 100); do has 'VPN подключён' && return 0; sleep 0.3; done; return 1; }
web(){ $c curl -sf -m 15 -o /dev/null "$1"; }
direct(){ $c curl -s -m 4 --interface eth0 -o /dev/null https://1.0.0.1; }

for _ in $(seq 50); do $c systemctl is-active -q systemd-resolved && break; sleep 0.2; done
# Обычная настройка настольного Linux: программы спрашивают resolved, а он — сервер, полученный от сети.
$c sh -c 'umount /etc/resolv.conf; ln -sf /run/systemd/resolve/stub-resolv.conf /etc/resolv.conf; resolvectl dns eth0 1.1.1.1; resolvectl domain eth0 "~."'
$c getent ahostsv4 www.debian.org >/dev/null && ok "resolved работает: $($c resolvectl dns eth0)" || { echo "ОШИБКА: resolved на стенде"; exit 1; }
$c /laz/install.sh 1000 || { echo "ОШИБКА: установка"; $c journalctl -u laz -n 30 --no-pager; exit 1; }
for _ in $(seq 50); do $laz status >/dev/null 2>&1 && break; sleep 0.2; done
$laz status >/dev/null && ok "служба установлена и отвечает" || { $c journalctl -u laz -n 30 --no-pager; exit 1; }
[ "$($c stat -c %U:%a /run/laz/laz.sock)" = me:600 ] && ok "сокет только для своего пользователя" || bad "права сокета"
docker exec -u other $cli /usr/lib/laz/laz status >/dev/null 2>&1 && bad "службой управляет чужой пользователь" || ok "чужой пользователь не допущен"
docker exec -u me $cli cat /var/lib/laz/state.json >/dev/null 2>&1 && bad "ключи серверов видны пользователю" || ok "ключи серверов читает только root"
echo "vless://$id@$ip:443?type=tcp&security=reality&sni=www.cloudflare.com&pbk=$pub&sid=ab&flow=xtls-rprx-vision#t" | docker exec -i -u me $cli /usr/lib/laz/laz add >/dev/null
$laz up >/dev/null
on && ok "подключён" || { bad "подключение"; exit 1; }
web https://www.wikipedia.org && ok "сайт открывается, имена находятся" || bad "сайт через VPN"
docker exec $srv grep -q wikipedia /tmp/access && ok "трафик пришёл на сервер" || bad "трафик мимо сервера"
direct && bad "kill switch пропустил мимо туннеля" || ok "мимо туннеля не пройти"

$laz dns on >/dev/null; for _ in $(seq 40); do has 'DNS защищён' && break; sleep 0.3; done
has 'DNS защищён' && ok "защита DNS включилась" || bad "защита DNS"
$c resolvectl flush-caches; $c getent ahostsv4 www.kernel.org >/dev/null && ok "имена находятся через защиту DNS" || bad "имена через защиту DNS"
$c systemctl kill -s KILL laz.service; sleep 0.3
direct && bad "падение службы открыло сеть" || ok "падение службы не открывает сеть"
on && ok "служба и VPN вернулись сами" || bad "возврат после падения"
guarded(){ for _ in $(seq 40); do [[ $($c resolvectl dns laz0 2>/dev/null) == *10.255.77.1* ]] && return 0; sleep 0.3; done; return 1; }
guarded && ok "защита DNS вернулась на новый туннель" || bad "DNS после падения"
$c pkill -9 -x xray; sleep 1; on; guarded && ok "защита DNS пережила падение Xray" || bad "DNS после падения Xray"
$c nft flush ruleset; for _ in $(seq 45); do $c nft list table inet laz >/dev/null 2>&1 && break; sleep 1; done
direct && bad "kill switch не восстановился" || ok "сброшенный kill switch вернулся сам"
$laz down >/dev/null
$c resolvectl flush-caches; web https://www.debian.org && ok "без VPN сеть работает" || bad "сеть после отключения"
$c /laz/uninstall.sh --purge >/dev/null
$c systemctl cat laz.service >/dev/null 2>&1 && bad "служба осталась" || ok "служба удалена"
$c nft list table inet laz >/dev/null 2>&1 && bad "правила nftables остались"
[ $failed = 0 ] || { echo "Всего ошибок: $failed"; exit 1; }
