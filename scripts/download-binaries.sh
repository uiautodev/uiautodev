#!/usr/bin/env bash
#
# 下载打包所需的 adb / ios / hdc 压缩包并解压到 ./binaries/<target>。
#
# 用法:
#   scripts/download-binaries.sh [darwin|windows|all]
#
# 归档统一放在 https://dl.uiauto.dev/binaries 下的三个目录里：
#   adb/<platform>.zip
#   ios/<platform>.zip
#   hdc/<platform>.zip
#
# 默认按当前系统选择目标；CI 里直接传目标平台。更新归档请用 rclone 上传到
# r2:uiautodev/binaries/，并同步修改 webserver/device/{adb,ios,hdc}_binary.go
# 中的 *RemoteVersion，具体见 DEVELOP.md。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BASE_URL="${BINARIES_BASE_URL:-https://dl.uiauto.dev/binaries}"
DEST="${BINARIES_DIR:-$ROOT/binaries}"

usage() {
    echo "usage: $0 {darwin|windows|all}" >&2
    exit 1
}

extract_zip() {
    local archive="$1" target="$2"
    mkdir -p "$DEST/$target"
    if command -v unzip >/dev/null 2>&1; then
        unzip -oq "$archive" -d "$DEST/$target"
    else
        # bsdtar on Windows/macOS handles zip archives too.
        tar -xf "$archive" -C "$DEST/$target"
    fi
}

fetch_zip() {
    local path="$1" target="$2"
    local archive
    archive="$(mktemp)"
    echo "downloading $BASE_URL/$path"
    curl -fL --retry 3 --retry-delay 2 --progress-bar "$BASE_URL/$path" -o "$archive"
    extract_zip "$archive" "$target"
    rm -f "$archive"
}

download_darwin() {
    fetch_zip adb/adb-darwin.zip darwin
    fetch_zip ios/ios-darwin.zip darwin
    fetch_zip hdc/hdc-darwin-arm64.zip darwin-arm64
    fetch_zip hdc/hdc-darwin-amd64.zip darwin-amd64

    # The macOS app is universal, so merge the per-architecture hdc archives.
    lipo -create "$DEST/darwin-arm64/hdc" "$DEST/darwin-amd64/hdc" \
        -output "$DEST/darwin/hdc"
    lipo -create "$DEST/darwin-arm64/libusb_shared.dylib" \
        "$DEST/darwin-amd64/libusb_shared.dylib" \
        -output "$DEST/darwin/libusb_shared.dylib"
    chmod +x "$DEST/darwin/adb" "$DEST/darwin/ios" "$DEST/darwin/hdc"
    rm -rf "$DEST/darwin-arm64" "$DEST/darwin-amd64"
}

download_windows() {
    fetch_zip adb/adb-windows-amd64.zip windows
    fetch_zip ios/ios-windows-amd64.zip windows
    fetch_zip hdc/hdc-windows-amd64.zip windows
}

target="${1:-}"
if [ -z "$target" ]; then
    case "$(uname -s)" in
        Darwin) target=darwin ;;
        MINGW*|MSYS*|CYGWIN*) target=windows ;;
        *) usage ;;
    esac
fi

case "$target" in
    darwin) download_darwin ;;
    windows) download_windows ;;
    all)
        download_darwin
        download_windows
        ;;
    *) usage ;;
esac

echo "binaries ready in $DEST"
