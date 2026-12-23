# uiautodev

A desktop app and web server for controlling Android, iOS and HarmonyOS phones from your computer, with support for controlling **multiple devices at once**.

Key features:

- View and control Android / iOS / HarmonyOS phone screens from your computer, with multi-device group control
- Embed a device screen into another page with an iframe, either read-only or controllable
- UI hierarchy tree, XPath queries, app management with package upload and install (or drop a package onto the phone screen), device clipboard, system language settings (Android emulators / iOS simulators), simulated location (Android emulators / iOS simulators / iPhones / vphone / MYT cloud phones), and opening URLs (Android / iOS simulators / vphone / MYT cloud phones)
- MCP server: let AI and automation clients operate devices directly
- Plugin extensibility and a web server you can use from any browser
- Cluster aggregation, multi-user device presence, Chinese/English UI and dark mode

![Android, iOS and HarmonyOS demo](docs/assets/uiautodev-demo.gif)

## Download and usage

The desktop app (macOS / Windows) and the server binaries for every platform can be downloaded from https://get.uiauto.dev.
The server can also be started directly with `npx uiautodev run`.

## Repository layout

| Directory | Description |
|-----------|-------------|
| Root | Desktop app and server source: `desktop/` (desktop entry), `webserver/`, `cmd/`, `internal/`, `frontend/`, `build/` |
| `npm/` | The `uiautodev` npm package that downloads and runs the server binary, i.e. `npx uiautodev run` |
| `images/` | Documentation images |
| `docs/` | Documentation assets, update notes and design documents |

Pushing an `x.y.z` tag builds and publishes the desktop app and server via `.github/workflows/release.yml`; the npm package keeps its own version (independent of app tags) and is released by `.github/workflows/npm-release.yml` when `npm/` changes.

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

Each archive's sha256 is pinned in code (`*ArchiveSHA256` in
`webserver/device/{adb,hdc}_binary.go`); a mismatch is never unpacked or executed, and
both per-file and total unpacked size are capped so a corrupt or hostile archive cannot
fill the disk. Downloads time out after two minutes; on failure the helper falls back to
PATH and the download is retried after five minutes without restarting the server.

## iOS simulators

