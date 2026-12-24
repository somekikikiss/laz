#!/bin/bash
# Скачивает официальный Xray закреплённой версии и сверяет sha256.
# fetch-xray.sh [macos-arm64|linux-amd64|linux-arm64|windows-amd64|android-arm64|android-amd64]
set -euo pipefail
cd "$(dirname "$0")/.."
target=${1:-macos-arm64}
version=v26.12.22
case $target in
  macos-arm64)   asset=macos-arm64-v8a   sha=c3557df4142391c5d10e9f05ef35bd7ed5ea0bb6e6d847eeb03ec350db2f130d ;;
  linux-amd64)   asset=linux-64          sha=70d9c5eaee8950b117c1a00ee118ae1e65d3bfd4217c7447a4b37b0cb9d7d34e ;;
  linux-arm64)   asset=linux-arm64-v8a   sha=8285bb6947cd549abdee391ec022860bdf1230a410b4fc57bd2ecbedbe9c4bd6 ;;
  windows-amd64) asset=windows-64        sha=911102b2e68f91e38c44a54081657c25c586a1f4119a809b68e24c2e382a369d ;;
  android-arm64) asset=android-arm64-v8a sha=ba5dd0993cb79f43f061cdc786d1b01bd7476782696d787b4e43388daf129373 ;;
  android-amd64) asset=android-amd64     sha=f64de50be70dbb916ffc1f780e1e69f633026be41939856c6e06039c8bc1d9c3 ;;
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
