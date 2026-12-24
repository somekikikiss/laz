#!/bin/bash
# Собирает файлы выпуска в build/release. В папку-аргумент заранее скачайте сборки GitHub:
#   gh run download НОМЕР -n linux -n windows -n android -D ПАПКА
# Ничего не публикует.
set -euo pipefail
from=$(cd "${1:?нужна папка со сборками GitHub}" && pwd)
cd "$(dirname "$0")/.."
version=$(cat VERSION) out=build/release android_key=${LAZ_ANDROID_KEY:-$HOME/.config/laz/android.pem}
[ -z "$(git status --porcelain)" ] || { echo "есть незакоммиченные изменения" >&2; exit 1; }
for os in linux windows; do
  [ -f packaging/signed/$os-amd64/manifest.sig ] || { echo "сначала scripts/sign-services.sh: нет подписи для $os" >&2; exit 1; }
  grep -q "\"$version\"" packaging/signed/$os-amd64/manifest.json || { echo "подпись для $os от другой версии" >&2; exit 1; }
done
one() { # имя файла в скачанных сборках
  local found; found=$(find "$from" -type f -name "$1"); [ -f "$found" ] || { echo "нет файла $1 или их несколько" >&2; exit 1; }
  echo "$found"
}
linux=$(one "Laz-$version-linux-x64.tar.gz") windows=$(one "Laz-$version-windows-x64-setup.exe") apk=$(one "Laz-$version-android-arm64-unsigned.apk")
[ ! -e "$out" ] || { echo "$out уже есть, уберите его" >&2; exit 1; }
scripts/build.sh
codesign --verify --strict build/Laz.app
mkdir -p "$out"
stage=$(mktemp -d)
ditto build/Laz.app "$stage/Laz.app"
ln -s /Applications "$stage/Applications"
cp packaging/macos/README.txt "$stage/Как установить.txt"
hdiutil create -quiet -volname Laz -srcfolder "$stage" -format UDZO "$out/Laz-$version-macos-arm64.dmg"
cp "$linux" "$windows" "$out/"
build/lazsign apk "$android_key" "$apk" "$out/Laz-$version-android-arm64.apk"
(cd "$out" && shasum -a 256 Laz-* | tee SHA256SUMS)
