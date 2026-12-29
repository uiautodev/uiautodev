<p align="center">
    <picture>
      <img alt="uiautodev" title="uiautodev" src="build/appicon.png" width="200">
    </picture>
</p>

[![Download](https://img.shields.io/badge/download-get.uiauto.dev-brightgreen.svg)](https://get.uiauto.dev)
[![Release](https://img.shields.io/github/v/release/uiautodev/uiautodev)](https://github.com/uiautodev/uiautodev/releases)
[![License](https://img.shields.io/badge/license-MITNC--1.0-blue.svg)](LICENSE)
[![npm](https://img.shields.io/npm/v/uiautodev.svg)](https://www.npmjs.com/package/uiautodev)
[![English](https://img.shields.io/badge/lang-English-9cf.svg)](README.en.md)

[中文](README.md) | [English](README.en.md)

uiautodev 是一个用电脑控制 Android、iOS、鸿蒙（HarmonyOS）手机的桌面应用与 Web 服务端，支持**批量控制**多台设备，也可以通过 MCP Server 交给 AI 与自动化客户端操作。

---

**[Overview](#overview)** · **[Features](#features)** · **[Supported platforms](#supported-platforms)** · **[Quickstart](#quickstart)** · **[Web UI](#web-ui)** · **[Documentation](#documentation)**<br>
**[Download](#download)** · **[Support](#support)** · **[Contributing](#contributing)** · **[Credits](#credits)**

---

## Overview

`uiautodev` 有两种使用形态：

- **桌面端**（macOS / Windows）：直接查看并控制连接在本机的设备，开箱即用。
- **服务端**（`uiautodev-server` 或 `npx uiautodev run`）：部署在任意机器上，用浏览器访问；支持多用户设备占用、集群聚合和 iframe 嵌入。

无论是真机、模拟器还是云手机，你都可以在电脑上实时看到设备画面，并进行点击、滑动、输入、应用管理、UI 层级树查询等操作。

![Android、iOS、鸿蒙三端演示](docs/assets/uiautodev-demo.gif)

![uiautodev 架构](docs/assets/uiautodev-architecture.png)

## Features

- 实时查看并操作 Android / iOS / HarmonyOS 手机屏幕，支持多设备群控
- 设备画面可通过 iframe 嵌入其它页面，支持只读（`readonly`）和控制（`control`）两种模式
- UI 层级树、XPath 查询、应用管理与安装包上传安装（也可直接拖到手机画面安装）
- 设备剪贴板、系统语言设置（Android 模拟器 / 华为 CPH 云手机 / iOS 模拟器）、模拟定位（Android 模拟器 / iOS 模拟器 / iPhone / vphone / MYT 云机）、在设备上打开链接（Android / iOS 模拟器 / vphone / MYT 云机）
- 在「常用」中获取调试连接地址：Android / MYT 为 `adb connect`，iOS 为 WDA / devicekit 地址，复制到本机终端即可连接
- 模拟器管理：在 `/emulators` 页列表、创建、启动、停止、重置、删除 Android AVD、iOS 模拟器与 vphone 虚拟机，工具路径在设置页自动检测；支持动态/可配置容量上限与集群 Slave 操作
- MCP Server：让 AI / 自动化客户端直接操作设备，复用 API Token 与设备占用规则
- 插件扩展，以及可直接在浏览器使用的 Web 服务端
- 集群聚合、多用户设备占用、中英文界面与暗黑模式
- 打包为单个二进制文件（Go），同时提供桌面端安装包与 npm 启动方式

## Supported platforms

- **Android**：真机、模拟器与 MYT 云手机
- **iOS**：真机、iOS 模拟器与 vphone 虚拟 iPhone
- **HarmonyOS**：真机（hdc）
- **演示设备**：无需真实设备即可体验

各平台的辅助程序、iOS 模拟器与 vphone 虚拟 iPhone 的接入方式见 [docs/platforms.md](docs/platforms.md)。

## Quickstart

桌面端从 [https://get.uiauto.dev](https://get.uiauto.dev) 下载安装（macOS / Windows），打开后即可在设备列表中看到已连接的手机。

服务端可以直接用 npm 启动：

```sh
npx uiautodev run -open
```

也可以下载对应平台的 `uiautodev-server` 二进制：

```sh
uiautodev-server -open
```

完整的命令行参数、设备访问名单与嵌入方式见 [docs/server.md](docs/server.md)。

## Web UI

![设备列表](images/app-devices.jpg)

![设备控制页](images/app-control.jpg)

## Documentation

- [平台与设备接入](docs/platforms.md)：设备辅助程序、iOS 模拟器、vphone 虚拟 iPhone
- [服务端使用](docs/server.md)：命令行参数、设备访问名单、嵌入设备画面、API Token 与 MCP 认证
- [集群模式](docs/cluster.md)：Master / Slave、直连与级联
- [访问控制与设备占用](docs/access-and-presence.md)：多用户身份、设备占用、抢占与观察者
- [API 参考](docs/api.md)：接口清单；运行时打开 `/docs` 查看内置 API 文档，`GET /openapi.json` 获取 OpenAPI 3.1 文档
- [插件开发](plugin.md) 与 [插件市场 API](plugin-market-api.md)
- [开发文档](DEVELOP.md)：构建、调试、打包与发布
- [仓库结构](DEVELOP.md#仓库结构)：目录说明、npm 与桌面端发布流程

## Download

- 桌面端与各平台服务端二进制：[https://get.uiauto.dev](https://get.uiauto.dev)
- GitHub Releases：[https://github.com/uiautodev/uiautodev/releases](https://github.com/uiautodev/uiautodev/releases)
- npm：

```sh
npx uiautodev run -open
```

- 源码：

```sh
git clone https://github.com/uiautodev/uiautodev
```

## Support

遇到问题或有功能建议，请在 [GitHub Issues](https://github.com/uiautodev/uiautodev/issues) 反馈。

如果这个项目对你有帮助，欢迎请我喝杯咖啡 ☕

- [爱发电](https://afdian.com/a/codeskyblue)
- 微信赞赏码：

<img src="docs/assets/wechat-reward.jpg" width="220" alt="微信赞赏码">

## Contributing

欢迎提交 Issue 和 Pull Request。参与开发前请阅读 [DEVELOP.md](DEVELOP.md)，并确保修改后的 Go 单测与前端检查（`bun run --cwd frontend check`）通过。

## Credits

- [iphone-control](https://github.com/Derrors/iphone-control)
- [go-ios](https://github.com/danielpaulus/go-ios)
- [pymobiledevice3](https://github.com/doronz88/pymobiledevice3)

## License

本项目采用 [MITNC-1.0 License](LICENSE)。
