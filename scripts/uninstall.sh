#!/bin/bash
# Удаляет службу Laz и возвращает сеть к обычному виду. --purge удаляет и сохранённые серверы.
# Работает от root, поэтому удаляет только перечисленные файлы, без рекурсии.
set -u
[ "$(id -u)" = 0 ] || { echo "нужны права root" >&2; exit 1; }
"/Library/Application Support/Laz/bin/laz" down >/dev/null 2>&1
launchctl bootout system/local.laz.daemon 2>/dev/null
/sbin/pfctl -a com.apple/laz -F rules 2>/dev/null
rm -f /Library/LaunchDaemons/local.laz.daemon.plist /var/run/laz.sock
rm -f "/Library/Application Support/Laz/bin/laz" "/Library/Application Support/Laz/bin/xray"
rm -f "/Library/Application Support/Laz/bin/geoip.dat" "/Library/Application Support/Laz/bin/geosite.dat"
rmdir "/Library/Application Support/Laz/bin" 2>/dev/null
rm -f "/Library/Application Support/Laz/geo/geoip.dat" "/Library/Application Support/Laz/geo/geosite.dat"
rmdir "/Library/Application Support/Laz/geo" 2>/dev/null
if [ "${1:-}" = --purge ]; then
  rm -f "/Library/Application Support/Laz/state.json"
  rmdir "/Library/Application Support/Laz" 2>/dev/null
fi
exit 0
