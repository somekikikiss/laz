#!/bin/bash
# Проверяет Laz на настоящем Linux: сервер и клиент в двух контейнерах, туннель, маршруты, kill switch.
set -euo pipefail
cd "$(dirname "$0")/.."
arch=$(docker info --format '{{.Architecture}}'); [ "$arch" = x86_64 ] && arch=amd64 || arch=arm64
scripts/fetch-xray.sh linux-$arch
out=build/linux-test; mkdir -p $out
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -o $out/laz ./cmd/laz
CGO_ENABLED=0 GOOS=linux GOARCH=$arch go test -c -o $out/system.test ./internal/system
cp build/xray-linux-$arch/{xray,geoip.dat,geosite.dat} $out/
net=laz-test-$$ srv=laz-srv-$$ cli=laz-cli-$$
trap 'docker rm -f $srv $cli >/dev/null 2>&1 || true; docker network rm $net >/dev/null 2>&1 || true' EXIT
docker build -q -t laz-test - >/dev/null <<'D'
FROM debian:13-slim
RUN apt-get update -qq && apt-get install -yqq --no-install-recommends iproute2 nftables curl ca-certificates procps >/dev/null
D
docker network create $net >/dev/null
run=(docker run -d --network "$net" --sysctl net.ipv6.conf.all.disable_ipv6=1 -v "$PWD/$out:/laz:ro")
"${run[@]}" --name $srv laz-test sleep 600 >/dev/null
"${run[@]}" --name $cli --cap-add NET_ADMIN --device /dev/net/tun laz-test sleep 600 >/dev/null
keys=$(docker exec $srv /laz/xray x25519)
priv=$(sed -n '1s/.*: *//p' <<<"$keys") pub=$(sed -n '2s/.*: *//p' <<<"$keys")
id=11111111-2222-3333-4444-555555555555
ip=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' $srv)
docker exec -i $srv sh -c 'cat > /tmp/c.json' <<J
{"log":{"loglevel":"warning","access":"/tmp/access"},"inbounds":[{"port":443,"protocol":"vless","settings":{"decryption":"none","clients":[{"id":"$id","flow":"xtls-rprx-vision"}]},
"streamSettings":{"network":"raw","security":"reality","realitySettings":{"target":"www.cloudflare.com:443","serverNames":["www.cloudflare.com"],"privateKey":"$priv","shortIds":["ab"]}}}],
"outbounds":[{"protocol":"freedom"}]}
J
docker exec -d $srv /laz/xray run -c /tmp/c.json
c="docker exec $cli"
laz="$c env LAZ_SOCKET=/run/laz.sock /laz/laz"
# Без grep -q: он закрывает поток раньше времени, и с pipefail удачная проверка иногда выглядит провалом.
has(){ [[ $($laz status 2>/dev/null) == *"$1"* ]]; }
ok(){ echo "ок: $1"; }; bad(){ echo "ОШИБКА: $1"; $laz logs | tail -20 || true; $c ip route; exit 1; }
$c /laz/system.test -test.run . >/dev/null && ok "правила nftables приняты" || bad "тесты системы"
docker exec -d $cli sh -c '/laz/laz daemon --bin /laz --dir /tmp/laz --socket /run/laz.sock >/tmp/d.log 2>&1'
for _ in $(seq 50); do $laz status >/dev/null 2>&1 && break; sleep 0.1; done
before=$($c ip route)
echo "vless://$id@$ip:443?type=tcp&security=reality&sni=www.cloudflare.com&pbk=$pub&sid=ab&flow=xtls-rprx-vision#t" | docker exec -i -e LAZ_SOCKET=/run/laz.sock $cli /laz/laz add >/dev/null
$laz up >/dev/null
for _ in $(seq 100); do has 'VPN подключён' && break; sleep 0.2; done
has 'kill switch включён' && ok "подключён, kill switch включён" || bad "подключение"
$c curl -sf -m 15 -o /dev/null https://www.wikipedia.org && ok "сайт открывается" || bad "сайт через VPN"
docker exec $srv grep -q wikipedia /tmp/access && ok "трафик пришёл на сервер" || bad "трафик мимо сервера"
$c curl -s -m 5 -o /dev/null --interface eth0 https://1.0.0.1 && bad "kill switch пропустил мимо туннеля" || ok "мимо туннеля не пройти"
$c curl -sf -m 15 -o /dev/null https://ya.ru || bad "ya.ru"
docker exec $srv grep -q 'ya.ru' /tmp/access && bad "ya.ru пошёл через сервер" || ok "ya.ru идёт напрямую"
$c curl -sf -m 20 -o /dev/null 'https://speed.cloudflare.com/__down?bytes=5000000'; sleep 1.5
$laz status | grep Трафик
$c pkill -9 -x laz; sleep 0.5
$c curl -s -m 5 -o /dev/null https://1.0.0.1 --interface eth0 && bad "после падения службы kill switch снялся" || ok "падение службы не открывает сеть"
$c pkill -x xray || true
docker exec -d $cli sh -c '/laz/laz daemon --bin /laz --dir /tmp/laz --socket /run/laz.sock >/tmp/d.log 2>&1'
for _ in $(seq 100); do has 'VPN подключён' && break; sleep 0.2; done
has 'VPN подключён' && ok "после падения VPN вернулся сам" || bad "возврат после падения"
$laz down >/dev/null
[ "$($c ip route)" = "$before" ] && ok "маршруты вернулись" || bad "маршруты остались"
! $c nft list table inet laz >/dev/null 2>&1 && ok "правила nftables убраны" || bad "nftables остались"
$c curl -sf -m 10 -o /dev/null https://1.0.0.1 && ok "без VPN сеть работает" || bad "сеть после отключения"
