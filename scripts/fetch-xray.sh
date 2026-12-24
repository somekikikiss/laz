#!/bin/bash
# Скачивает официальный Xray закреплённой версии и сверяет sha256.
# fetch-xray.sh [macos-arm64|linux-amd64|linux-arm64|windows-amd64|android-arm64|android-amd64]
set -euo pipefail
cd "$(dirname "$0")/.."
target=${1:-macos-arm64}
version=v26.7.28
case $target in
  macos-arm64)   asset=macos-arm64-v8a   sha=9b99a351febe31b7e0c7f22deeb1577a1da0b98aaa51aec7fd17832e68cf63d6 ;;
  linux-amd64)   asset=linux-64          sha=8195d909f1109b8f3d99eefe401a3c451d7bf4af71f24d3815420f77e5dd2a40 ;;
  linux-arm64)   asset=linux-arm64-v8a   sha=f5698bb218ada3b4022db26fafc39601c5f53b46b19eb76c9616325985807501 ;;
  windows-amd64) asset=windows-64        sha=c7172078fca4711bcd92a4774dcd1822544579c58816197575c47533317fd8d1 ;;
  android-arm64) asset=android-arm64-v8a sha=a442892c175fa648fc56866ec872aac441c5a6b8946a1b60f0258ae16a7fb402 ;;
  android-amd64) asset=android-amd64     sha=5b05c41dc0ae5edb14c234dff6e440dd081d6f5a1105c9c9892debcc5e0f8066 ;;
  *) echo "неизвестная платформа $target" >&2; exit 1 ;;
esac
dir=build/xray-$target
[ -f "$dir/.$sha" ] && exit 0
mkdir -p "$dir"
curl -fsSL --retry 3 --max-time 300 -o "$dir.zip" "https://github.com/XTLS/Xray-core/releases/download/$version/Xray-$asset.zip"
if command -v sha256sum >/dev/null; then echo "$sha  $dir.zip" | sha256sum -c - >/dev/null
else echo "$sha  $dir.zip" | shasum -a 256 -c - >/dev/null; fi
if command -v unzip >/dev/null; then unzip -qo "$dir.zip" -d "$dir"
else "$SYSTEMROOT/System32/tar.exe" -xf "$dir.zip" -C "$dir"; fi # Windows
rm "$dir.zip"
touch "$dir/.$sha"
