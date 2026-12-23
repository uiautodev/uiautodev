# uiautodev

[中文](README.md) | [English](README.en.md)

使用电脑方便地控制安卓（Android）、iOS、鸿蒙（HarmonyOS）手机的桌面应用与 Web 服务端，支持**批量控制**多台设备。

主要特性：

- 在电脑上实时查看并操作 Android / iOS / HarmonyOS 手机屏幕，支持多设备群控
- 设备画面可以通过 iframe 嵌入其它页面，支持只读和可控制两种模式
- UI 层级树、XPath 查询、应用管理与安装包上传安装（也可直接拖到手机画面安装）、设备剪贴板、系统语言设置（Android 模拟器 / iOS 模拟器）、模拟定位（Android 模拟器 / iOS 模拟器 / iPhone / vphone / MYT 云机）、在设备上打开链接（Android / iOS 模拟器 / vphone / MYT 云机）
- MCP Server：让 AI / 自动化客户端直接操作设备
- 插件扩展，以及可直接在浏览器使用的 Web 服务端
- 集群聚合、多用户设备占用、中英文界面与暗黑模式

![Android、iOS、鸿蒙三端演示](docs/assets/uiautodev-demo.gif)

## 下载与使用

桌面端（macOS / Windows）以及各平台服务端二进制都可以从 https://get.uiauto.dev 下载。
服务端也可以直接用 `npx uiautodev run` 启动。

## 仓库结构

| 目录 | 说明 |
|------|------|
| 根目录 | 桌面端与服务端源码：`desktop/`（桌面端入口）、`webserver/`、`cmd/`、`internal/`、`frontend/`、`build/` |
| `npm/` | `uiautodev` npm 包：下载并启动对应平台的服务端二进制，即 `npx uiautodev run` |
| `images/` | 文档图片 |
| `docs/` | 文档资源、更新说明与设计文档 |

桌面端与服务端推送 `x.y.z` tag 后由 `.github/workflows/release.yml` 构建发布；npm 包版本独立维护（不跟随应用 tag），由 `.github/workflows/npm-release.yml` 在 `npm/` 变更时升版本并发布。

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

每个归档的 sha256 固定写在代码里（`webserver/device/{adb,hdc}_binary.go` 的
`*ArchiveSHA256`），校验不通过不会解压或执行；解压后的单文件和总大小都有上限，避免
恶意或损坏的归档写满磁盘。下载超时为 2 分钟，失败后回退到 PATH 并在 5 分钟后自动重试，
不需要重启服务。

## iOS 模拟器

