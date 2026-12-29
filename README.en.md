<p align="center">
    <picture>
      <img alt="uiautodev" title="uiautodev" src="build/appicon.png" width="200">
    </picture>
</p>

[![Download](https://img.shields.io/badge/download-get.uiauto.dev-brightgreen.svg)](https://get.uiauto.dev)
[![Release](https://img.shields.io/github/v/release/uiautodev/uiautodev)](https://github.com/uiautodev/uiautodev/releases)
[![License](https://img.shields.io/badge/license-MITNC--1.0-blue.svg)](LICENSE)
[![npm](https://img.shields.io/npm/v/uiautodev.svg)](https://www.npmjs.com/package/uiautodev)
[![中文](https://img.shields.io/badge/lang-%E4%B8%AD%E6%96%87-9cf.svg)](README.md)

[中文](README.md) | [English](README.en.md)

uiautodev is a desktop app and web server for controlling Android, iOS and HarmonyOS phones from your computer, with support for controlling **multiple devices at once** and an MCP server that lets AI and automation clients operate devices directly.

---

**[Overview](#overview)** · **[Features](#features)** · **[Supported platforms](#supported-platforms)** · **[Quickstart](#quickstart)** · **[Web UI](#web-ui)** · **[Documentation](#documentation)**<br>
**[Download](#download)** · **[Support](#support)** · **[Contributing](#contributing)** · **[Credits](#credits)**

---

## Overview

`uiautodev` comes in two forms:

- **Desktop app** (macOS / Windows): view and control devices attached to your computer, ready out of the box.
- **Server** (`uiautodev-server` or `npx uiautodev run`): deploy on any machine and use it from a browser; supports multi-user device presence, cluster aggregation and iframe embeds.

Whether it is a physical device, a simulator or a cloud phone, you can watch the live screen on your computer and tap, swipe, type, manage apps and inspect the UI hierarchy.

![Android, iOS and HarmonyOS demo](docs/assets/uiautodev-demo.gif)

![uiautodev architecture](docs/assets/uiautodev-architecture.png)

## Features

- View and control Android / iOS / HarmonyOS phone screens from your computer, with multi-device group control
- Embed a device screen into another page with an iframe, either read-only (`readonly`) or controllable (`control`)
- UI hierarchy tree, XPath queries, app management with package upload and install (or drop a package onto the phone screen)
- Device clipboard, system language settings (Android emulators / Huawei CPH cloudphones / iOS simulators), simulated location (Android emulators / iOS simulators / iPhones / vphone / MYT cloud phones), and opening URLs (Android / iOS simulators / vphone / MYT cloud phones)
- Get the debug connection address from the common tab: `adb connect` on Android / MYT, a WDA / devicekit address on iOS, ready to paste into your own terminal or debug tool
- Emulator management: list, create, start, stop, reset and delete Android AVDs, iOS simulators and vphone machines on the `/emulators` page, with auto-detected tool paths in the settings tab; supports dynamic or configured capacity limits and cluster slave operations
- MCP server: let AI and automation clients operate devices directly, reusing API token and device presence rules
- Plugin extensibility and a web server you can use from any browser
- Cluster aggregation, multi-user device presence, Chinese/English UI and dark mode
- Packaged as a single binary (Go), with desktop installers and an npm launcher

## Supported platforms

- **Android**: physical devices, emulators and MYT cloud phones
- **iOS**: physical devices, iOS simulators and vphone virtual iPhones
- **HarmonyOS**: physical devices (hdc)
- **Demo device**: explore the UI without any hardware

See [docs/platforms.en.md](docs/platforms.en.md) for helper binaries, iOS simulators and vphone virtual iPhones.

## Quickstart

Download the desktop app from [https://get.uiauto.dev](https://get.uiauto.dev) (macOS / Windows) and open it; connected phones appear in the device list.

Start the server directly with npm:

```sh
npx uiautodev run -open
```

Or download the `uiautodev-server` binary for your platform:

```sh
uiautodev-server -open
```

See [docs/server.en.md](docs/server.en.md) for all command line flags, device access lists and embedding a device view.

## Web UI

![Device list](images/app-devices.jpg)

![Device control page](images/app-control.jpg)

## Documentation

- [Platforms and devices](docs/platforms.en.md): helper binaries, iOS simulators and vphone virtual iPhones
- [Server usage](docs/server.en.md): command line flags, device access lists, embedding a device view, API tokens and MCP authentication
- [Cluster mode](docs/cluster.en.md): Master / Slave, direct mode and cascading
- [Access control and device presence](docs/access-and-presence.md): multi-user identity, device presence, takeover and observers
- [API reference](docs/api.md): endpoint inventory; open `/docs` at runtime for the built-in API docs and `GET /openapi.json` for OpenAPI 3.1
- [Plugin development](plugin.md) and [Plugin market API](plugin-market-api.md)
- [Development](DEVELOP.md): building, debugging, packaging and releasing
- [Repository layout](DEVELOP.md#仓库结构): directory overview, npm and desktop release flow

## Download

- Desktop app and server binaries for every platform: [https://get.uiauto.dev](https://get.uiauto.dev)
- GitHub Releases: [https://github.com/uiautodev/uiautodev/releases](https://github.com/uiautodev/uiautodev/releases)
- npm:

```sh
npx uiautodev run -open
```

- Sources:

```sh
git clone https://github.com/uiautodev/uiautodev
```

## Support

For questions or feature requests, please open an issue at [GitHub Issues](https://github.com/uiautodev/uiautodev/issues).

If this project helps you, you are welcome to buy me a coffee ☕

- [Afdian](https://afdian.com/a/codeskyblue)
- WeChat reward QR code:

<img src="docs/assets/wechat-reward.jpg" width="220" alt="WeChat reward QR code">

## Contributing

Issues and pull requests are welcome. Read [DEVELOP.md](DEVELOP.md) before contributing, and make sure the Go tests and the frontend check (`bun run --cwd frontend check`) pass after your changes.

## Credits

- [iphone-control](https://github.com/Derrors/iphone-control)
- [go-ios](https://github.com/danielpaulus/go-ios)
- [pymobiledevice3](https://github.com/doronz88/pymobiledevice3)

## License

This project is licensed under the [MITNC-1.0 License](LICENSE).
