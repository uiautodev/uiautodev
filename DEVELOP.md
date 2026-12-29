# 开发

面向二次开发、构建与发布的说明。使用方式见 [README.md](README.md)。

API: https://uiautodev.apifox.cn/

服务端内置的 API 文档页在 `/docs`，由 Echo 路由注册和 handler 注释生成，左侧目录树同时列出
目录下的接口，右侧按 OpenAPI 3.1 schema 渲染参数、请求体、响应字段和示例。标准 OpenAPI 文档在
`GET /openapi.json`。
面向 coding agent 的接口清单是同一次生成的 [docs/api.md](docs/api.md)；改动路由或注释后执行
`go generate ./webserver`，`go test ./webserver/apidoc` 会检查生成结果是否已提交。

生成器解析 `webserver`、`webserver/cluster`、`webserver/device` 中直接注册在 `e` 或
`e.Group(...)` 上的路由，路径必须是字面量或同包常量。通过循环、包装函数或动态路径注册的
路由不会被发现，覆盖测试会失败并提示检查注册方式。

## 仓库结构

| 目录 | 说明 |
|------|------|
| 根目录 | 桌面端与服务端源码：`desktop/`（桌面端入口）、`webserver/`、`cmd/`、`internal/`、`frontend/`、`build/` |
| `npm/` | `uiautodev` npm 包：下载并启动对应平台的服务端二进制，即 `npx uiautodev run` |
| `images/` | 文档图片 |
| `docs/` | 文档资源、更新说明与设计文档 |

桌面端与服务端推送 `x.y.z` tag 后由 `.github/workflows/release.yml` 构建发布；npm 包版本独立维护（不跟随应用 tag），由 `.github/workflows/npm-release.yml` 在 `npm/` 变更时升版本并触发 `.github/workflows/npm-publish.yml` 发布。

```sh
# 新克隆项目后直接跑即可：make dev 会先补齐 Go 模块、前端依赖、
# 生成的 version.go / plugin.schema.json 以及 wails bindings（可重复执行）
make dev
```

只想安装依赖、不启动服务时用 `make setup`（内部就是 `make prepare`）。
bindings 生成优先用已安装的 `wails3`，没有时用 `go run` 按 `go.mod` 里锁定的版本临时执行；
想常驻一份 CLI 可以 `go install github.com/wailsapp/wails/v3/cmd/wails3@v3.0.0`。

浏览器访问 http://localhost:5173 （后端 33299，改动 Go 代码后自动重启；可用 `DEV_BACKEND_PORT` / `DEV_FRONTEND_PORT` 覆盖端口）。
`make dev` 启动时会把前端构建一份快照嵌入后端，因此直接访问 http://localhost:33299 也能打开界面，
方便把 `/device/s-<session_id>` 这类会话链接发给别人；改完前端代码后重启 `make dev` 更新快照（日常热更新仍用 5173）。

### 桌面端

调试桌面端直接运行 `make desktop`（Wails dev 模式：前端热更新、改动 Go 代码自动重启，
自带 `devtools,private_mac_apis` 标签，可打开开发者工具；与 `make dev` 的独立服务端互不影响）。

桌面端（Wails）与单独部署的 server 共用同一套后端，但有几点差异：

- 桌面端是单用户客户端，**不使用设备占用（presence）**：`Audience=desktop` 时后端强制关闭占用，
  设置页也不显示占用相关选项，避免 webview 页面、插件 iframe 和 websocket 因 cookie 会话不同而互相判成只读。
- 本机通过网络连接的 Android 设备（`adb connect ip:port`）默认列出，桌面端与 standalone server
  一致；需要隐藏时传 `-hide-remote`（服务端配置项为 `HideRemote`）。旧的 `-allow-remote` 仅保留为
  已废弃的无副作用别名，兼容已有启动脚本。
- 进程 audience 只在入口调用 `SetAudience`（`desktop/app.go`、`cmd/uiautodev-server/main.go`）；
  `CreateEchoServerWithConfig` 不再改写它，测试用 `useAudience` 设置并在结束后恢复，避免用例互相污染。
- 菜单「视图 → 开发者工具」（macOS `⌥⌘I`）只在带 `devtools` 标签的构建里出现；
  macOS 还需要 `private_mac_apis`，否则 Wails 打开 WebKit 检查器的调用是空操作。
  另外窗口就绪时要补设 `developerExtrasEnabled`（`desktop/devtools_inspector_darwin.go`），
  只靠 Wails 的 `inspectable` 在较新的 macOS 上仍然打不开。
  正式包已经带上这两个标签（`EXTRA_TAGS=devtools,private_mac_apis`），本地调试同理：