macOS 上已经启动（Booted）的 iOS 模拟器会和真机一样出现在设备列表里，设备 ID 仍是
`i-<UDID>`。模拟器通过
[devicekit-ios](https://github.com/mobile-next/devicekit-ios) 的预编译 XCUITest runner
交互，不需要 WebDriverAgent，也不需要自己用 Xcode 编译或签名。

- 先用 Device Hub 或 `xcrun simctl boot <UDID>` 启动模拟器；只列出已启动的模拟器。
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
Virtualization.framework 运行虚拟 iPhone。运行中的机器会作为虚拟 USB 设备出现在 usbmuxd
里，因此同样以 `i-<UDID>` 出现在设备列表（`platform` 为 `ios`，`device_type` 为 `vphone`，
`props.vphone` 为 `true`，附带机器名、机型和 iOS 版本）。操作不走 WebDriverAgent，而是通过 Launchpad 安装的 `vphone-cli` 解析机器，
再走每台机器自带的控制 socket `~/.vphone/machines/<name>/vphone.sock`（vphoned）：支持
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

## uiautodev-server 命令行参数

| 参数 | 默认值 | 说明 |
|------|--------|------|
| `-addr` | `:33299` | HTTP 监听地址（默认监听全部网卡） |
| `-open` | | 服务启动后自动在浏览器中打开首页（当 `-addr` 为 `:port` 形式时会打开 `http://localhost:port/`） |
| `-auth <user:pass>` | | 基础认证账号（可多次指定） |
| `-proxy-log <file>` | | 代理日志路径（留空则不记录） |
| `-config-dir <dir>` | `~/.config/uiautodev` | 配置目录，存放 `config.json` 及默认插件目录 `<config-dir>/plugins`；部署多个 server 时用它隔离各自的状态 |
| `-plugin-dir <dir>` | `<config-dir>/plugins` | 用户插件的安装与加载目录（最高优先级，同名插件覆盖旧版/内置目录） |
| `-tls-addr <addr>` | | HTTPS 监听地址（同时在 `-addr` 上启动 HTTP 跳转） |
| `-tls-cert <file>` | | TLS 证书文件路径（PEM 格式） |
| `-tls-key <file>` | | TLS 私钥文件路径（PEM 格式） |
| `-ngrok` | | 通过 ngrok 将服务公开暴露 |
| `-ngrok-authtoken <token>` | | ngrok authtoken（也可通过 `NGROK_AUTHTOKEN` 环境变量设置） |
| `-master-url <url>` | | 上游 master 的 HTTP(S) 地址，例如 `https://master.example.com`；指定后当前节点会接入为它的从节点，但自身仍是 master，只需填 origin，路径由程序补全 |
| `-token <token>` | | master 生成的从节点 Token；也可用 `UIAUTODEV_CLUSTER_TOKEN` 环境变量 |
| `-name <name>` | 机器 hostname | 从节点在握手中上报的名称（可选）；Master 端「远程节点」中创建或编辑时保存的节点名称优先显示 |
| `-master-insecure` | | 跳过 master 证书校验（master 使用自签名证书时） |
| `-disable-device-listing` | | 禁用设备列表接口（安全加固） |
| `-whitelist-file <file>` | | 设备白名单文件，每行一个设备 ID（`#` 注释、空行忽略）；留空表示不限制 |
| `-blacklist-file <file>` | | 设备黑名单文件，每行一个设备 ID；命中的设备对列表、详情、操作、MCP 和集群聚合都不可见 |
| `-allow-remote` | | 列出本机通过网络连接的 Android 设备（`adb connect ip:port`）；服务端默认隐藏，且本机这些设备的详情、操作和 MCP 同样被拒绝。桌面端默认显示；集群远端设备不受此开关影响，仍受白名单/黑名单约束 |
| `-verbose` | | 开启 debug 日志 |
| `-version` | | 打印版本号并退出 |

```sh
# 启动服务并自动打开浏览器
uiautodev-server -open

# 指定端口
uiautodev-server -addr :8080 -open
```

### 设备访问名单

`-whitelist-file` / `-blacklist-file` 指向纯文本文件，每行一个完整设备 ID（如 `a-SERIAL`、`i-UDID`），
`#` 之后的内容和空行会被忽略。文件在启动时读取一次，修改后需要重启；文件不存在或不可读时
服务会直接退出，避免限制没有生效却无人察觉。

- 白名单为空表示不限制设备；黑名单为空表示没有设备被禁止。
- 精确匹配完整 ID，黑名单优先于白名单。
- 名单同时作用于设备列表、设备详情、操作/截图/屏幕流、`/proxy/devices/...`、MCP 工具和集群快照；
  未授权设备返回 `403`。
- Slave 设置名单后，Master 只能聚合到通过名单的设备。Master 端要过滤远端设备时，使用全局 ID
  `r-<slave>-<local>`。

```text
# whitelist.txt
a-1234567890        # Pixel 8
i-00008101-000A1B2C # iPhone
```

## 集群模式

每个节点默认都是 Master，可聚合多台 Slave 的设备；节点也能作为 Slave 接入上游 Master，支持传统隧道、直连和远程 adb connect。

完整参数、级联、ADB relay 与部署注意事项见 [docs/cluster.md](docs/cluster.md)。

## 多用户与设备占用

多人共用服务器时，可以复用 oauth2-proxy / nginx `auth_request` 等第三方认证提供的身份，显示每台设备的占用者与观察者，并支持抢占、只读观察和空闲自动释放。

- 身份来源：可信反代头 > 内置登录 > 匿名（按浏览器会话区分）
- 匿名浏览器首次打开网页时需要先填写昵称，其他用户会在设备占用里看到这个昵称；未填昵称的匿名调用者不能通过接口占用设备（只能只读观察）
- 点击右上角头像菜单中的「修改头像」可以上传并裁剪自定义头像，图片保存在配置目录的 `avatars/` 下（有数量和总大小上限，过期文件自动清理），其他用户会在设备占用里看到它；移除后恢复代理提供的头像或默认图案。开启 `require_identity` 后匿名请求不能上传或读取头像
- 设备占用按活跃续期，空闲超时后释放；抢占权限支持「禁止抢占」「仅允许管理员抢占」「允许所有人抢占」
- 观察者可以看画面、截图、UI 树，但不能操作设备
- 参数在设置页「访问与占用」中修改，也可以手写 `config.json`
- CI 需要稳定的设备转发地址时（Android 为 adb，iOS 为 WDA/devicekit）：先 `PUT .../presence` 占用（API token 控制占用默认 12 小时租约，可用 `ttl` 覆盖，上限 24 小时；租约期内不因空闲回收），`GET .../connect` 取地址（占用期间不变），按小于 `idle_timeout` 的间隔续期，用完 `DELETE .../presence` 释放；完整脚本见 [CI 中使用设备](docs/access-and-presence.md#ci-中使用设备)

桌面端是单用户客户端，始终关闭设备占用，设置页也不显示占用相关选项；该功能只在单独部署的 server 上生效。完整说明（配置项、权限矩阵、oauth2-proxy 示例）见 [docs/access-and-presence.md](docs/access-and-presence.md)。

## 嵌入设备画面

设备画面可以用 iframe 嵌到其它页面，路由是 `/device/<设备ID>/embed`（设备控制页顶部信息区的嵌入图标也可直接复制 iframe 代码）：

```html
<iframe
  src="https://uiautodev.example.com/device/a-1234567890/embed?mode=readonly"
  style="width: 360px; height: 640px; border: 0">
</iframe>
```

设备 ID 就是设备列表里的完整 ID（`a-` 安卓、`i-` iOS、`h-` 鸿蒙、`d-` 演示设备），
嵌入页只显示设备画面，没有导航栏、页脚、顶部栏和左侧工具栏，画面按 iframe 大小自适应。

| 参数 | 默认值 | 说明 |
|------|--------|------|
| `mode` | `readonly` | `readonly` 只能看画面；`control` 允许直接在 iframe 里操作设备 |

- `mode=readonly` 会为这台设备持有一个只读会话，按心跳续期，页面关闭时释放。
- 只读同样由服务端兜底：即使有人在 iframe 里伪造输入，`scrcpy` / `frames` 的输入事件也会被丢弃。
- 只读嵌入不会出现「请求控制」/「抢占」按钮；需要控制时请在完整设备页操作。
- 设备被他人控制且不允许观察时，嵌入页显示「设备使用中」和当前占用者。
- `presence.allow_observers=false` 时只读嵌入一律不可用（空闲设备也一样），页面提示「只读观察不可用」。

## API Token 与 MCP 认证

Token 代表一个使用者身份，可用于调用 MCP 和其他 API。

- 已登录用户（可信代理或内置登录，不含匿名用户）首次访问时会自动生成个人 Token，保存在 `~/.config/uiautodev/user.json`（可用 `-config-dir` 改变目录）；文件使用带版本号的 `users` 对象格式，便于后续扩展。点击右上角头像可在下拉菜单中复制自己的 Token。
- Web 设置页「Token」中会列出登录用户，支持按名称、ID 或邮箱搜索，调整身份（`admin` / `user` / `observer`）或重置 Token；也可以手动创建具名 API Token，并调整身份、重置或删除。Token 由服务端生成（`ua-` 前缀），列表中可直接复制。
- `observer` 身份是只读的：可以查看画面、截图和 UI 树，但不能控制设备，也不能抢占设备。
- 已登录用户打开 MCP 页面时默认直接使用自己的 Token；匿名用户仍使用设置页的 API Token（需要管理密码）。
- 调用 API 时使用 `Authorization: Bearer <token>`；MCP 客户端还可在 `/mcp/*` 地址后追加 `?token=<token>`（该 query 形式不接受用于其他 API）。
- 抢占权限决定谁能抢占：`none`（禁止抢占）谁都不能抢占；`admin`（仅允许管理员抢占）只有 `admin` token 能抢占；`all`（允许所有人抢占）所有身份（含 `user` token、浏览器登录、可信代理和已填昵称的匿名）都能抢占。被占用时都可以只读观察（若 `allow_observers=true`）。未填昵称的匿名调用者不能占用设备：控制类接口返回 403 `nickname_required`，只能只读观察。
- 未携带 token 时：已配置任意 API token 的 MCP 请求需要登录身份（`-auth` 的 JWT / Basic 或可信代理），否则返回 401（`/mcp/tools` 仍公开）；没有配置任何 token 时，启用 `-auth` 则沿用登录鉴权，否则 API 与 MCP 保持开放。
- 旧版本的 `config.json` 中的 `mcp_token` 会在启动时自动迁移为名为 `MCP` 的管理员 token，并清空旧字段。
- 具名 API Token 以明文保存在 `config.json` 的 `api_tokens` 中，登录用户 Token 保存在 `user.json` 的 `users` 中；删除最后一个管理员 token 后，抢占权限为「仅允许管理员抢占」时将无人可以抢占，「允许所有人抢占」仍允许所有身份抢占。修改后立即生效，无需重启。

MCP 请求使用 token 时身份为 `token:<id>`、显示名为 token 名称，占用、抢占、空闲释放与 Web 端一致；通过 `acquire_device` / `release_device` 申请与释放设备，其余设备工具会自动申请会话。详见 [docs/access-and-presence.md](docs/access-and-presence.md)。

## API 文档

服务端内置了 API 文档页：启动后打开 `/docs`，左侧按路径前缀展开成目录树，目录下逐条列出接口，右侧按 OpenAPI 3.1 schema 展示参数、请求体、响应字段、枚举和示例 JSON。标准 OpenAPI 文档在 `GET /openapi.json`，可直接导入 Postman、Swagger 或 codegen 工具。

面向 coding agent 的纯文本接口清单在 [docs/api.md](docs/api.md)，与页面使用同一份数据。新增或修改接口后先补 handler 注释里的 `Request:` / `Response:`（推荐用 `APIResponse<Type>` 引用真实 Go 类型），需要时补 `Params:` 和 `Response:` 之后的说明；同一状态码还会返回其他媒体类型时，用 `ResponseAlt: <media type> <schema>` 声明（例如 `ResponseAlt: application/xml string`），再执行：

```sh
go generate ./webserver
```

生成器会解析 `webserver`、`webserver/cluster`、`webserver/device` 中直接注册在 `e` 或 `e.Group(...)` 上的 Echo 路由（路径需为字面量或同包常量），并从 Go 结构体生成 schema，更新 `webserver/apidoc/openapi.gen.json` 和 `docs/api.md`；给字段加上 `example:"..."` struct tag 可以指定文档页示例 JSON 的取值（JSON 字面量保留类型，其余按字符串处理），handler 注释里的内联 schema 也可以在 `=` 后写示例值，例如 `Response: APIResponse<{locale: string = "zh-CN"}>`；`go test ./webserver/apidoc` 会校验提交结果是否已过期。

## 打赏支持

如果这个项目对你有帮助，欢迎请我喝杯咖啡 ☕

- [爱发电](https://afdian.com/a/codeskyblue)
- 微信赞赏码：

<img src="docs/assets/wechat-reward.jpg" width="220" alt="微信赞赏码">

## 开发

编译、调试、打包签名与发布流程见 [DEVELOP.md](DEVELOP.md)。

## Thanks

- [iphone-control](https://github.com/Derrors/iphone-control)
- [go-ios](https://github.com/danielpaulus/go-ios)
- [pymobiledevice3](https://github.com/doronz88/pymobiledevice3)

## LICENSE

本项目采用 [MITNC-1.0 License](LICENSE)。
