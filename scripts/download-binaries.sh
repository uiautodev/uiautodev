#!/usr/bin/env bash
#
# 下载打包所需的 adb / ios / hdc 压缩包并解压到 ./binaries/<target>。
#
# 用法:
#   scripts/download-binaries.sh [darwin|windows|all] [--force]
#
# 每个 target 解压成功后会写一个 .stamp（缓存格式版本、adb/ios/hdc 版本号和
# 每个文件的 sha256）。下次运行时如果 .stamp 与当前版本一致、文件齐全且校验和
# 匹配，就跳过下载；加 --force 或设置 FORCE_BINARIES=1 强制重新下载。
#
# 解压先落到 $DEST 下的临时目录再整体 mv 就位，.stamp 也先写 .stamp.tmp 再 mv；
# 整个流程用 $DEST/.lock 串行化，避免两个构建同时改写同一个 binaries/。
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

# Bump when the cache layout or the extraction logic changes (new helper, new
# archive layout, different post-processing), so old stamps cannot be reused.
CACHE_VERSION=1

usage() {
    echo "usage: $0 [darwin|windows|all] [--force]" >&2
    echo "  --force, -f   re-download even when the cached files match (also FORCE_BINARIES=1)" >&2
    exit 1
}

extract_zip() {
    local archive="$1" dir="$2" tar_bin root
    mkdir -p "$dir"
    if command -v unzip >/dev/null 2>&1; then
        unzip -oq "$archive" -d "$dir"
        return
    fi
    # bsdtar can read zip archives, GNU tar cannot. Git for Windows ships GNU
    # tar (no unzip either), so fall back to the bsdtar that Windows itself
    # provides in %SystemRoot%\System32, which Git's tar shadows in PATH.
    root="${SYSTEMROOT:-}"
    if [ -n "$root" ] && command -v cygpath >/dev/null 2>&1; then
        root="$(cygpath -u "$root")"
    fi
    for tar_bin in "$(command -v bsdtar || true)" "${root:+$root/System32/tar.exe}" tar; do
        [ -n "$tar_bin" ] || continue
        if [ -x "$tar_bin" ] || command -v "$tar_bin" >/dev/null 2>&1; then
            if "$tar_bin" --version 2>/dev/null | grep -qi bsdtar; then
                "$tar_bin" -xf "$archive" -C "$dir"
                return
            fi
        fi
    done
    echo "no zip extractor (unzip or bsdtar) found for $archive" >&2
    return 1
}

fetch_zip() {
    local path="$1" dir="$2"
    local archive
    archive="$(mktemp "$STAGE/archive.XXXXXX")"
    echo "downloading $BASE_URL/$path"
    curl -fL --retry 3 --retry-delay 2 --progress-bar "$BASE_URL/$path" -o "$archive"
    extract_zip "$archive" "$dir"
    rm -f "$archive"
}

sha256_file() {
    if command -v sha256sum >/dev/null 2>&1; then
        sha256sum "$1" | awk '{print $1}'
    elif command -v shasum >/dev/null 2>&1; then
        shasum -a 256 "$1" | awk '{print $1}'
    else
        echo "sha256sum/shasum not found; cannot verify $1" >&2
        return 1
    fi
}

# Version fingerprint written next to the extracted files, so an unchanged
# version directory can be reused on the next run instead of re-downloading.
expected_stamp() {
    echo "v=$CACHE_VERSION adb=$ADB_VERSION ios=$IOS_VERSION hdc=$HDC_VERSION"
}

up_to_date() {
    local target="$1"
    shift
    local stamp="$DEST/$target/.stamp"
    local file expected actual
    [ -f "$stamp" ] || return 1
    [ "$(head -n 1 "$stamp")" = "$(expected_stamp)" ] || return 1
    for file in "$@"; do
        [ -s "$DEST/$target/$file" ] || return 1
        expected="$(awk -v f="$file" '$2 == f { print $1; exit }' "$stamp")"
        [ -n "$expected" ] || return 1
        actual="$(sha256_file "$DEST/$target/$file")" || return 1
        [ "$actual" = "$expected" ] || return 1
    done
    return 0
}

write_stamp() {
    local target="$1"
    shift
    local file sum sums="" tmp="$DEST/$target/.stamp.tmp"
    for file in "$@"; do
        sum="$(sha256_file "$DEST/$target/$file")" || return 1
        sums="$sums$sum  $file"$'\n'
    done
    {
        expected_stamp
        printf '%s' "$sums"
    } > "$tmp"
    mv -f "$tmp" "$DEST/$target/.stamp"
}

LOCK_DIR=""
STAGE=""

cleanup() {
    [ -z "$STAGE" ] || rm -rf "$STAGE"
    [ -z "$LOCK_DIR" ] || rm -rf "$LOCK_DIR"
}
trap cleanup EXIT

