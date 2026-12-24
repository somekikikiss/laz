#!/bin/bash
# Собирает службы для Linux и Windows, подписывает их ключом с этого Мака и кладёт подпись в репозиторий.
# Версия Go должна совпадать с той, что в .github/workflows/build.yml, иначе файлы получатся другими.
set -euo pipefail
cd "$(dirname "$0")/.."
version=$(cat VERSION) key=$(cat packaging/update.pub) sign_key=${LAZ_SIGN_KEY:-$HOME/.config/laz/signing.key}
want=$(sed -n 's/.*go-version: "\(.*\)".*/go\1/p' .github/workflows/build.yml)
[ "$(go env GOVERSION)" = "$want" ] || { echo "нужен $want, а здесь $(go env GOVERSION)" >&2; exit 1; }
go build -o build/lazsign ./cmd/lazsign
[ "$(build/lazsign pub "$sign_key")" = "$key" ] || { echo "ключ не подходит к packaging/update.pub" >&2; exit 1; }
for os in linux windows; do
  scripts/fetch-xray.sh $os-amd64
  dir=build/sign-$os ext=; [ $os = windows ] && ext=.exe
  mkdir -p $dir packaging/signed/$os-amd64
  CGO_ENABLED=0 GOOS=$os GOARCH=amd64 go build -trimpath -buildvcs=false \
    -ldflags "-s -w -X main.version=$version -X main.updateKey=$key" -o $dir/laz$ext ./cmd/laz
  cp build/xray-$os-amd64/{xray$ext,geoip.dat,geosite.dat} $dir/
  [ $os = windows ] && cp build/xray-windows-amd64/wintun.dll $dir/
  build/lazsign sign "$sign_key" $dir "$version" $os/amd64
  cp $dir/manifest.{json,sig} packaging/signed/$os-amd64/
done