```sh
wails3 build -tags devtools,private_mac_apis APP_NAME=uiautodev-desktop
```

CI 的 `desktop-macos` job（`.github/workflows/ci.yml`）会用同样的
`production,devtools,private_mac_apis` 组合编译并 vet `./desktop`，
所以 `devtools_inspector_darwin.go` 的编译问题在 PR 阶段就能发现，不用等发版。

以下需要安装的二进制：

- rclone（可选，仅作为 S3 凭据来源）: https://rclone.org/downloads/
- golangci-lint: `brew install golangci-lint`

## 国内镜像

```sh
# set proxy
git config --global http.https://github.com.proxy http://127.0.0.1:10808

go env -w GOPROXY=https://goproxy.cn,direct
```

## 编译发布

打包由 GitHub Actions 完成：推送一个 `x.y.z` 的 tag 会触发 `.github/workflows/release.yml`，
并行构建 macOS（含签名与公证）、Windows 桌面端与各平台 server 二进制，最后把产物和
`release.json` 挂到对应的 GitHub Release。

```sh
./release.sh
```

脚本会算出推荐版本号、打 tag 并 push，然后等待 Actions 完成；结束时可选是否把产物同步到 R2。

发布前需要在仓库 Settings → Secrets and variables → Actions 里配置：

| Secret | 说明 |
| --- | --- |
| `MACOS_CERTIFICATE` | Developer ID Application 证书 `.p12` 的 base64（`base64 -i cert.p12 \| pbcopy`） |
| `MACOS_CERTIFICATE_PASSWORD` | `.p12` 密码 |
| `CODESIGN_IDENTITY` | 例如 `Developer ID Application: Shengxiang Sun (74Z4C6R8NT)` |
| `APPLE_API_KEY` | App Store Connect API Key `.p8` 的 base64（`base64 -i AuthKey_XXX.p8 \| pbcopy`） |
| `APPLE_API_KEY_ID` | Key ID，例如 `R43ZT2CVS2` |
| `APPLE_API_ISSUER` | Issuer ID（UUID，在 App Store Connect → 用户和访问 → 集成 里查看） |
| `R2_ACCESS_KEY_ID` | S3 兼容存储的 Access Key ID（Cloudflare R2，和 rclone 的 `r2` remote 一致） |
| `R2_SECRET_ACCESS_KEY` | S3 兼容存储的 Secret Access Key |
| `R2_ENDPOINT` | S3 endpoint，`https://<account-id>.r2.cloudflarestorage.com` |

公证也支持用 `APPLE_ID` + `APPLE_APP_PASSWORD` + `APPLE_TEAM_ID`（App 专用密码）代替 API Key，二选一即可。

发布 workflow 会自动把产物上传到 S3 兼容存储（bucket `uiautodev`，`<version>/` + `updates/latest.json`）并刷新下载缓存，
所以确认更新只需要跑 `./release.sh`。需要手动重推时：

```sh
gh release download <version> -D dist --clobber
./upload.sh
curl -X POST https://get.uiauto.dev/api/cache/refresh
```

如果公证凭据还没配好、只想验证构建链路，可以设置仓库变量 `SKIP_NOTARIZATION=1`：此时 macOS 只签名不公证，
且 `Publish release` job 会被跳过（不产生 GitHub Release）。配好 `APPLE_*` secrets 后删掉这个变量即可恢复正常发布。

