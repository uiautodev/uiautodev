# 服务端使用

`uiautodev-server` 是独立部署的 Web 服务端，功能与桌面端共用同一套后端，支持以下命令行参数与能力。集群部署见 [cluster.md](cluster.md)，多用户设备占用见 [access-and-presence.md](access-and-presence.md)。

## 命令行参数

| 参数 | 默认值 | 说明 |
|------|--------|------|
| `-addr` | `:33299` | HTTP 监听地址（默认监听全部网卡） |
| `-open` | | 服务启动后自动在浏览器中打开首页（当 `-addr` 为 `:port` 形式时会打开 `http://localhost:port/`） |
| `-auth <user:pass>` | | 基础认证账号（可多次指定） |
| `-cors` | | 允许跨域请求（浏览器从其它域名访问 API 时使用） |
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
| `-hide-remote` | | 隐藏本机通过网络连接的 Android 设备（`adb connect ip:port`）；默认列出，隐藏后本机这些设备的详情、操作和 MCP 同样被拒绝。桌面端始终显示；集群远端设备不受此开关影响，仍受白名单/黑名单约束 |
| `-verbose` | | 开启 debug 日志 |
| `-version` | | 打印版本号并退出 |

> **迁移说明**：网络 Android 设备从本版本起默认列出（旧版本默认隐藏）。旧的 `-allow-remote`
> 参数仍可传入，但已废弃且不再生效；如果希望继续隐藏这些设备，请改用 `-hide-remote`。

```sh
# 启动服务并自动打开浏览器
uiautodev-server -open

# 指定端口
uiautodev-server -addr :8080 -open
```

## 设备访问名单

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

## 模拟器管理

`/emulators` 页按 Android、iOS、vphone 三个标签管理本机模拟器：Android 模拟器（AVD）、iOS 模拟器与 vphone 虚拟机均支持列表、创建、启动、停止、重置、删除，启动后都可直接打开设备控制页。`/api/v1/emulators` 及其生命周期接口需要管理会话、管理员 API Token 或集群隧道身份；`GET /api/v1/emulator/config` 同样支持这些身份，而 `PUT /api/v1/emulator/config` 会修改可执行文件路径，只接受管理会话（不接受 API Token）；桌面端无需密码。

