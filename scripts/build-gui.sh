#!/bin/bash
# Собирает Laz с окном на Flutter: build-gui.sh linux|windows|android|android-test
# Папки платформ Flutter создаёт сам, поверх кладём свои файлы: так в репозитории нет чужих шаблонов.
set -euo pipefail
cd "$(dirname "$0")/.."
kind=$1 version=$(cat VERSION) key=$(cat packaging/update.pub)
flags="-s -w -X main.version=$version -X main.updateKey=$key"
root=$PWD
flutter config --no-analytics >/dev/null
prepare() { # платформа
  cd "$root/gui"
  flutter create --no-pub --org local.laz --project-name laz --platforms="$1" . >/dev/null
  cd "$root"
}
replace() { # файл, что, на что — и падаем, если шаблон Flutter изменился
  grep -q -- "$2" "$1" || { echo "в $1 нет «$2»" >&2; exit 1; }
  sed -i "s#$2#$3#g" "$1"
}
# Go собирает одинаковый файл на любой машине, поэтому служба подписывается заранее на Маке автора
# (scripts/sign-services.sh), а здесь только сверяется с подписью. Ключа на сервере сборки нет.
signed() { # система, папка
  local from=packaging/signed/${1/\//-}
  (cd "$2" && sha256sum -- * )
  if grep -q "\"version\": \"$version\"" "$from/manifest.json" 2>/dev/null; then
    cp "$from"/manifest.{json,sig} "$2/"
    go run ./cmd/lazsign check "$key" "$2" "$version" "$1"
  else echo "Сборка без подписи: обновление службы спросит пароль"; fi
}
mkdir -p build/dist
case $kind in
linux)
  scripts/fetch-xray.sh linux-amd64
  prepare linux
  replace gui/linux/CMakeLists.txt 'set(BINARY_NAME "laz")' 'set(BINARY_NAME "laz-gui")'
  replace gui/linux/CMakeLists.txt 'local.laz.laz' 'local.laz.app'
  (cd gui && flutter build linux --release --dart-define=LAZ_VERSION="$version")
  out=build/laz-$version-linux-x64
  rm -rf "$out"; cp -r gui/build/linux/x64/release/bundle "$out"
  mkdir "$out/service"
  CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -trimpath -buildvcs=false -ldflags "$flags" -o "$out/service/laz" ./cmd/laz
  cp build/xray-linux-amd64/{xray,geoip.dat,geosite.dat} packaging/linux/{laz.service,install.sh,uninstall.sh} "$out/service/"
  signed linux/amd64 "$out/service"
  cp build/xray-linux-amd64/LICENSE "$out/Xray-LICENSE.txt"
  cp packaging/linux/README.txt gui/laz.png "$out/"
  tar -czf "build/dist/Laz-$version-linux-x64.tar.gz" -C build "$(basename "$out")"
  ;;
windows)
  scripts/fetch-xray.sh windows-amd64
  prepare windows
  replace gui/windows/CMakeLists.txt 'set(BINARY_NAME "laz")' 'set(BINARY_NAME "laz-gui")'
  replace gui/windows/runner/main.cpp 'L"laz"' 'L"Laz"'
  cp gui/laz.ico gui/windows/runner/resources/app_icon.ico
  (cd gui && flutter build windows --release --dart-define=LAZ_VERSION="$version")
  rm -rf build/windows; cp -r gui/build/windows/x64/runner/Release build/windows
  # Библиотеки Visual C++ кладём рядом: на чистой Windows их может не быть.
  redist=$(ls -d "/c/Program Files/Microsoft Visual Studio/"*/*/VC/Redist/MSVC/*/x64/Microsoft.VC*.CRT | tail -1)
  cp "$redist"/{msvcp140,vcruntime140,vcruntime140_1}.dll build/windows/
  mkdir build/windows/service
  CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -buildvcs=false -ldflags "$flags" -o build/windows/service/laz.exe ./cmd/laz
  cp build/xray-windows-amd64/{xray.exe,wintun.dll,geoip.dat,geosite.dat} build/windows/service/
  signed windows/amd64 build/windows/service
  cp build/xray-windows-amd64/LICENSE build/windows/Xray-LICENSE.txt
  cp build/xray-windows-amd64/LICENSE-Wintun build/windows/Wintun-LICENSE.txt
  cp gui/laz.ico build/
  ;;
android|android-test)
  abi=arm64-v8a goarch=arm64 xarch=arm64 cc=aarch64 platform=android-arm64
  [ "$kind" = android-test ] && abi=x86_64 goarch=amd64 xarch=amd64 cc=x86_64 platform=android-x64
  scripts/fetch-xray.sh android-$xarch
  prepare android
  a=gui/android/app/src/main
  gradle=gui/android/app/build.gradle.kts
  replace $gradle 'local.laz.laz' 'local.laz.app'
  replace $gradle 'minSdk = flutter.minSdkVersion' 'minSdk = 26'
  cat >> $gradle <<'G'

// Xray запускается отдельной программой, поэтому должен лежать на диске, а не внутри APK.
android { packaging { jniLibs { useLegacyPackaging = true } } }
G
  rm -rf $a/kotlin $a/res/mipmap-*
  mkdir -p $a/kotlin/local/laz/app $a/res/{xml,mipmap-anydpi-v26,drawable,values} $a/assets $a/jniLibs/$abi
  cp packaging/android/kotlin/*.kt $a/kotlin/local/laz/app/
  cp packaging/android/AndroidManifest.xml $a/
  cp packaging/android/no_backup.xml $a/res/xml/
  cp packaging/android/ic_launcher.xml $a/res/mipmap-anydpi-v26/
  cp packaging/android/{ic_foreground,ic_status}.xml $a/res/drawable/
  echo '<resources><color name="night">#14182B</color></resources>' > $a/res/values/laz.xml
  cp build/xray-android-$xarch/{geoip.dat,geosite.dat} $a/assets/
  cp build/xray-android-$xarch/xray $a/jniLibs/$abi/libxray.so
  CC=$ANDROID_NDK_HOME/toolchains/llvm/prebuilt/linux-x86_64/bin/$cc-linux-android26-clang \
    CGO_ENABLED=1 GOOS=android GOARCH=$goarch go build -trimpath -buildvcs=false -buildmode=c-shared \
    -ldflags "-s -w -extldflags=-Wl,-z,max-page-size=16384,-soname,liblaz.so" -o $a/jniLibs/$abi/liblaz.so ./cmd/lazandroid
  rm -f $a/jniLibs/$abi/liblaz.h
  [ "$kind" = android-test ] && exit 0
  major=${version%%.*} rest=${version#*.}
  code=$((major * 10000 + ${rest%%.*} * 100 + ${rest#*.}))
  (cd gui && flutter build apk --release --target-platform $platform --build-name "$version" --build-number $code --dart-define=LAZ_VERSION="$version")
  cp gui/build/app/outputs/flutter-apk/app-release.apk "build/dist/Laz-$version-android-arm64-unsigned.apk"
  # Выпуск подписывает автор у себя, а здесь одноразовым ключом проверяем, что такая подпись верна для Android.
  go run ./cmd/lazsign apk "$RUNNER_TEMP/check.pem" "build/dist/Laz-$version-android-arm64-unsigned.apk" build/check.apk
  tools=$(ls -d "$ANDROID_HOME"/build-tools/* | sort -V | tail -1)
  "$tools/apksigner" verify --verbose --min-sdk-version 26 build/check.apk
  "$tools/zipalign" -c -P 16 4 build/check.apk
  ;;
esac
