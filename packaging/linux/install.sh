#!/bin/bash
# Ставит службу Laz. Запускается от root: install.sh <uid пользователя>
set -euo pipefail
uid=${1:-${SUDO_UID:-}}
[[ $uid =~ ^[0-9]+$ && $uid -ge 1000 ]] || { echo "неверный пользователь" >&2; exit 1; }
[ "$(id -u)" = 0 ] || { echo "нужны права root" >&2; exit 1; }
src=$(cd "$(dirname "$0")" && pwd)
for c in ip nft systemctl; do command -v $c >/dev/null || { echo "не найдена программа $c: установите пакеты iproute2 и nftables" >&2; exit 1; }; done
for f in laz xray geoip.dat geosite.dat laz.service; do [ -f "$src/$f" ] || { echo "нет файла $f" >&2; exit 1; }; done
systemctl stop laz.service 2>/dev/null || true
# Служба работает от root, поэтому всё, что она запускает, должно принадлежать только root.
install -d -o root -g root -m 755 /usr/lib/laz
install -o root -g root -m 755 "$src/laz" "$src/xray" /usr/lib/laz/
install -o root -g root -m 644 "$src/geoip.dat" "$src/geosite.dat" /usr/lib/laz/
install -o root -g root -m 644 "$src/laz.service" /etc/systemd/system/laz.service
echo "LAZ_UID=$uid" > /etc/laz.conf
chmod 644 /etc/laz.conf
systemctl daemon-reload
systemctl enable --quiet laz.service
systemctl restart laz.service
