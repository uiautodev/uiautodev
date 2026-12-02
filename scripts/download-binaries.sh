#!/usr/bin/env bash
#
# 下载打包所需的 adb / ios / hdc 压缩包并解压到 ./binaries/<target>。
#
# 用法:
#   scripts/download-binaries.sh [darwin|windows|all] [--force]
#
# 每个 target 解压成功后会写一个 .stamp（记录 adb/ios/hdc 版本）。下次运行时如果
# .stamp 与当前版本一致且所需文件齐全，就跳过下载；加 --force 或设置
# FORCE_BINARIES=1 强制重新下载。
#
# 归档统一放在 https://dl.uiauto.dev/binaries 下，按辅助程序和版本分目录：
#   adb/<version>/adb-<platform>.zip
#   ios/<version>/ios-<platform>.zip
#   hdc/<version>/hdc-<platform>.zip
#
# 默认按当前系统选择目标；CI 里直接传目标平台。更新归档时上传到新的版本目录，
# 并同步修改 webserver/device/{adb,ios,hdc}_binary.go 中的 *RemoteVersion 与
# *ArchiveSHA256，具体见 DEVELOP.md。
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
BASE_URL="${BINARIES_BASE_URL:-https://dl.uiauto.dev/binaries}"
DEST="${BINARIES_DIR:-$ROOT/binaries}"

# Keep these in sync with webserver/device/{adb,ios,hdc}_binary.go
# (*RemoteVersion and the matching *ArchiveSHA256 table).
ADB_VERSION="${ADB_VERSION:-36.0.2}"
IOS_VERSION="${IOS_VERSION:-2025.10.20}"
HDC_VERSION="${HDC_VERSION:-3.1.0b}"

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

# Version fingerprint written next to the extracted files, so an unchanged
# version directory can be reused on the next run instead of re-downloading.
expected_stamp() {
    echo "adb=$ADB_VERSION ios=$IOS_VERSION hdc=$HDC_VERSION"
}

up_to_date() {
    local target="$1"
    shift
    local stamp="$DEST/$target/.stamp"
    local file
    [ -f "$stamp" ] || return 1
    [ "$(cat "$stamp")" = "$(expected_stamp)" ] || return 1
    for file in "$@"; do
        [ -s "$DEST/$target/$file" ] || return 1
    done
    return 0
}

write_stamp() {
    expected_stamp > "$DEST/$1/.stamp"
}

download_darwin() {
    if [ "$FORCE" != 1 ] && up_to_date darwin adb ios hdc libusb_shared.dylib; then
        echo "darwin binaries up to date ($(expected_stamp)), skipping download"
        return 0
    fi

    fetch_zip "adb/$ADB_VERSION/adb-darwin.zip" darwin
    fetch_zip "ios/$IOS_VERSION/ios-darwin.zip" darwin
    fetch_zip "hdc/$HDC_VERSION/hdc-darwin-arm64.zip" darwin-arm64
    fetch_zip "hdc/$HDC_VERSION/hdc-darwin-amd64.zip" darwin-amd64

    # The macOS app is universal, so merge the per-architecture hdc archives.
    lipo -create "$DEST/darwin-arm64/hdc" "$DEST/darwin-amd64/hdc" \
        -output "$DEST/darwin/hdc"
    lipo -create "$DEST/darwin-arm64/libusb_shared.dylib" \
        "$DEST/darwin-amd64/libusb_shared.dylib" \
        -output "$DEST/darwin/libusb_shared.dylib"
    chmod +x "$DEST/darwin/adb" "$DEST/darwin/ios" "$DEST/darwin/hdc"
    rm -rf "$DEST/darwin-arm64" "$DEST/darwin-amd64"
    write_stamp darwin
}

download_windows() {
    if [ "$FORCE" != 1 ] && up_to_date windows adb.exe AdbWinApi.dll AdbWinUsbApi.dll hdc.exe ios.exe libusb_shared.dll; then
        echo "windows binaries up to date ($(expected_stamp)), skipping download"
        return 0
    fi

    fetch_zip "adb/$ADB_VERSION/adb-windows-amd64.zip" windows
    fetch_zip "ios/$IOS_VERSION/ios-windows-amd64.zip" windows
    fetch_zip "hdc/$HDC_VERSION/hdc-windows-amd64.zip" windows
    write_stamp windows
}

target=""
FORCE="${FORCE_BINARIES:-0}"
for arg in "$@"; do
    case "$arg" in
        -f|--force) FORCE=1 ;;
        darwin|windows|all) target="$arg" ;;
        *) usage ;;
    esac
done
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
