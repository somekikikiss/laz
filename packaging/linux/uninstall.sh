#!/bin/bash
# Удаляет службу Laz. С --purge удаляет и серверы с правилами.
set -euo pipefail
[ "$(id -u)" = 0 ] || { echo "нужны права root" >&2; exit 1; }
[ -x /usr/lib/laz/laz ] && LAZ_SOCKET=/run/laz/laz.sock /usr/lib/laz/laz down >/dev/null 2>&1 || true
systemctl disable --now --quiet laz.service 2>/dev/null || true
nft delete table inet laz 2>/dev/null || true
rm -f /etc/systemd/system/laz.service /etc/laz.conf
rm -rf /usr/lib/laz
[ "${1:-}" = --purge ] && rm -rf /var/lib/laz
systemctl daemon-reload
