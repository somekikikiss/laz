#!/bin/bash
# Ставит службу Laz. Запускается от root: install.sh <папка с файлами> <uid пользователя>
set -euo pipefail
src=$1 uid=$2
[[ $uid =~ ^[0-9]+$ && $uid -ge 500 ]] || { echo "неверный пользователь" >&2; exit 1; }
label=local.laz.daemon
plist=/Library/LaunchDaemons/$label.plist
dir="/Library/Application Support/Laz"

for f in laz xray geoip.dat geosite.dat; do
  [ -f "$src/$f" ] || { echo "нет файла $f" >&2; exit 1; }
done
if launchctl print "system/$label" >/dev/null 2>&1; then
  launchctl bootout "system/$label" || true
  for _ in {1..50}; do launchctl print "system/$label" >/dev/null 2>&1 || break; sleep 0.2; done
fi
# Служба работает от root, поэтому всё, что она запускает, должно принадлежать только root.
install -d -o root -g wheel -m 755 "$dir" "$dir/bin"
install -o root -g wheel -m 755 "$src/laz" "$src/xray" "$dir/bin/"
install -o root -g wheel -m 644 "$src/geoip.dat" "$src/geosite.dat" "$dir/bin/"
cat > "$plist" <<P
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>Label</key><string>$label</string>
<key>ProgramArguments</key><array>
<string>$dir/bin/laz</string><string>daemon</string><string>--uid</string><string>$uid</string>
</array>
<key>RunAtLoad</key><true/>
<key>KeepAlive</key><true/>
<key>ExitTimeOut</key><integer>15</integer>
</dict></plist>
P
chown root:wheel "$plist"
chmod 644 "$plist"
launchctl bootstrap system "$plist"
