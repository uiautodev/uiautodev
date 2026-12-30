# Platforms and devices

How helpers, Huawei CPH cloudphones, iOS simulators and vphone virtual iPhones are integrated.

## Device helper binaries

The desktop app ships the `adb` and `hdc` helpers (under `Contents/MacOS/` on
macOS and in the `tools/` directory on Windows), so no extra download is needed there.
The macOS `hdc` is merged into a universal binary during packaging.

The server (`uiautodev-server` and the npm package) does not embed them. The first time
a platform feature is used, the matching archive is downloaded from
`https://dl.uiauto.dev/binaries/<helper>/<version>/<helper>-<platform>.zip`, unpacked and
cached:

| Helper | Archives |
|------|------|
| adb | `adb/36.0.2/adb-darwin.zip`, `adb/36.0.2/adb-windows-amd64.zip` |
| hdc | `hdc/3.1.0b/hdc-darwin-arm64.zip`, `hdc/3.1.0b/hdc-darwin-amd64.zip`, `hdc/3.1.0b/hdc-windows-amd64.zip` |

The cache lives in `~/Library/Application Support/uiautodev/<helper>/<version>/`
(`%LOCALAPPDATA%\uiautodev\<helper>\<version>` on Windows); the version makes installed
clients pick up refreshed archives, and older version directories are removed once the
current one resolves. A helper already present on the system PATH takes precedence.
Linux servers still need to install `adb` themselves.

Each archive's sha256 is pinned in code (`adbArchiveSHA256` in
`webserver/device/android/adb_binary.go`, `hdcArchiveSHA256` in
`webserver/device/harmony/hdc_binary.go`); a mismatch is never unpacked or executed, and
both per-file and total unpacked size are capped so a corrupt or hostile archive cannot
fill the disk. Downloads time out after two minutes; on failure the helper falls back to
PATH and the download is retried after five minutes without restarting the server.

## Huawei CPH cloudphones

A Huawei CPH cloudphone joined with `adb connect <host>:<port>` shows up as `a-<host:port>`
with `device_type` `cloudphone`. The server identifies them
from the device properties: `ro.com.cph.cloud_app_engine` equal to `1`, or `phone_type`
equal to `cloudphone`. When the properties cannot be read the device shows the platform
name rather than "Physical", so a transient failure is not reported as a wrong kind.

These images only switch their system language through `am update-config --locale <tag>`;
writing the locale properties (`system_locales`, `persist.sys.locale`) has no effect there.
Only images without that command fall back to the property write. Simulated location is
injected into `/data/gps/fifo` as `longitude=...:latitude=...`; only the GPS fields are
written, altitude is optional, coordinates are WGS84, and the base-station and WiFi BSSID
fields are left to the device. There is no documented command to clear the simulated location, so
clear requests return unsupported. Country and timezone remain emulator-only and return
unsupported. Everything else (screen, input, app management, opening links) works like any
other network Android device.

Network Android devices are listed by default; pass `-hide-remote` (server config
`HideRemote`) to hide them. The old `-allow-remote` flag is deprecated and kept only
as a no-op compatibility alias.

## iOS simulators

