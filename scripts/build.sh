#!/bin/bash
# Собирает build/Laz.app. Нужны Go и Command Line Tools, Xcode не нужен.
set -euo pipefail
cd "$(dirname "$0")/.."
scripts/fetch-xray.sh
version=$(cat VERSION)
# Закрытый ключ остаётся на этом Маке. Потеряете его — следующее обновление службы попросит пароль.
sign_key=${LAZ_SIGN_KEY:-$HOME/.config/laz/signing.key}
go build -o build/lazsign ./cmd/lazsign
public_key=$(build/lazsign pub "$sign_key")
app=build/Laz.app
mkdir -p "$app/Contents/MacOS" "$app/Contents/Resources/bin"
CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$version -X main.updateKey=$public_key" -o "$app/Contents/Resources/bin/laz" ./cmd/laz &
go_pid=$!
swiftc -parse-as-library -O -target arm64-apple-macos14 app/*.swift -o "$app/Contents/MacOS/Laz"
swiftc -parse-as-library -target arm64-apple-macos14 app/Theme.swift scripts/icon.swift -o build/icon
build/icon build/Laz.iconset
iconutil -c icns build/Laz.iconset -o "$app/Contents/Resources/Laz.icns"
wait "$go_pid"
cp build/xray-macos-arm64/{xray,geoip.dat,geosite.dat} "$app/Contents/Resources/bin/"
cp build/xray-macos-arm64/LICENSE "$app/Contents/Resources/Xray-LICENSE.txt"
cp scripts/install.sh scripts/uninstall.sh "$app/Contents/Resources/"
cat > "$app/Contents/Info.plist" <<P
<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0"><dict>
<key>CFBundleIdentifier</key><string>local.laz.app</string>
<key>CFBundleName</key><string>Laz</string>
<key>CFBundleExecutable</key><string>Laz</string>
<key>CFBundleIconFile</key><string>Laz</string>
<key>CFBundlePackageType</key><string>APPL</string>
<key>CFBundleShortVersionString</key><string>$version</string>
<key>CFBundleDevelopmentRegion</key><string>ru</string>
<key>LSMinimumSystemVersion</key><string>14.0</string>
</dict></plist>
P
codesign --force --sign - "$app/Contents/Resources/bin/laz"
build/lazsign sign "$sign_key" "$app/Contents/Resources/bin" "$version"
codesign --force --sign - "$app"
echo "Готово: $app"
