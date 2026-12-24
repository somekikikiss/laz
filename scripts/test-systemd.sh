#!/bin/bash
# Проверяет установку службы Laz через systemd и защиту DNS через systemd-resolved прямо на этой машине.
# Меняет систему, поэтому только для одноразовых серверов сборки.
set -uo pipefail
cd "$(dirname "$0")/.."
[ "${CI:-}" = true ] || { echo "только для сервера сборки" >&2; exit 1; }
d=$PWD/build/systemd; mkdir -p "$d"; laz=/usr/lib/laz/laz failed=0
ok(){ echo "ок: $1"; }
bad(){ failed=$((failed+1)); echo "ОШИБКА: $1"; $laz status; $laz logs | tail -12; }
clean(){ sudo "$d/uninstall.sh" --purge >/dev/null 2>&1; sudo pkill -f "$d/srv" ; sudo ip netns del srv 2>/dev/null; }
trap clean EXIT
web(){ curl -s -m "${2:-15}" -o /dev/null "$1"; }
on(){ for _ in $(seq 100); do $laz status 2>/dev/null | grep -q 'VPN подключён' && return 0; sleep 0.3; done; return 1; }

CGO_ENABLED=0 go build -ldflags "-X main.version=0.0.1" -o "$d/laz" ./cmd/laz || exit 1
cp build/xray-linux-amd64/{xray,geoip.dat,geosite.dat} packaging/linux/{laz.service,install.sh,uninstall.sh} "$d/"

# Сервер живёт в отдельном сетевом пространстве. Наружу он ходит через помощника, которому kill switch разрешает выход.
eth=$(ip route show default | awk '{print $5; exit}')
sudo ip netns add srv; sudo ip link add vsrv type veth peer name eth0 netns srv
sudo ip addr add 10.200.0.1/24 dev vsrv; sudo ip link set vsrv up
sudo ip -n srv addr add 10.200.0.2/24 dev eth0; sudo ip -n srv link set eth0 up; sudo ip -n srv link set lo up
keys=$("$d/xray" x25519); priv=$(sed -n '1s/.*: *//p' <<<"$keys") pub=$(sed -n '2s/.*: *//p' <<<"$keys") id=11111111-2222-3333-4444-555555555555
cat > "$d/srv-out.json" <<J
{"log":{"loglevel":"warning"},"dns":{"servers":["1.1.1.1"]},
"inbounds":[{"listen":"10.200.0.1","port":1080,"protocol":"socks","settings":{"udp":true,"ip":"10.200.0.1"}},
 {"listen":"10.200.0.1","port":4443,"protocol":"dokodemo-door","settings":{"address":"www.cloudflare.com","port":443,"network":"tcp"}}],
"outbounds":[{"protocol":"freedom","streamSettings":{"sockopt":{"interface":"$eth","domainStrategy":"UseIPv4"}}}]}
J
cat > "$d/srv-in.json" <<J
{"log":{"loglevel":"warning","access":"$d/access.log"},
"inbounds":[{"port":8443,"protocol":"vless","settings":{"decryption":"none","clients":[{"id":"$id","flow":"xtls-rprx-vision"}]},"streamSettings":{"network":"raw","security":"reality",
 "realitySettings":{"target":"10.200.0.1:4443","serverNames":["www.cloudflare.com"],"privateKey":"$priv","shortIds":["ab"]}}}],
"outbounds":[{"protocol":"socks","settings":{"address":"10.200.0.1","port":1080}}]}
J
sudo setpriv --regid 4499 --clear-groups "$d/xray" run -c "$d/srv-out.json" > "$d/out.log" 2>&1 &
sudo ip netns exec srv "$d/xray" run -c "$d/srv-in.json" > "$d/in.log" 2>&1 &
sleep 2

echo "DNS машины: $(resolvectl dns "$eth")"
sudo "$d/install.sh" "$(id -u)" || { echo "ОШИБКА: установка"; sudo journalctl -u laz -n 30 --no-pager; exit 1; }
for _ in $(seq 50); do $laz status >/dev/null 2>&1 && break; sleep 0.2; done
if $laz status >/dev/null; then ok "служба установлена и отвечает"; else sudo journalctl -u laz -n 30 --no-pager; exit 1; fi
[ "$(stat -c %U:%a /run/laz/laz.sock)" = "$(id -un):600" ] && ok "сокет только для своего пользователя" || bad "права сокета: $(stat -c %U:%a /run/laz/laz.sock)"
sudo -u nobody $laz status >/dev/null 2>&1 && bad "службой управляет чужой пользователь" || ok "чужой пользователь не допущен"
echo "vless://$id@10.200.0.2:8443?type=tcp&security=reality&sni=www.cloudflare.com&pbk=$pub&sid=ab&flow=xtls-rprx-vision#t" | $laz add >/dev/null
$laz up >/dev/null
if on; then ok "подключён"; else bad "подключение"; tail -5 "$d/in.log" "$d/out.log"; exit 1; fi
web https://www.wikipedia.org && ok "сайт открывается, имена находятся" || bad "сайт через VPN"
sudo grep -q wikipedia "$d/access.log" && ok "трафик пришёл на сервер" || bad "трафик мимо сервера"
curl -s -m 5 --interface "$eth" -o /dev/null https://1.0.0.1 && bad "kill switch пропустил мимо туннеля" || ok "мимо туннеля не пройти"

$laz dns on >/dev/null; for _ in $(seq 30); do $laz status | grep -q 'DNS защищён' && break; sleep 0.3; done
$laz status | grep -q 'DNS защищён' && ok "защита DNS включилась" || bad "защита DNS"
getent ahostsv4 www.debian.org >/dev/null && ok "имена находятся через защиту DNS" || bad "имена через защиту DNS"
sudo systemctl kill -s KILL laz.service; sleep 0.3
curl -s -m 3 --interface "$eth" -o /dev/null https://1.0.0.1 && bad "падение службы открыло сеть" || ok "падение службы не открывает сеть"
sleep 1; on && ok "служба и VPN вернулись сами" || bad "возврат после падения"
for _ in $(seq 30); do resolvectl dns laz0 2>/dev/null | grep -q 10.255.77.1 && break; sleep 0.3; done
resolvectl dns laz0 | grep -q 10.255.77.1 && ok "защита DNS вернулась на новый туннель" || bad "DNS после падения: $(resolvectl dns)"
$laz down >/dev/null
web https://www.debian.org && ok "без VPN сеть работает" || bad "сеть после отключения"
sudo "$d/uninstall.sh" --purge >/dev/null; systemctl cat laz.service >/dev/null 2>&1 && bad "служба осталась" || ok "служба удалена"
sudo nft list tables | grep -q 'inet laz' && bad "правила nftables остались"
[ $failed = 0 ] || { echo "Всего ошибок: $failed"; exit 1; }
