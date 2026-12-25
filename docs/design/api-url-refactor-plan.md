# URL 设计优化改动计划

## 目标

统一 HTTP / WebSocket 接口的 URL 命名和资源语义，减少以下几类不一致：

- 同一类动作有多种写法（`/actions/tap`、`/shell`、`/apps/{app_id}/start`、`/rotate-token`、`/install` 等混用）。
- 路径段分隔符混用：`press_key` / `xpath_query`（下划线）、`rotate-token`（kebab-case）、`uitree`（无分隔）。
- 路径参数命名混用：`{device_id}`、`{slave_id}` 等带资源前缀，`{id}` 不带前缀。
- 配置类接口散落：`/config`、`/access/config`、`/jev/config`、`/myt/config`、`/openai/config`、`/market/source`、`/locale`。
- 重复或语义不直观的路由：`/ui/tree` 与 `/uitree`、`DELETE /devices/{device_id}/connect`、`tokens`/`users` 的 `/token` 重置方式不一致。
- HTTP API 带 `/api/v1` 前缀，WebSocket 流接口却挂在无版本的 `/stream/*` 下。

本计划只改 URL 设计及为保持兼容所需的适配，不改响应体结构、鉴权模型和文档生成规则；路由改动后照常重新生成 `docs/api.md` 与 `openapi.gen.json`。

## 统一规范

1. **版本前缀**
   - 所有对外 HTTP 和 WebSocket API 统一使用 `/api/v1/...`。
   - 排除：`/healthz`、`/openapi.json`、`/mcp/*`、`/proxy/*`、`/plugins/*` 静态资源、`/avatars/*` 等内部或基础设施路径。
2. **路径格式**
   - 路径段统一小写 kebab-case：`press-key`、`input-text`、`xpath-query`。
   - 不再新增无分隔的复合词（如 `uitree`）。
3. **路径参数**
   - 统一使用带资源名的 snake_case 参数：`{device_id}`、`{app_id}`、`{slave_id}`、`{task_id}`、`{session_id}`、`{token_id}`、`{user_id}`、`{plugin_id}`。
   - 避免泛化的 `{id}`。
   - 文件/目录通配参数对外契约写作 `{path}`，不直接暴露 `*`。
4. **HTTP 方法**
   - 读取用 GET，创建用 POST，覆盖或明确状态设置用 PUT，局部更新用 PATCH，删除用 DELETE。
   - 修改某个资源的状态时，优先表达为状态子资源（例如 `PUT /apps/{app_id}/state`）。
   - 只有无法用资源语义表达的命令才使用 `/actions/{action}`，并且所有设备命令统一收敛到这一命名空间。
5. **兼容原则**
   - 旧 URL 在至少一个发布周期内保留为别名，不直接删除。
   - 例外：2.4 的旧 settings/config 路径不保留兼容别名，直接删除；滚动升级期间旧 slave 的版本信息可能为空。
   - 新路由为唯一规范路由，旧别名不进入生成的 API 文档（通过 `internal/apidocgen` 的 `routeAliases` 或等价机制隐藏）。
   - 前端、集群内部调用和文档注释统一迁移到新 URL；旧 URL 只用于兼容外部客户端、旧插件和旧版本集群节点。

## 阶段 0：先落基础设施（无用户可见变化）

- [ ] 在 `webserver` 中集中定义对外路径常量和别名映射，替换散落的路径字面量。
- [ ] 梳理并集中路径分类逻辑，避免重命名后中间件漏匹配：
  - `webserver/presence.go`
    - `isControlRequest`
    - `isDeviceFileWrite`
    - `sessionExemptRequest`
    - `isDeviceInfoRequest`
    - `isPresenceEndpoint`
  - `webserver/cluster/proxy.go`
    - `DeviceRouteMiddleware`
    - `isMediaRequest`
    - `isTaskResponse`
  - `webserver/cluster/master.go` 中基于 `/apps` 等后缀的判断和代理路径。
  - `webserver/cluster/remote.go`、`remote.go` 相关固定路径调用。
  - `webserver/cluster/relay.go` 中 `/connect` 固定路径调用。
  - `webserver/identity.go` 对 `/stream/` 的放行路径。
- [ ] 为新旧路由增加统一的兼容测试辅助，确保别名和规范路由指向同一 handler。

## 阶段 1：低风险命名统一

目标：不改变资源模型，只修正命名一致性和明显的重复路由。全部采用“新路由 + 旧路由别名”方式。

### 1.1 路径段 kebab-case

