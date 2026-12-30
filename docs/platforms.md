# 平台与设备接入

本文介绍各平台的设备辅助程序、华为 CPH 云手机、iOS 模拟器和 vphone 虚拟 iPhone 的接入方式。

## 设备辅助程序

`adb`、`hdc` 两个辅助程序在桌面端随安装包附带（macOS 放在 app 的
`Contents/MacOS/`，Windows 放在 `tools/` 目录），不需要额外下载；macOS 的 `hdc`
会合并成 universal 二进制。

服务端（`uiautodev-server` 与 npm 包）不内嵌这些程序，首次用到对应平台的功能时会从
`https://dl.uiauto.dev/binaries/<helper>/<version>/<helper>-<platform>.zip` 按需下载、解压并缓存：

| 辅助程序 | 平台归档 |
|------|------|
| adb | `adb/36.0.2/adb-darwin.zip`、`adb/36.0.2/adb-windows-amd64.zip` |
| hdc | `hdc/3.1.0b/hdc-darwin-arm64.zip`、`hdc/3.1.0b/hdc-darwin-amd64.zip`、`hdc/3.1.0b/hdc-windows-amd64.zip` |

缓存目录为 `~/Library/Application Support/uiautodev/<helper>/<版本>/`（Windows 为
`%LOCALAPPDATA%\uiautodev\<helper>\<版本>`），版本号用于在归档更新后自动换新，解析成功后
旧版本的缓存目录会被清理。如果系统 PATH 里已经有对应程序，会优先使用 PATH 里的版本；
Linux 服务端暂不托管 adb，需要自行安装。

每个归档的 sha256 固定写在代码里（`webserver/device/android/adb_binary.go` 的
`adbArchiveSHA256`、`webserver/device/harmony/hdc_binary.go` 的 `hdcArchiveSHA256`），
校验不通过不会解压或执行；解压后的单文件和总大小都有上限，避免
恶意或损坏的归档写满磁盘。下载超时为 2 分钟，失败后回退到 PATH 并在 5 分钟后自动重试，
不需要重启服务。

## 华为 CPH 云手机

通过 `adb connect <host>:<port>` 接入的华为 CPH 云手机会以 `a-<host:port>` 出现在设备列表，
`device_type` 为 `cloudphone`。服务端按设备属性识别它们：
`ro.com.cph.cloud_app_engine` 为 `1`，或 `phone_type` 为 `cloudphone`；属性读不到时设备
显示为「Android」而不是「真机」，避免误判。

这些镜像上的系统语言只能通过 `am update-config --locale <tag>` 切换，写 `system_locales`
等 locale 属性不会生效；只有缺少该命令的旧镜像才回退到属性写入。模拟定位通过向
`/data/gps/fifo` 写入 `longitude=...:latitude=...` 生效（只写 GPS 字段，海拔可选，坐标系为
WGS84；基站和 WiFi BSSID 字段由设备自行处理），没有清除模拟定位的命令，
清除请求返回 unsupported。语言之外的国家和时区仍只支持 Android 模拟器，接口返回 unsupported。
其余能力（截图、点击、应用管理、打开链接）与其它网络 Android 设备一致。

网络 Android 设备默认列出，需要隐藏时传 `-hide-remote`（服务端配置项 `HideRemote`）；旧版
`-allow-remote` 已废弃，仅作为无副作用的兼容别名保留。

## iOS 模拟器

