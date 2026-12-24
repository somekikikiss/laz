#!/bin/bash
# Скачивает официальный Xray закреплённой версии в build/xray и сверяет sha256.
set -euo pipefail
cd "$(dirname "$0")/.."
source scripts/xray.env
[ -f "build/xray/.$XRAY_SHA256" ] && exit 0
mkdir -p build/xray
curl -fsSL --max-time 300 -o build/xray.zip \
  "https://github.com/XTLS/Xray-core/releases/download/$XRAY_VERSION/Xray-macos-arm64-v8a.zip"
echo "$XRAY_SHA256  build/xray.zip" | shasum -a 256 -c - >/dev/null
unzip -qo build/xray.zip xray geoip.dat geosite.dat LICENSE -d build/xray
touch "build/xray/.$XRAY_SHA256"