Booted iOS simulators on macOS appear in the device list next to physical devices, with the
same `i-<UDID>` device ID. Simulators are driven by the prebuilt
[devicekit-ios](https://github.com/mobile-next/devicekit-ios) XCUITest runner, so no
WebDriverAgent, Xcode build or code signing is involved.

- Start the simulator with Device Hub or `xcrun simctl boot <UDID>`; only booted simulators are listed.
- A simulator's `product_type` and `model` are resolved from its stable simctl `deviceTypeIdentifier`, independent of any user-defined device name.
- The first interaction downloads the pinned runner from GitHub Releases (about 10 MB, FSL-1.1,
  fetched at runtime and not bundled with the installer), installs it and caches it under
  `~/Library/Application Support/uiautodev/devicekit-ios/sim/`. The download goes through the
  [gh-proxy.com](https://gh-proxy.com/) mirror first, then other public mirrors, and only
  then github.com directly; the archive is checked against the pinned per-architecture size
  and SHA-256, and a mismatch is discarded in favour of the next source. The background WDA
  watcher never downloads the runner for a simulator; that only happens on real interaction.
  Offline, simulators can be listed but not controlled.
- With several booted simulators the ports are allocated automatically from `8100` in UDID order
  and stay fixed for the life of the process. Set the WDA port in the device settings to override
  it. A simulator serves JSON-RPC and MJPEG on that one port, so the MJPEG port setting does not
  apply to simulators.
- Physical devices running iOS 27 or later automatically use the system's native control
  services (`remoteAXService`, CoreDevice HID / AppService / pasteboard / location), so no
  WebDriverAgent install or code signing is needed. The device must have Developer Mode
  enabled. When the RSD handshake lacks the developer services such as
  `coredevice.appservice` — the Developer Disk Image is not installed — while the device
  exposes the `cryptexd` remote service, uiautodev automatically downloads the pinned
  `ddi-27C47` Cryptex1 DDI and caches it under the XDG data directory
  (`$XDG_DATA_HOME/uiautodev/ios-ddi/`, `%LOCALAPPDATA%\uiautodev\ios-ddi\` on Windows):
  downloads prefer public mirrors and fall back to GitHub on timeout;
  BuildManifest.plist is checked against a built-in SHA-256 and the other four payload
  files against the SHA-384 digests the manifest declares; concurrent requests trigger
  only one download and install.
  The assets are signed by Apple TSS (a Cryptex1 ticket) and installed by the device's
  `cryptexd`; the cryptex is persisted, so it survives device reboots without reinstalling.
  A failed install (Developer Mode off, gs.apple.com unreachable) is reported directly and
  never falls back to WDA. These devices also expose no WebDriverAgent forwarding endpoint for
  `/connect`. Physical-device location simulation no longer depends on WebDriverAgent: iOS 27+
  uses native control location, iOS 17-26 uses a go-ios instruments session over the RSD tunnel
  (cached per UDID and serialized, rebuilt and retried once when the connection fails), and
  iOS 16 and earlier uses lockdown simulatelocation (unknown versions retry the lookup and probe
  RSD before falling back). Physical devices support latitude and longitude only and return
  HTTP 400 when altitude is supplied; a failed clear returns an error and the next request
  reconnects and retries. Live screen frames on these devices use the
  CoreDevice display stream (HEVC RTP): browsers with WebCodecs HEVC decode the raw stream
  directly without external programs such as `ffmpeg`; otherwise the server falls back to a
  screenshot stream. If the media stream is unavailable the device also falls back to
  screenshot polling.
  Apart from simulated location, physical devices on iOS 26 or earlier (or with an unknown OS
  version) still use WebDriverAgent: the tunnel, app listing and install/uninstall, WDA launch,
  screenshots and MJPEG all run in-process through the go-ios library, with no external `ios`
  helper binary; the simulator path does not change it.
- In the iOS toolbar, Recents opens the app switcher by pressing Home twice (~150 ms apart) on
  every iOS backend (iOS 27 native control, simulators, vphone and older physical devices via
  WDA); Power is enabled only on iOS 27 physical devices, simulators and vphone, and stays
  disabled on older physical devices.

## vphone virtual iPhones

[vphone-cli](https://github.com/Lakr233/vphone-cli) runs virtual iPhones on Apple Silicon Macs
through Virtualization.framework. uiautodev reads the machine list through the
Launchpad-installed `vphone-cli` (default library `~/.vphone/machines`) and probes each
machine's control socket, so a running machine does not need to be attached to the system
usbmuxd to appear in the device list with the same `i-<UDID>` device ID (`platform` is `ios`,
`device_type` is `vphone`, `props.vphone` is `true`, with the machine name, hardware
`product_type` such as `iPhone14,2`, its marketing `model` name, and the iOS version attached).
It has no WebDriverAgent; automation uses the same resolved machine and the per-machine control
socket `~/.vphone/machines/<name>/vphone.sock` (vphoned): taps, swipes, keys, text input,
screenshots and the live screen stream, text clipboard, app listing / launch / stop / IPA
install, opening URLs, and accessibility UI trees.

- Start the machine from vphone-launchpad first; uiautodev only connects to machines that are
  already running and never starts or stops a VM itself unless `VPHONE_API_AUTO_RESTART=1` is
  set and the host API is not listening.
- Taps, swipes and key presses use host-level HID (the machine socket's `tap` / `swipe` /
  `key` verbs), so they do not depend on the guest accessibility service; text input uses
  keyboard events.
- The live view prefers a host-side H.264 video stream. uiautodev assigns every machine its own
  loopback port (starting at `41873`, picking a free one), persisted in `vphone-api.json` under
  the config directory, so multiple machines never collide. Managed listeners bind `127.0.0.1`
  only and use the fixed local token `uiautodev-vphone-api`. When a running machine was
  started without `--api-listen` (the connection is refused), the live view does not restart
  it by default and falls back to guest screenshots; setting `VPHONE_API_AUTO_RESTART=1` opts
  in to restarting that machine once with `vphone-cli` (`--api-listen 127.0.0.1:<port>` and
  its token) and then switching to H264. If launching with the API fails, the machine is
  relaunched with its plain launch arguments instead of being left stopped. Restarting
  interrupts that VM's current runtime state and drops custom launch arguments; if the
  restart fails or the browser lacks WebCodecs it falls back to guest screenshots. Setting
  `VPHONE_API_URL` and `VPHONE_API_TOKEN` also overrides this management for a single machine
  started manually with `--api-listen` (and disables automatic restarts).
- Opening the live view calls vphoned's `display.auto_lock.set` to set the guest's Auto-Lock to
  Never while a stream is open, so it no longer locks or turns its display off while idle; the
  previous timeout is remembered and restored when the last live view for the device closes.
  Older vphoned versions without that method keep the fallback 30-second screen-state check.
  Opening the device page, taking a screenshot, dumping the UI tree or sending tap / swipe /
  key / text input still calls `screen.unlock` to wake and unlock a machine that is on the
  Lock Screen.
- UI trees need vphoned to verify the foreground app, which it cannot do on the Home Screen
  (SpringBoard); open an app on the device first. The live view and input are unaffected.
- The machine library defaults to `~/.vphone/machines` and honours `VPHONE_LIBRARY_ROOT`; the
  newest `vphone-cli` under
  `/Library/Application Support/vphone-launchpad/Bundles/<version>/VPhone.bundle/Contents/MacOS/`
  is used.