| 规范 URL | 旧 URL（兼容别名） |
| --- | --- |
| `POST /api/v1/devices/{device_id}/actions/press-key` | `POST /api/v1/devices/{device_id}/actions/press_key` |
| `POST /api/v1/devices/{device_id}/actions/input-text` | `POST /api/v1/devices/{device_id}/actions/input_text` |
| `POST /api/v1/devices/{device_id}/actions/clear-text` | `POST /api/v1/devices/{device_id}/actions/clear_text` |
| `POST /api/v1/devices/{device_id}/actions/open-url` | `POST /api/v1/devices/{device_id}/actions/open_url` |
| `POST /api/v1/ui/xpath-query` | `POST /api/v1/ui/xpath_query` |

### 1.2 路径参数命名

只改路由参数名，不改实际 URL 字符串，因此无需保留别名。

| 路径 | 参数名 |
| --- | --- |
| `/api/v1/tokens/{token_id}` | `{token_id}` |
| `/api/v1/tokens/{token_id}/token` | `{token_id}` |
| `/api/v1/users/{user_id}` | `{user_id}` |
| `/api/v1/users/{user_id}/token` | `{user_id}` |
| `/api/v1/plugins/{plugin_id}` | `{plugin_id}` |
| `/api/v1/market/plugins/{plugin_id}/...` | `{plugin_id}` |

处理 `c.Param("id")` 改为 `c.Param("token_id")` 等，更新对应 handler 与测试。

### 1.3 UI tree 路由去重

- 规范路由：`GET /api/v1/devices/{device_id}/uitree`
- 直接删除 `GET /api/v1/devices/{device_id}/ui/tree`，不再保留别名。
- 同步检查前端、集群和手工文档中的调用路径，确保只使用 `/uitree`。

### 1.4 文件/目录通配路径模板

实际请求路径不变，规范对外路径模板：

- `GET /api/v1/devices/{device_id}/files/{path}`
- `PUT /api/v1/devices/{device_id}/files/{path}`
- `DELETE /api/v1/devices/{device_id}/files/{path}`
- `PUT /api/v1/devices/{device_id}/directories/{path}`

Echo 侧仍可使用 `*` 捕获路径；API 文档和路径参数声明统一输出为命名参数 `{path}`。

### 1.5 颁发/重置 token 语义对齐

| 规范 URL | 旧 URL（兼容别名） |
| --- | --- |
| `PUT /api/v1/cluster/slaves/{slave_id}/token` | `POST /api/v1/cluster/slaves/{slave_id}/rotate-token` |

与已有的 `PUT /api/v1/tokens/{token_id}/token`、`PUT /api/v1/users/{user_id}/token` 保持一致。

### 1.6 昵称更新改用 PATCH

| 规范 URL | 旧 URL（兼容别名） |
| --- | --- |
| `PATCH /api/v1/me`，body `{ "nickname": "..." }` | `PUT /api/v1/me/nickname` |

保留旧路由 alias，内部新代码和前端统一走 `PATCH /api/v1/me`。

## 阶段 2：资源语义收敛

### 2.1 设备命令统一到 `/actions/*`

| 规范 URL | 旧 URL（兼容别名） | 说明 |
| --- | --- | --- |
| `POST /api/v1/devices/{device_id}/actions/shell` | `POST /api/v1/devices/{device_id}/shell` | 与 tap/swipe 等命令统一 |

完成阶段 1.1 后，所有设备控制命令都在 `/devices/{device_id}/actions/{action}` 下，action 统一 kebab-case。

### 2.2 设备 App 安装与启停

| 场景 | 规范 URL | 旧 URL（兼容别名） |
| --- | --- | --- |
| 上传包或 URL 安装（异步 Task） | `POST /api/v1/devices/{device_id}/app-installations` | `POST /api/v1/devices/{device_id}/apps` |
| 启动/停止 App | `PUT /api/v1/devices/{device_id}/apps/{app_id}/state`，body `{ "state": "running"\|"stopped", "activity": "..." }` | `POST .../apps/{app_id}/start`、`POST .../apps/{app_id}/stop` |
| 查询已安装 App | `GET /api/v1/devices/{device_id}/apps` | 不变 |
| 查询前台 App | `GET /api/v1/devices/{device_id}/apps/current` | 不变 |
| 卸载 App | `DELETE /api/v1/devices/{device_id}/apps/{app_id}` | 不变 |

补充：