Booted iOS simulators on macOS appear in the device list next to physical devices, with the
same `i-<UDID>` device ID. Simulators are driven by the prebuilt
[devicekit-ios](https://github.com/mobile-next/devicekit-ios) XCUITest runner, so no
WebDriverAgent, Xcode build or code signing is involved.

- Start the simulator with Device Hub or `xcrun simctl boot <UDID>`; only booted simulators are listed.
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
through Virtualization.framework. A running machine shows up on usbmuxd as a virtual USB
device, so it appears in the device list with the same `i-<UDID>` device ID (`platform` is
`ios`, `device_type` is `vphone`, `props.vphone` is `true`, with the machine name, model and
iOS version attached). It has no WebDriverAgent;
uiautodev resolves the machine through the Launchpad-installed `vphone-cli` and drives it over
the per-machine control socket `~/.vphone/machines/<name>/vphone.sock` (vphoned): taps, swipes,
keys, text input, screenshots and the live screen stream, text clipboard, app listing / launch /
stop / IPA install, opening URLs, and accessibility UI trees.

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

## uiautodev-server command line flags

| Flag | Default | Description |
|------|---------|-------------|
| `-addr` | `:33299` | HTTP listen address (all interfaces by default) |
| `-open` | | Open the home page in a browser after the server starts (when `-addr` is of the form `:port`, opens `http://localhost:port/`) |
| `-auth <user:pass>` | | Basic auth credentials (can be specified multiple times) |
| `-proxy-log <file>` | | Proxy log path (no logging when empty) |
| `-config-dir <dir>` | `~/.config/uiautodev` | Config directory holding `config.json` and the default plugin directory `<config-dir>/plugins`; use it to isolate state when running several servers |
| `-plugin-dir <dir>` | `<config-dir>/plugins` | Directory where user plugins are installed and loaded (highest priority; a plugin with the same name overrides older/bundled ones) |
| `-tls-addr <addr>` | | HTTPS listen address (an HTTP redirect listener is started on `-addr` at the same time) |
| `-tls-cert <file>` | | TLS certificate file (PEM) |
| `-tls-key <file>` | | TLS private key file (PEM) |
| `-ngrok` | | Expose the server publicly through ngrok |
| `-ngrok-authtoken <token>` | | ngrok authtoken (can also be set with the `NGROK_AUTHTOKEN` environment variable) |
| `-master-url <url>` | | HTTP(S) address of the upstream master, e.g. `https://master.example.com`; when set, this node joins it as a slave but is still a master itself. Only the origin is needed, the path is filled in automatically |
| `-token <token>` | | Slave token generated by the master; can also be set with the `UIAUTODEV_CLUSTER_TOKEN` environment variable |
| `-name <name>` | machine hostname | Name reported by the slave in the handshake (optional); the node name saved on the master under "Remote nodes" takes precedence |
| `-master-insecure` | | Skip master certificate verification (when the master uses a self-signed certificate) |
| `-disable-device-listing` | | Disable the device listing API (security hardening) |
| `-whitelist-file <file>` | | Device whitelist file, one ID per line (`#` comments and blank lines ignored); empty means all devices |
| `-blacklist-file <file>` | | Device blacklist file, one ID per line; a blacklisted device is invisible to the list, details, operations, MCP and cluster aggregation |
| `-allow-remote` | | List local Android devices connected over the network (`adb connect ip:port`) on this node; hidden by default on the server, including details, operations and MCP. The desktop app lists them by default; devices aggregated from cluster slaves are unaffected and remain governed by the whitelist/blacklist |
| `-verbose` | | Enable debug logging |
| `-version` | | Print the version and exit |

```sh
# Start the server and open the browser
uiautodev-server -open

# Use a specific port
uiautodev-server -addr :8080 -open
```

### Device access lists

`-whitelist-file` and `-blacklist-file` point at plain text files with one full device ID per line
(e.g. `a-SERIAL`, `i-UDID`). `#` starts a comment and blank lines are ignored. The files are read
once at startup, so a change requires a restart; a missing or unreadable file makes the server exit
instead of silently running without the restriction.

- An empty whitelist means no restriction; an empty blacklist hides nothing.
- IDs are matched exactly and the blacklist wins over the whitelist.
- The lists cover the device list, device details, operations, screenshots and screen streams,
  `/proxy/devices/...`, the MCP tools and the cluster snapshot; a hidden device returns `403`.
- A slave with a list only reports the permitted devices to its master. On a master, filter remote
  devices with their global ID `r-<slave>-<local>`.

```text
# whitelist.txt
a-1234567890        # Pixel 8
i-00008101-000A1B2C # iPhone
```

## Cluster mode

Every node is a master by default and aggregates devices from its slaves; a node can also join an upstream master as a slave, using the classic tunnel, direct connection or remote adb connect.

See [docs/cluster.en.md](docs/cluster.en.md) for flags, cascading, ADB relay and deployment notes.

## Multi-user access and device presence

When several people share one server, uiautodev can reuse the identity provided by oauth2-proxy / nginx `auth_request`, show who is controlling or observing each device, and support takeover, read-only observing and idle release.

- Identity: trusted proxy headers > built-in login > anonymous (per browser session)
- An anonymous browser must choose a nickname before the web UI opens; other users see it in device occupancy. Anonymous callers without a nickname cannot occupy devices through the API and can only observe read-only.
- Use "Change avatar" in the top-right avatar menu to upload and crop a custom avatar. Images are stored under `avatars/` in the config directory with count/size caps and automatic stale cleanup, and are shown to other users in device occupancy; removing the avatar restores the proxy-provided image or the default pattern. With `require_identity` enabled, anonymous calls cannot upload or read avatars.
- Occupancy is renewed by activity and released after the idle timeout; takeover permission is No takeover, Admin only, or Allow everyone
- Observers can watch the screen, take screenshots and read the UI tree, but cannot control the device
- Configure it under Settings → Access & Presence, or edit `config.json` directly
- For CI that needs a stable device endpoint (adb for Android, WDA/devicekit for iOS): `PUT .../presence` to claim the device (API token control claims get a 12h lease by default, overridable with `ttl` and capped at 24h, that survives the idle timeout), `GET .../connect` for the address (unchanged while occupied), renew it more often than `idle_timeout`, then `DELETE .../presence` to release. See [Using a device from CI](docs/access-and-presence.md#ci-中使用设备) for the full script

The desktop app is a single-user client and always runs without device presence; its settings page hides the presence options. The feature only applies to a standalone server. See [docs/access-and-presence.md](docs/access-and-presence.md) for the full reference (configuration, permission matrix, oauth2-proxy example).

## Embedding a device view

A device screen can be embedded into another page with an iframe at `/device/<device ID>/embed` (the embed icon in the device control page header also copies the iframe code):

```html
<iframe
  src="https://uiautodev.example.com/device/a-1234567890/embed?mode=readonly"
  style="width: 360px; height: 640px; border: 0">
</iframe>
```

The device ID is the full ID shown in the device list (`a-` Android, `i-` iOS, `h-` HarmonyOS,
`d-` demo). The embedded page shows the screen only, with no navigation bar, footer, header or left
toolbar, and fits the iframe size.

| Parameter | Default | Description |
|-----------|---------|-------------|
| `mode` | `readonly` | `readonly` only streams the screen; `control` lets visitors operate the device inside the iframe |

- `mode=readonly` holds a read-only session for the device, renewed by a heartbeat and released when the page is closed.
- Read-only is also enforced by the server: input events sent over `scrcpy` / `frames` are dropped for observers.
- A read-only embed never shows "take over" / "request control" buttons; use the full device page to gain control.
- When someone else controls the device and observers are not allowed, the embed shows "device is in use" with the current occupant.
- `presence.allow_observers=false` makes read-only embeds unavailable for every device (idle ones too) and the page says observing is unavailable.

## API tokens and MCP authentication

A token represents one user identity and can call MCP and other APIs.

- Signed-in users (trusted proxy or built-in login, excluding anonymous visitors) automatically get a personal token on their first visit, stored in `~/.config/uiautodev/user.json` (honors `-config-dir`). The file uses a versioned `users` object layout so it can grow with new fields. Click the avatar in the top-right corner to copy your own token from the dropdown.
- The "Tokens" settings tab lists signed-in users with search by name, ID or email, role changes (`admin` / `user` / `observer`) and token reset; you can also create named API tokens and change their role, reset or delete them. The server generates the value (`ua-` prefix) and the list lets you copy it.
- The `observer` role is read-only: it can view the screen, screenshots and the UI tree, but cannot control or take over devices.
- Signed-in users get their own token on the MCP page by default; anonymous visitors still use the managed API tokens on the settings tab (requires the admin password).
- Call the API with `Authorization: Bearer <token>`; MCP clients may also append `?token=<token>` to a `/mcp/*` URL (the query form is not accepted by other APIs).
- The takeover permission decides who may take over: `none` (No takeover) lets nobody take over; `admin` (Admin only) lets only `admin` tokens take over; `all` (Allow everyone) lets every identity take over, including `user` tokens, browser users, trusted-proxy identities and anonymous callers that picked a nickname. A busy device can still be observed read-only when `allow_observers=true`. Anonymous callers without a nickname cannot occupy devices: control requests return 403 `nickname_required` and they can only observe.
- Without a token: once any API token is configured, MCP requests need a login identity (`-auth` JWT / Basic or a trusted proxy) and otherwise return 401 (`/mcp/tools` stays public); with no tokens configured, `-auth` keeps using login auth, otherwise the API and MCP stay open.
- A legacy `mcp_token` in `config.json` is migrated at startup into an admin token named `MCP`, and the old field is cleared.
- Named API tokens are stored in plain text under `api_tokens` in `config.json`, and signed-in user tokens under `users` in `user.json`. Removing the last admin token leaves nobody able to take over under the admin-only permission, while the allow-everyone permission still lets every identity take over. Changes take effect immediately, no restart needed.

MCP requests authenticated with a token act as `token:<id>` with the token name as the display name and follow the same occupancy, takeover and idle rules as the Web UI. Use `acquire_device` / `release_device` to claim and release devices; other device tools acquire a session automatically. See [docs/access-and-presence.md](docs/access-and-presence.md).

## API documentation

The server ships a built-in API reference at `/docs`: the left side is a directory tree of path prefixes with one row per endpoint, and the right side renders the OpenAPI 3.1 schema for parameters, request bodies, response fields, enums and example JSON. The standard OpenAPI document is served at `GET /openapi.json` and can be imported into Postman, Swagger or codegen tools.

Coding agents can read the same inventory as plain Markdown in [docs/api.md](docs/api.md). After adding or changing an endpoint, document its `Request:` / `Response:` in the handler comment (prefer `APIResponse<Type>` with a real Go type), add `Params:` and any behaviour caveat after `Response:`, and declare any additional representation of the same status code with `ResponseAlt: <media type> <schema>` (for example `ResponseAlt: application/xml string`), then run:

```sh
go generate ./webserver
```

The generator parses the Echo registrations in `webserver`, `webserver/cluster` and `webserver/device` that are mounted directly on `e` or an `e.Group(...)` (paths must be literals or same-package constants), builds schemas from the Go structs, then rewrites `webserver/apidoc/openapi.gen.json` and `docs/api.md`. Add an `example:"..."` struct tag to a field to control the example JSON on the docs page (JSON literals keep their type; other values are treated as strings); inline schemas in a handler comment accept the same value after `=`, for example `Response: APIResponse<{locale: string = "zh-CN"}>`. `go test ./webserver/apidoc` fails when the committed output is stale.

## Sponsor

If this project helps you, you are welcome to buy me a coffee ☕

- [Afdian](https://afdian.com/a/codeskyblue)

## Development

See [DEVELOP.md](DEVELOP.md) for building, debugging, packaging, signing and release (in Chinese).

## Thanks

- [iphone-control](https://github.com/Derrors/iphone-control)
- [go-ios](https://github.com/danielpaulus/go-ios)
- [pymobiledevice3](https://github.com/doronz88/pymobiledevice3)

## LICENSE

This project is licensed under the [MITNC-1.0 License](LICENSE).