acquire_lock() {
    local lock="$DEST/.lock"
    local owner waited=0
    mkdir -p "$DEST"
    while :; do
        if mkdir "$lock" 2>/dev/null; then
            echo $$ > "$lock/pid"
            # A waiter that saw a stale lock may have replaced it between our
            # mkdir and the pid write; only proceed when we still own it.
            if [ "$(cat "$lock/pid" 2>/dev/null || true)" = "$$" ]; then
                break
            fi
            continue
        fi
        owner=""
        [ -f "$lock/pid" ] && owner="$(cat "$lock/pid" 2>/dev/null || true)"
        if [ -n "$owner" ] && ! kill -0 "$owner" 2>/dev/null; then
            # Re-read before removing: another waiter may have replaced the
            # stale lock while we were checking it.
            if [ "$(cat "$lock/pid" 2>/dev/null || true)" = "$owner" ]; then
                echo "removing stale lock $lock (pid $owner is gone)" >&2
                rm -rf "$lock"
            fi
            continue
        fi
        waited=$((waited + 1))
        if [ "$waited" -ge 600 ]; then
            echo "timed out waiting for $lock; another build is still downloading binaries" >&2
            echo "remove $lock if no other build is running" >&2
            exit 1
        fi
        sleep 1
    done
    LOCK_DIR="$lock"
}

release_lock() {
    if [ -n "$LOCK_DIR" ]; then
        rm -rf "$LOCK_DIR"
        LOCK_DIR=""
    fi
}

start_stage() {
    STAGE="$(mktemp -d "$DEST/.stage.XXXXXX")"
}

finish_stage() {
    local target="$1"
    rm -rf "$DEST/$target"
    mv "$STAGE/$target" "$DEST/$target"
    rm -rf "$STAGE"
    STAGE=""
}

darwin_cache_hit() {
    [ "$FORCE" != 1 ] && up_to_date darwin adb ios hdc libusb_shared.dylib || return 1
    # The stamp only tracks content; restore the executable bits that copying,
    # unzipping or restoring binaries/ can drop.
    chmod +x "$DEST/darwin/adb" "$DEST/darwin/ios" "$DEST/darwin/hdc"
    echo "darwin binaries up to date ($(expected_stamp)), skipping download"
}

download_darwin() {
    if darwin_cache_hit; then
        return 0
    fi

    start_stage
    fetch_zip "adb/$ADB_VERSION/adb-darwin.zip" "$STAGE/darwin"
    fetch_zip "ios/$IOS_VERSION/ios-darwin.zip" "$STAGE/darwin"
    fetch_zip "hdc/$HDC_VERSION/hdc-darwin-arm64.zip" "$STAGE/darwin-arm64"
    fetch_zip "hdc/$HDC_VERSION/hdc-darwin-amd64.zip" "$STAGE/darwin-amd64"

    # The macOS app is universal, so merge the per-architecture hdc archives.
    lipo -create "$STAGE/darwin-arm64/hdc" "$STAGE/darwin-amd64/hdc" \
        -output "$STAGE/darwin/hdc"
    lipo -create "$STAGE/darwin-arm64/libusb_shared.dylib" \
        "$STAGE/darwin-amd64/libusb_shared.dylib" \
        -output "$STAGE/darwin/libusb_shared.dylib"
    chmod +x "$STAGE/darwin/adb" "$STAGE/darwin/ios" "$STAGE/darwin/hdc"
    finish_stage darwin
    write_stamp darwin adb ios hdc libusb_shared.dylib
}

windows_cache_hit() {
    [ "$FORCE" != 1 ] && up_to_date windows adb.exe AdbWinApi.dll AdbWinUsbApi.dll hdc.exe ios.exe libusb_shared.dll || return 1
    echo "windows binaries up to date ($(expected_stamp)), skipping download"
}

download_windows() {
    if windows_cache_hit; then
        return 0
    fi

    start_stage
    fetch_zip "adb/$ADB_VERSION/adb-windows-amd64.zip" "$STAGE/windows"
    fetch_zip "ios/$IOS_VERSION/ios-windows-amd64.zip" "$STAGE/windows"
    fetch_zip "hdc/$HDC_VERSION/hdc-windows-amd64.zip" "$STAGE/windows"
    finish_stage windows
    write_stamp windows adb.exe AdbWinApi.dll AdbWinUsbApi.dll hdc.exe ios.exe libusb_shared.dll
}

target=""
targets=0
FORCE="${FORCE_BINARIES:-0}"
for arg in "$@"; do
    case "$arg" in
        -f|--force) FORCE=1 ;;
        darwin|windows|all)
            target="$arg"
            targets=$((targets + 1))
            [ "$targets" -le 1 ] || usage
            ;;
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

acquire_lock
case "$target" in
    darwin) download_darwin ;;
    windows) download_windows ;;
    all)
        download_darwin
        download_windows
        ;;
    *) usage ;;
esac
release_lock

echo "binaries ready in $DEST"