- `POST .../app-installations` 仍返回 `202` 和 `Task`，`Location` 头改为 `/api/v1/tasks/{task_id}`。
- 更新 `webserver/cluster/proxy.go`、`master.go` 中依赖 `POST .../apps` 的任务响应重写逻辑，同时兼容旧别名。
- 若旧 `start`/`stop` 有不同返回结构，通过共享 handler 内部复用，保持旧别名响应不变。

### 2.3 connection / sessions 拆分

当前 `GET /devices/{device_id}/connect` 与 `DELETE /devices/{device_id}/connect` 语义完全不同，拆分为两个资源：

| 规范 URL | 旧 URL（兼容别名） | 说明 |
| --- | --- | --- |
| `GET /api/v1/devices/{device_id}/connection` | `GET /api/v1/devices/{device_id}/connect` | 返回转发端点信息 |
| `DELETE /api/v1/devices/{device_id}/sessions` | `DELETE /api/v1/devices/{device_id}/connect` | 释放占用该设备的所有 presence session |

已有的 `PUT/DELETE /api/v1/devices/{device_id}/presence` 保留，用于调用方自己的 presence 会话。

集群侧需要同步更新：

- `webserver/cluster/proxy.go` 中 `strings.HasSuffix(path, "/connect")` 分支。
- `webserver/cluster/remote.go` 中连接和释放会话的调用路径。
- `webserver/cluster/relay.go` 中释放远端设备的调用路径。
- `webserver/presence.go` 中 `sessionExemptRequest` 对旧 `DELETE .../connect` 的豁免逻辑，补充新路径。

### 2.4 配置类接口统一到 `/settings/*`

按当前决定，旧路径不保留兼容别名，直接移除。

| 规范 URL | 旧 URL（直接移除） |
| --- | --- |
| `GET/PUT /api/v1/settings/access` | `/api/v1/access/config` |
| `GET/PUT /api/v1/settings/jev` | `/api/v1/jev/config` |
| `GET/PUT /api/v1/settings/myt` | `/api/v1/myt/config` |
| `GET/PUT /api/v1/settings/openai` | `/api/v1/openai/config` |
| `GET/PUT /api/v1/settings/market` | `/api/v1/market/source` |
| `GET/PUT /api/v1/settings/locale` | `/api/v1/locale` |
| `GET /api/v1/server/config` | `/api/v1/config` |

说明：

- `GET /api/v1/server/config` 返回服务端配置与版本元数据，和 `POST /api/v1/server/quit` 归到 `/server/*` 命名空间。
- 前端 `api.ts` 中的 settings 调用统一更新；旧路径直接移除，不保留兼容。
- 需要同步检查 `webserver/cluster/master.go` 获取 slave 配置的逻辑；本阶段按“不保留兼容”处理，新 master 直接调用 `/api/v1/server/config`。

### 2.5 插件鉴权 / Market 安装 / 账号登出

| 场景 | 规范 URL | 旧 URL（兼容别名） |
| --- | --- | --- |
| 插件管理登录 | `POST /api/v1/plugins/auth/sessions` | `POST /api/v1/plugins/auth` |
| 首次设置管理密码 | `PUT /api/v1/plugins/auth/credentials` | `POST /api/v1/plugins/auth/setup` |
| Market 插件安装 | `POST /api/v1/market/plugins/{plugin_id}/installations` | `POST /api/v1/market/plugins/{id}/install` |
| 账号登出 | `DELETE /api/v1/account/session` | `POST /api/v1/account/logout` |

保留：

- `GET /api/v1/plugins/auth` 查询鉴权状态。
- `POST /api/v1/plugins` 上传插件包安装。
- `/api/v1/market/plugins` 列表、`/api/v1/account` 与 `/api/v1/account/login` 的 device login 状态机保持不变。

## 阶段 3：WebSocket 流接口统一版本前缀

将公开 WebSocket / 流接口移入 `/api/v1/stream/*`：

| 规范 URL | 旧 URL（兼容别名） |
| --- | --- |
| `GET /api/v1/stream/devices` | `GET /stream/devices` |
| `GET /api/v1/stream/devices/{device_id}/screen/scrcpy` | `/stream/devices/{device_id}/screen/scrcpy` |
| `GET /api/v1/stream/devices/{device_id}/screen/mjpeg` | `/stream/devices/{device_id}/screen/mjpeg` |
| `GET /api/v1/stream/devices/{device_id}/screen/frames` | `/stream/devices/{device_id}/screen/frames` |
| `GET /api/v1/stream/devices/{device_id}/terminal` | `/stream/devices/{device_id}/terminal` |
| `GET /api/v1/stream/sessions/{session_id}` | `/stream/sessions/{session_id}` |