本机仍然可以全量打包（不依赖 Actions）：`./build.sh`，需要本机安装
[wails3](https://golang.google.cn/)（版本与 `go.mod` 中的 wails v3 一致）、bun、`dmgbuild>=1.6.7`。
上传产物由 `cmd/release upload` 完成（AWS SDK，S3 兼容）：`./upload.sh` 上传，凭据优先读
`S3_*` / `R2_*` 环境变量，没有时从 `~/.config/rclone/rclone.conf` 的 `r2` remote 读取，所以本机不需要装 rclone。
构建所需的 `binaries/` 用 `scripts/download-binaries.sh all` 拉取（本地构建会自动调用，CI 同样使用该脚本），
从 `https://dl.uiauto.dev/binaries` 下载，不接触存储凭据。脚本会在 `binaries/<target>/.stamp` 里记录
缓存格式版本、adb/hdc 的版本号和每个文件的 sha256，版本与内容都没变时直接复用、不重复下载；
解压先落到 `binaries/` 下的临时目录再整体 `mv` 就位，`.stamp` 也先写临时文件再 `mv`，并用
`binaries/.lock` 串行化并发构建；命中缓存时 darwin 会补回被复制或恢复丢失的可执行位。改动下载/解压
逻辑（新增辅助程序、换归档布局等）时要同步递增脚本里的 `CACHE_VERSION`，让旧缓存整体失效。需要强制
重新拉取时加 `--force`（或 `FORCE_BINARIES=1`），本地打包想完全跳过这一步可以
`SKIP_BINARIES=1 ./build.sh`（会先检查 `binaries/darwin`、`binaries/windows` 是否存在）。

`r2:uiautodev/binaries/` 按辅助程序和版本分目录，每个平台一个压缩包，供桌面端打包和服务端按需下载：

| 辅助程序 | 归档 |
|------|------|
| adb | `adb/36.0.2/adb-darwin.zip`、`adb/36.0.2/adb-windows-amd64.zip` |
| hdc | `hdc/3.1.0b/hdc-darwin-arm64.zip`、`hdc/3.1.0b/hdc-darwin-amd64.zip`、`hdc/3.1.0b/hdc-windows-amd64.zip` |

`scripts/download-binaries.sh` 会拉取并解压这些归档（macOS 目标会把两个架构的 hdc
用 lipo 合并成 universal）。更新归档时上传到**新的**版本目录，并同步修改
`webserver/device/android/adb_binary.go` 与 `webserver/device/harmony/hdc_binary.go` 里的
`adbRemoteVersion` / `hdcRemoteVersion` 与对应的 `adbArchiveSHA256` / `hdcArchiveSHA256`
（用 `shasum -a 256` 计算），否则已安装的客户端会因为校验失败而拒绝
使用新归档。已经发布的版本目录不要覆盖：sha256 是写死在代码里的。

服务端下载单次超时 2 分钟，失败后按 `helperRetryInterval`（5 分钟）重试，不会把一次
失败固化到进程结束；成功解析后会清理同一辅助程序下的旧版本缓存目录。

对于 Apple Silicon ARM Mac

```sh
softwareupdate --install-rosetta --agree-to-license
```

## DMG 安装界面

DMG 的背景图源文件是 `build/dmg/background.html`（720×440 逻辑像素），
导出的 `background.png` / `background@2x.png` 会在打包时自动合成为 HiDPI 背景。
改完 HTML 后重新生成（需要本机装有 Google Chrome）：

```sh
./build/dmg/make-background.sh
```

窗口大小、图标位置在 `dmg_settings.py` 里调整。

macOS 26.2 起，旧版 dmgbuild 生成的 DMG 背景图不会显示，需要 1.6.7 及以上：

```sh
pip install -U "dmgbuild>=1.6.7"
```

## Code Sign

Mac 的签名与公证由 `scripts/macos-sign.sh` 完成，`build.sh` 打包 DMG 时会自动调用。

正式分发需要钥匙串里有 `Developer ID Application` 证书，并配置公证凭据。
脚本默认使用 `Developer ID Application: Shengxiang Sun (74Z4C6R8NT)` 和
`uiautodev-notary` 这个公证 profile，无需每次设置环境变量；换机器或换账号时再覆盖：

```sh
# 首次配置公证凭据（会安全提示输入 App 专用密码）
xcrun notarytool store-credentials uiautodev-notary \
  --apple-id "you@example.com" --team-id "TEAMID"

# 可选：覆盖默认配置
export CODESIGN_IDENTITY="Developer ID Application: Foo (TEAMID)"
export NOTARY_PROFILE=my-profile
# 或者直接用环境变量提供公证凭据
export APPLE_ID=you@example.com APPLE_APP_PASSWORD=xxx APPLE_TEAM_ID=TEAMID
```

手动签名/公证：

```sh
./scripts/macos-sign.sh sign "build/bin/Uiautodev Desktop.app"
./scripts/macos-sign.sh notarize "dist/UiautodevDesktop-mac-<version>.dmg"
```

没有证书时会退化为 ad-hoc 签名：能修复因为内置 adb/hdc 被改动导致的“包已损坏”，
但下载后仍会被 Gatekeeper 拦截，需要公证才能彻底解决。临时绕过可执行：

```sh
xattr -dr com.apple.quarantine "/Applications/Uiautodev Desktop.app"
```

## Android UI 树抓取

`GET /api/v1/devices/:id/uitree` 的 `backend` 参数：

- 省略：先走 `a11y`（常驻无障碍 helper，主屏所有窗口，通常几百毫秒），失败后依次回退 uiautomator（Android 12+ 的 `--windows` 多窗口 dump）、yadb、uiautomator2。
- `a11y`：使用 `app_process` 常驻的 `UiAutomation` helper，一次连接反复 dump；超时、进程退出或启动失败时回退 uiautomator，再回退 yadb。
- `uiautomator`：优先 `uiautomator dump --windows`（Android 12+），Android 11 及以下回退普通 dump。
- `yadb`：只走 yadb 的快速单窗口布局 dump（失败再回退 uiautomator）。

`a11y` helper 的源码在 `webserver/device/android/static/a11y-helper/`，编译产物
`a11y-helper.jar` 由 Go 端嵌入并推送到 `/data/local/tmp`，在带版本号的抽象
socket（如 `uiautodev_a11y_2`）上提供服务。helper 连接后会把
`FLAG_RETRIEVE_INTERACTIVE_WINDOWS` 写入 service info，`getWindows()` 才能返回
全部窗口。首次请求发现 helper 未运行时只在后台启动并立即回退，不阻塞当前请求；
启动失败或 3 秒内未就绪会退避 30 秒，helper 输出写到
`/data/local/tmp/uiautodev-a11y.log` 便于排查。

`--windows` 的 `displays/display/window/hierarchy` 结构由 `ParseUIXML` 解析：按 display 0 过滤，并把各窗口节点按文档顺序合并到同一个 `<hierarchy>` 根，已有 XPath 不用改。`a11y` helper 直接输出合并后的 `<hierarchy>`，窗口节点额外带 `window-id`、`window-type`、`window-layer`、`visible-to-user` 等属性。

## 模拟器管理

- 代码位置：`webserver/emulator/`（`android.go` / `android_tools.go` 管理 AVD，`ios.go` 通过 `simctl` 管理 iOS 模拟器，`vphone.go` 管理 vphone 虚拟机，`manager.go` 负责列表、创建排队与容量，`process.go` 跟踪本进程启动的模拟器进程，`disk_*.go` / `host_*.go` 按平台隔离系统调用），HTTP 路由与鉴权在 `webserver/emulator.go` 与 `webserver/server.go`，前端在 `frontend/src/routes/emulators/`、`frontend/src/lib/components/emulators/` 和设置页 `EmulatorSettings.svelte`。
- 配置：`config.json` 的 `emulator` 段保存工具路径（`android_sdk`、`android_emulator`、`android_avdmanager`、`android_system_image`、`ios_simctl`、`vphone_cli`、`vphone_library_root`、`vphone_launchpad_cli`，留空自动检测）和容量覆盖 `max_emulators`（`android` / `ios` / `vphone`，留空或负数动态计算，`0` 禁止创建）。
- 接口与鉴权：`GET /api/v1/emulators`、`POST /api/v1/emulators`、启动/停止/重置/删除使用 `emulatorAuthMiddleware`（管理会话、管理员 API Token 或集群隧道）；`GET /api/v1/emulator/config` 同上，`PUT /api/v1/emulator/config` 只使用 `managementAuthMiddleware`，避免 API Token 改写可执行文件路径。`android_ready` 表示 emulator 可执行文件可用（启动已有 AVD），`android_create_ready` 表示 avdmanager 可用（只影响创建）。
- 安全约束：创建 AVD 不加 `--force`，同名检查与创建持有同一把 AVD 操作锁，已有 AVD 错误映射为 409；`system_image` 必须是已安装镜像、`device` 必须来自 `avdmanager list device`；启动失败时保留日志并返回日志尾部。iOS 只列出 iOS 产品线机型，未知 device/runtime 返回 400。磁盘余量查询按平台拆分（`disk_unix.go` / `disk_windows.go` / `disk_other.go`），Windows 可交叉编译。
- 测试：`webserver/emulator/*_test.go` 覆盖路径解析、AVD 工具环境、创建/启停删/重置生命周期、创建参数白名单、进程退出日志、iOS 列表过滤与创建默认值、容量计算、vphone；`webserver/emulator_test.go` 覆盖路由鉴权、CRUD/错误码、配置保存和集群转发。改路由或结构体注释后运行 `go generate ./webserver` 重新生成 `docs/api.md` 与 `webserver/apidoc/openapi.gen.json`。前端改动后运行 `bun run --cwd frontend check` 和 `bun run --cwd frontend test`。

## LINKS

- https://tangoadb.dev/scrcpy/
- map-go: https://github.com/mark3labs/mcp-go
- MCP协议描述: https://modelcontextprotocol.io/
- Android中的ADB下载 https://developer.android.com/tools/releases/platform-tools
- yadb: https://github.com/ysbing/YADB

## Alternatives

- 腾讯大佬surunzi开源的aya，功能非常多，尤其是增加了一个Server可获取图标，logcat也支持package过滤，甚至还有鸿蒙版本 https://github.com/liriliri/aya
- 非常全面的版本，比tango的功能还多，但是找不到联系人 https://github.com/PandaTestGrid/panda-web-scrcpy
- 使用jmuxer的简易版本 https://github.com/baixin1228/web-scrcpy/
- 看着挺牛逼，就是编译不了 https://github.com/NetrisTV/ws-scrcpy