macOS 上已经启动（Booted）的 iOS 模拟器会和真机一样出现在设备列表里，设备 ID 仍是
`i-<UDID>`。模拟器通过
[devicekit-ios](https://github.com/mobile-next/devicekit-ios) 的预编译 XCUITest runner
交互，不需要 WebDriverAgent，也不需要自己用 Xcode 编译或签名。

- 先用 Device Hub 或 `xcrun simctl boot <UDID>` 启动模拟器；只列出已启动的模拟器。
- 模拟器的 `product_type` 和 `model` 由 `simctl` 的稳定 `deviceTypeIdentifier` 解析得到，与用户在设备上自定义的名称无关。
- 首次操作某个模拟器时会从 GitHub Releases 下载固定版本的 runner（约 10 MB，FSL-1.1
  许可，运行时下载、不随安装包分发），安装并启动后缓存到
  `~/Library/Application Support/uiautodev/devicekit-ios/sim/`。下载优先走
  [gh-proxy.com](https://gh-proxy.com/) 镜像，失败时依次尝试其它公共镜像，最后才直连
  GitHub；下载后会按架构校验固定版本的大小和 SHA-256，不一致就丢弃并换下一个来源。
  后台 WDA watcher 不会自动为模拟器下载 runner，只有实际交互时才会触发。离线时只能
  列出模拟器，无法操作。
- 多个模拟器同时运行时，会从 `8100` 开始按 UDID 顺序自动分配端口，并在进程内保持不变。
  也可以在设备设置里为该设备填写 WDA 端口来覆盖自动分配；模拟器用同一个端口同时提供
  JSON-RPC 和 MJPEG，设置里的 MJPEG 端口对模拟器不生效。
- 真机 iOS 27 及以上会自动使用系统原生控制服务（`remoteAXService`、CoreDevice HID /
  AppService / 剪贴板 / 定位），无需安装或签名 WebDriverAgent，但需要在设备上开启
  Developer Mode。当 RSD 里缺少 `coredevice.appservice` 等开发服务（即还没装
  Developer Disk Image）而设备又暴露了 `cryptexd` 远端服务时，会自动下载固定的
  `ddi-27C47` Cryptex1 DDI 并缓存到 XDG 数据目录（`$XDG_DATA_HOME/uiautodev/ios-ddi/`，
  Windows 为 `%LOCALAPPDATA%\uiautodev\ios-ddi\`）：下载优先走公共镜像、超时回退直连
  GitHub；BuildManifest.plist 按内置 SHA-256 校验，其余四个负载文件按 manifest 声明的
  SHA-384 校验；并发请求只会触发一次下载与安装。资产经 Apple TSS 签发 Cryptex1 票据后由设备
  的 `cryptexd` 安装，重启后仍然有效（cryptex 持久化，无需重复安装）。安装失败（例如
  Developer Mode 未开或无法访问 gs.apple.com）会直接报错，不会回退到 WDA。这类设备也不提供
  `/connect` 的 WDA 转发端点。真机模拟定位不依赖 WebDriverAgent：iOS 27+ 走原生控制定位，
  iOS 17–26 走 RSD 隧道上的 go-ios instruments 会话（按 UDID 缓存并串行访问，连接失效时
  自动重建并重试一次），iOS 16 及以下走 lockdown simulatelocation（版本未知时会重试查询并先探测
  RSD 再回退）；真机定位只支持经纬度，传入 altitude 会返回 400 不支持错误，清除失败会返回错误，
  下一次请求会重新建立连接并重试。除模拟定位外，
  真机 iOS 26 及更早版本（以及无法识别系统版本时）的其它自动化仍然使用 WebDriverAgent：
  隧道、应用列表与安装卸载、启动 WDA、截图和 MJPEG 都通过 go-ios 库在进程内完成，
  不再依赖外部 `ios` 辅助程序；模拟器不影响原有真机流程。这类真机的实时画面走
  CoreDevice 屏幕流（HEVC RTP）：浏览器支持 WebCodecs HEVC 时直接解码原始流，不依赖
  `ffmpeg` 等外部程序；不支持时回退到服务端截图流；屏幕流不可用时也会自动回退到截图
  轮询。
- iOS 工具栏的「最近任务」键在全部 iOS 后端（iOS 27 原生控制 / 模拟器 / vphone / 旧真机 WDA）
  通过连按两次 Home（间隔约 150ms）打开应用切换器；「电源」键仅在 iOS 27 真机、模拟器和
  vphone 上启用，旧真机保持禁用。

## vphone 虚拟 iPhone

[vphone-cli](https://github.com/Lakr233/vphone-cli) 在 Apple Silicon Mac 上通过
Virtualization.framework 运行虚拟 iPhone。uiautodev 通过 Launchpad 安装的 `vphone-cli`
读取机器列表（默认在 `~/.vphone/machines`）并探测每台机器控制 socket 的应答，因此运行中的
机器不需要接入系统 usbmuxd，也会以 `i-<UDID>` 出现在设备列表（`platform` 为 `ios`，
`device_type` 为 `vphone`，`props.vphone` 为 `true`，附带机器名、硬件标识 `product_type`
（如 `iPhone14,2`）、对应的 `model` 机型名和 iOS 版本）。操作不走 WebDriverAgent，而是
基于同一份机器列表，再走每台机器自带的控制 socket `~/.vphone/machines/<name>/vphone.sock`
（vphoned）：支持
点击、滑动、按键、输入文本、截图与实时画面、剪贴板文本、应用列表 / 启动 / 停止 / 安装 IPA、打开链接
以及无障碍 UI 树。

- 先从 vphone-launchpad 启动机器；uiautodev 只连接已经在运行的机器，默认不会启动或停止 VM
  （仅当显式设置 `VPHONE_API_AUTO_RESTART=1` 且机器未监听宿主 API 时会重启它）。
- 点击、滑动、按键走宿主侧 HID（machine socket 的 `tap` / `swipe` / `key`），不依赖客户机
  无障碍服务；文本输入走键盘事件。
- 实时画面优先使用宿主侧 H.264 视频流：uiautodev 会为每台机器在配置目录的
  `vphone-api.json` 里持久化分配一个独立的本地回环端口（从 `41873` 起找空闲端口），只监听
  `127.0.0.1`，并使用固定的本地 token `uiautodev-vphone-api`。如果检测到正在运行的机器没有带 `--api-listen`（连接被拒绝），默认不会自动重启，而是回退到客户机截图流；只有设置
  `VPHONE_API_AUTO_RESTART=1` 时才用 `vphone-cli` 重启这台机器（带
  `--api-listen 127.0.0.1:<port>` 和对应 token）再切换 H264。带 API 启动失败时会用原始启动
  参数回滚，避免机器停在 stopped。重启会中断这台 VM 当前的运行状态并丢弃自定义启动参数；
  浏览器不支持 WebCodecs 或重启失败时回退到客户机截图流。显式设置 `VPHONE_API_URL` 和
  `VPHONE_API_TOKEN` 可以覆盖自动管理，适用于只需要接一台已经手动带 `--api-listen` 启动的
  机器（此时不会自动重启）。
- 打开实时画面时会通过 vphoned 的 `display.auto_lock.set` 临时把客户机的自动锁定设为「永不」，
  避免空闲锁屏/息屏；原值会被记住，并在这台设备最后一个实时画面关闭后恢复。旧版 vphoned
  不支持该接口时保留每 30 秒检查一次屏幕状态的兜底唤醒。
  打开设备页、截图、取 UI 树或执行点击 / 滑动 / 按键 / 输入时仍会调用 `screen.unlock`
  唤醒并解锁当前处于锁屏页的机器。
- UI 树依赖 vphoned 校验前台应用，在主屏幕（SpringBoard）上无法取树，需要先在设备上打开
  一个应用；实时画面、点击等操作不受影响。
- 机器库默认在 `~/.vphone/machines`，可用 `VPHONE_LIBRARY_ROOT` 覆盖；`vphone-cli` 取
  `/Library/Application Support/vphone-launchpad/Bundles/<version>/VPhone.bundle/Contents/MacOS/`
  下的最新版本。
