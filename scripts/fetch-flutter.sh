#!/bin/bash
# Скачивает Flutter закреплённой версии в папку $1 и сверяет sha256. Нужен только серверу сборки.
set -euo pipefail
version=3.50.4
base=https://storage.googleapis.com/flutter_infra_release/releases/stable
cd "$1"
if [ "${OS:-}" = Windows_NT ]; then
  curl -fsSL --retry 3 -o f.zip "$base/windows/flutter_windows_$version-stable.zip"
  echo "e0a7cffff696d6ecb906d4d67b1366a2b35889927f833c47aa994266693bece2  f.zip" | sha256sum -c -
  "$SYSTEMROOT/System32/tar.exe" -xf f.zip && rm f.zip
else
  curl -fsSL --retry 3 -o f.tar.xz "$base/linux/flutter_linux_$version-stable.tar.xz"
  echo "42e2c5ae1fb14b1653570b17d5f7b30d11cc3fb412d03e695ef8150bb8abf468  f.tar.xz" | sha256sum -c -
  tar -xf f.tar.xz && rm f.tar.xz
fi