- Android：通过 `emulator -avd <名称> -snapshot clean -read-only -no-window -no-audio -gpu host` 无窗口启动，不污染 AVD 状态；创建 AVD 走 `avdmanager`，Homebrew 安装的 avdmanager 会自动补 `-Dcom.android.sdkmanager.toolsdir=...`。`GET /api/v1/emulators` 返回的 `android_ready` 只表示 emulator 可执行文件存在（用于启动已有 AVD），`android_create_ready` 单独表示 avdmanager 是否可用（只影响创建）；创建时 `system_image` 必须是本机已安装镜像、`device` 必须是 `avdmanager list device` 中的机型，否则返回 400，不会把未校验参数交给命令行。
- 重置（`POST /api/v1/emulators/:id/reset`）：Android 模拟器会停止后重新从 clean 快照启动（未运行时直接从 clean 快照启动）；iOS 模拟器没有快照，改为 `xcrun simctl erase` 清除模拟器数据后重新启动（保留原 UDID，注意会清空模拟器内应用与数据）；vphone 会先销毁现有虚拟机（运行中的先停止），再用相同名称通过 `vphone-launchpad-cli` 重新创建，耗时可能较长。如果本机没有可复用的模板，vphone-cli 要求库所在卷至少有 50 GiB 可用空间；不足时会返回 400，且不会先删除现有虚拟机。
- iOS：仅 macOS，通过 `xcrun simctl` 列出、创建、启动、停止、删除模拟器。
- 工具路径在设置页「模拟器」标签中配置，留空时自动检测（`ANDROID_HOME`、常见安装目录与 PATH），检测到即显示勾号。
- vphone：仅 macOS，通过 `vphone-cli` 列出本机 vphone 虚拟机（ID 为 `v-<UDID>`），支持启动（`vm launch --detach --api-listen`）、停止（`vm stop`）、删除（`vm delete`）、创建（通过 `vphone-launchpad-cli vm create`，可能较慢）、重置（销毁后用同名重新创建）和打开设备页。`vphone-cli`、虚拟机库目录与 `vphone-launchpad-cli` 路径在设置页「模拟器」标签的 vphone 区域配置，留空时自动检测。
- 容量：Android 模拟器、iOS 模拟器和 vphone 分别动态计算（可用内存是硬上限，同时受 CPU、磁盘余量和 GPU 并发上限约束，三者使用不同的资源系数）。`GET /api/v1/emulators` 在 `android.emu`、`ios.sim`、`ios.vphone` 下分别返回 `{capacity, usage}`；节点的 `nodes[]` 也使用相同结构。在设置页「模拟器」标签对应区域或 `config.json` 的 `emulator.max_emulators`（例如 `{"android": 2, "ios": 1, "vphone": 1}`）可分别固定容量：每项留空/省略或负数保持动态，`0` 表示禁止创建该类模拟器；创建时对应类型的用量达到容量上限会返回 409。
- 创建串行：同一节点同一时间只执行一个创建请求，并且两次创建尝试之间至少间隔约 5 秒，避免 `avdmanager` / `simctl` 并发写盘打满磁盘 IO；集群中每个节点各自排队。
- 集群：Master 的同一组模拟器接口会聚合在线 Slave 的模拟器，远端 ID 为 `r-<slave>-<本地ID>`；启动、停止、重置、删除以及创建（请求体 `slave_id` 指定节点）都会转发到对应 Slave。`GET /api/v1/emulators?scope=local` 只返回本机；每个节点独立计算并执行自己的容量限制。直连模式的 Slave 需要配置管理员 API Token（推送模式经集群隧道鉴权即可）。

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

MCP 请求使用 token 时身份为 `token:<id>`、显示名为 token 名称，占用、抢占、空闲释放与 Web 端一致；通过 `acquire_device` / `release_device` 申请与释放设备，其余设备工具会自动申请会话。详见 [access-and-presence.md](access-and-presence.md)。

## API 文档

服务端内置了 API 文档页：启动后打开 `/docs`，左侧按路径前缀展开成目录树，目录下逐条列出接口，右侧按 OpenAPI 3.1 schema 展示参数、请求体、响应字段、枚举和示例 JSON。标准 OpenAPI 文档在 `GET /openapi.json`，可直接导入 Postman、Swagger 或 codegen 工具。

面向 coding agent 的纯文本接口清单在 [api.md](api.md)，与页面使用同一份数据。新增或修改接口后先补 handler 注释里的 `Request:` / `Response:`（推荐用 `APIResponse<Type>` 引用真实 Go 类型），需要时补 `Params:` 和 `Response:` 之后的说明；同一状态码还会返回其他媒体类型时，用 `ResponseAlt: <media type> <schema>` 声明（例如 `ResponseAlt: application/xml string`），再执行：

```sh
go generate ./webserver
```

生成器会解析 `webserver`、`webserver/cluster`、`webserver/device` 中直接注册在 `e` 或 `e.Group(...)` 上的 Echo 路由（路径需为字面量或同包常量），并从 Go 结构体生成 schema，更新 `webserver/apidoc/openapi.gen.json` 和 `docs/api.md`；给字段加上 `example:"..."` struct tag 可以指定文档页示例 JSON 的取值（JSON 字面量保留类型，其余按字符串处理），handler 注释里的内联 schema 也可以在 `=` 后写示例值，例如 `Response: APIResponse<{locale: string = "zh-CN"}>`；`go test ./webserver/apidoc` 会校验提交结果是否已过期。