需要同步修改：

- `frontend/src/lib/api/api.ts` 的 `baseWSURL` / 设备流 URL 构造。
- `frontend/src/lib/components/scrcpy/screen-*.svelte`、`PluginIframe.svelte` 等直接拼接 `/stream/` 的位置。
- `webserver/identity.go` 对 `/stream/` 的放行判断。
- `webserver/presence.go`、`webserver/cluster/proxy.go` 中媒体路径识别（`/media`、`/stream/`）。
- `webserver/session_path.go`、`webserver/device_stream.go`、`webserver/session_events.go` 相关注释和路径处理。
- 现有 `/stream/*` 路由保留为兼容别名，等一个版本周期后再移除。

## 不改 / 保留为特例

以下路径属于内部协议、上游协议或进程控制，不纳入本次重命名：

- `GET /api/v1/cluster/connect`：master/slave 内部 WebSocket 握手路径，改动会破坏集群协议兼容；保持现状。
- `POST /api/v1/openai/chat/completions`、`POST /api/v1/openai/models`、`POST /api/v1/jev/decisions`：对齐外部 provider / 需要请求体探测，保持现状。
- `POST /api/v1/server/quit`：进程控制类动作，保持现状。
- `GET /api/v1/version/latest` 与 `/api/v1/update` 系列：涉及更新流程和多个前端调用点，先保留现有 URL，后续单独评估是否需要合并。
- `/api/v1/account/login` 的 `GET/POST/DELETE` device login 状态机：保持现状。
- `/api/v1/devices/{device_id}/presence`、`/api/v1/presence`：保持现状。
- `/api/v1/devices/{device_id}/meta`、`/clipboard`、`/location`、`/settings`、`/screenshot`、`/screens`、`/window/size`、`/encoders`、`/tasks`、`/uitree` 等已符合资源语义的接口保持 URL 不变。
- `/healthz`、`/openapi.json`、`/mcp/*`、`/proxy/*`、`/plugins/*`、`/avatars/*` 等基础设施路径不在本次范围。

## 兼容与发布策略

> 例外：2.4 的 settings/config 旧路径不保留别名，集群也不再回退旧配置路径。

1. **先加新路由，再逐项迁移内部调用，最后统一隐藏旧别名**
   - 每个阶段先注册规范路由，同时保留旧路由别名。
   - 将前端 `api.ts`、组件内直接 fetch、集群内部 HTTP 调用、测试全部切到规范路由。
   - 旧路由只保留转发/共用 handler，并在生成文档的 `routeAliases` 中登记隐藏。
2. **集群滚动升级**
   - 新版 slave 同时接受新旧路径，避免旧 master 升级期间调用失败。
   - 新版 master 对旧 slave 的路径调用需要兼容回退策略，至少覆盖：
     - master 新 + slave 旧
     - master 旧 + slave 新
     - 两端都新
3. **外部插件/脚本**
   - 旧 URL 别名至少保留一个发布周期，不在本次直接删除。
   - 如需进一步提示迁移，可在别名响应中增加 `Deprecation`、`Link` 头（可选，不阻塞本计划）。

## 实施顺序与文件范围

1. **阶段 0**：梳理/集中路径常量与路径分类逻辑。
   - 主要文件：`webserver/server.go`、`webserver/presence.go`、`webserver/cluster/*.go`、`webserver/identity.go`。
2. **阶段 1**：kebab-case、参数命名、UI tree 去重、token 重置、`PATCH /me`。
   - 后端：`webserver/server.go`、`webserver/actions.go`、`webserver/screen.go`、`webserver/nickname.go`、`webserver/cluster/master.go`、`webserver/token.go`、`webserver/user.go`、`webserver/plugin*.go`。
   - 前端：`frontend/src/lib/api/api.ts`、`frontend/src/lib/api/openapi.test.ts` 及直接调用相关接口的组件。
3. **阶段 2**：`actions/shell`、`app-installations`、app state、`connection`/`sessions`、settings、plugins auth / market / logout。
   - 后端：上述 handler 对应文件 + `webserver/cluster/proxy.go`、`remote.go`、`relay.go`、`master.go`、`webserver/files.go`、`webserver/plugin_market.go`、`webserver/account.go`、`webserver/update.go` 相关路径调用（如有）。
   - 前端：`frontend/src/lib/api/api.ts` 及 settings/plugins/device 页面。
4. **阶段 3**：`/api/v1/stream/*`。
   - 后端：`webserver/server.go`、`webserver/device_stream.go`、`webserver/presence.go`、`webserver/identity.go`、`webserver/cluster/proxy.go`、`webserver/session_path.go`。
   - 前端：`frontend/src/lib/api/api.ts`、`frontend/src/lib/components/scrcpy/*`、`PluginIframe.svelte`、`frontend/src/lib/stores/*`。
5. **文档与生成产物**
   - 更新涉及路径的 `docs/server.md`、`docs/server.en.md`、`docs/cluster*.md`、`docs/design/*.md` 等手工文档。
   - 每次路由改动后执行 `go generate ./webserver`，提交 `webserver/apidoc/openapi.gen.json` 与 `docs/api.md` 更新。
   - `internal/apidocgen` 登记旧别名隐藏，并将 Markdown 路由模板统一为 `{param}` 形式，不改文档结构。

## 验证清单

### 后端

- [ ] `go test ./webserver/...`
- [ ] `go test ./webserver/apidoc`：确认生成文档与提交文件一致，且旧别名未出现在对外文档中。
- [ ] 新增/更新路由表测试：
  - 每个规范路由和对应旧别名都命中同一 handler。
  - `c.Param` 改名后的取参正确（`token_id`、`user_id`、`plugin_id` 等）。
  - `PATCH /api/v1/me` 与旧 `PUT /api/v1/me/nickname` 行为一致。
  - `GET /api/v1/devices/{device_id}/uitree` 可用，`/ui/tree` 已移除。
- [ ] presence / 权限测试：
  - 只读会话通过新旧路径调用控制动作仍然被拒绝。
  - 文件写、app 安装/启停、shell、连接信息等新路径都被 `isControlRequest` / `isDeviceFileWrite` 正确识别。
  - `sessionExemptRequest` 对 `DELETE /devices/{device_id}/sessions` 和旧 `DELETE .../connect` 行为一致。
- [ ] 集群测试：
  - master 新 + slave 旧、master 旧 + slave 新、两边都新三种组合下，设备详情、app 安装、连接信息、释放会话、流代理正常。
  - task 响应中的 `device_id` 重写逻辑仍覆盖新 `/app-installations` 路径。
- [ ] WebSocket 流测试：新旧 `/stream` 路径均可握手；集群代理和 presence 识别正常。

### 前端

- [ ] `bun run --cwd frontend check`
- [ ] 前端相关单元测试（`bun run --cwd frontend test` 或项目现有命令）。
- [ ] Playwright / 浏览器实际验证：
  - 设备详情页：截图、UI tree、tap/swipe/输入等操作。
  - 文件管理：根目录列表、子路径、上传、下载、删除、创建目录。
  - App 安装（上传包 / URL）、启动、停止、卸载。
  - 设置页保存 access/jev/myt/openai/market/locale。
  - 插件鉴权、Market 安装、账号登录/登出。
  - 屏幕流（scrcpy/frames/mjpeg）与 terminal WebSocket 正常建立。
- [ ] 窄屏 + 暗黑模式下快速回归受影响页面（只改 API 路径，重点确认无网络错误和交互回归）。

## 风险点

- **中间件路径匹配漏改**：presence/只读控制判断大量依赖 `strings.HasSuffix` 等字符串判断，漏改会导致只读用户可执行控制操作或 presence 失效。必须集中化 + 表格化测试覆盖新旧路径。
- **集群跨版本不兼容**：master/slave 内部调用硬编码路径，需要双向兼容与滚动升级测试。
- **插件直接调用 API**：除 2.4 已直接删除的 settings/config 旧路径外，其余旧 URL 别名不能立即删除。
- **前端直接拼接路径的组件**：除了 `api.ts`，`CurrentApp.svelte`、`PluginIframe.svelte`、`scrcpy/screen-*.svelte` 等有直接拼接路径，需要逐个替换。
- **旧文档/注释中的路径**：避免只改代码不改文档或测试断言造成生成物/文档不一致。

## 完成标准

- 对外文档只出现规范 URL；旧别名仅作为兼容层保留且被登记隐藏。
- 前端和集群内部请求全部使用规范 URL。
- 新旧 URL 均通过后端、前端和集群测试；无权限/占用相关回归。
- `go test ./webserver/...`、前端 check/test、Playwright 核心流程验证全部通过。
- 代码完成后另开新 agent 做一次独立 review，修复审查问题后再提交。
