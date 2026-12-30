# 设备占用、观察者与第三方身份接入设计

> 状态：已实现（`webserver/access_config.go`、`webserver/identity.go`、`webserver/presence.go`）
> 日期：2026-10-30（2026-12-02 增补 `ttl` 显式租约，见 §6.3.1；2026-12-22 API 默认租约改为 12h）
> 范围：`webserver/`、`cmd/uiautodev-server/`、`frontend/`、文档

## 1. 背景

当前工具单用户使用很顺手，但多人共用同一台服务器时：

- 无法知道某台设备正在被谁使用，容易互相抢占。
- 设备资源（adbkit 本地转发端口）按固定 1 小时超时释放，与实际是否在用无关。
- 用户管理不该由本工具承担，应复用 oauth2-proxy / nginx auth_request 等第三方认证。

## 2. 目标与非目标

### 目标

- 复用第三方认证提供的身份；没有第三方时按匿名处理，匿名以**浏览器会话**为单位区分不同的人。
- 能显示每台设备的占用者、观察者，并在导航右上角显示当前用户头像。
- 桌面版（Wails）是单用户客户端，导航右上角不显示当前用户，也不请求 `/me`；设备占用者等其他身份展示保持不变。
- 占用按活跃续期：查看、操作、拉流、心跳都算活跃；空闲 10 分钟后释放。
- 释放时关闭 uiautodev 自己开启的 adbkit 本地转发端口，不执行 `adb disconnect`。
- 支持观察者模式：可以看画面、截图、UI 树，但不能调用任何控制接口。
- 抢占权限可配置：禁止抢占 / 仅允许管理员抢占 / 允许所有人抢占。
- 所有参数放在设置界面，持久化到 `config.json`；也支持提前手写配置文件引导部署。
- 有限取值一律使用枚举。

### 非目标

- 不做用户 CRUD、角色/权限系统、登录页；自定义头像上传后续单独实现（见 `docs/access-and-presence.md`）。
- 不做排队、顺位、通知。
- 占用状态不持久化，进程重启即清空。
- 不接管 `adb connect` 的状态，不执行 `adb disconnect`。

## 3. 总体结构

```
请求
  │
  ├─ Identity 中间件：解析代理头 / 登录用户 / 匿名会话，得到 Identity + SessionID
  │
  ├─ Presence 中间件：设备维度请求续期、按 mode 做权限判定
  │
  ├─ 设备接口：放行 / 423 device_busy / 403 readonly / 409 preempted
  │
  └─ PresenceManager：会话表 → 占用快照 → 空闲回收 → ReleaseDevice（关 adbkit 端口）
```

## 4. 身份与会话

### 4.1 Identity

```go
type Identity struct {
    ID        string   // proxy:alice | login:alice | anon:3f2a
    Name      string
    Email     string
    Groups    []string
    AvatarURL string   // 来自 X-Forwarded-Avatar，可为空
    Anonymous bool
}
```

### 4.2 身份来源（优先级从高到低）

| 来源 | 条件 | ID / Name |
|---|---|---|
| 反代头 | 直连对端 IP 在 `access.auth.trusted_proxies` 内 | `proxy:<user>`；名字优先 `X-Forwarded-Preferred-Username`，其次 user |
| 内置登录 | 现有 JWT / Basic Auth 通过 | `login:<username>` |
| 匿名 | 以上都没有 | `anon:<hash8(sessionID)>` / 昵称，未填写时为 `Anonymous` |

支持的请求头：

- `X-Forwarded-User` 或 `X-Auth-Request-User`（必需其一）
- `X-Forwarded-Email` / `X-Auth-Request-Email`
- `X-Forwarded-Preferred-Username`
- `X-Forwarded-Groups`（逗号分隔）
- `X-Forwarded-Avatar`（可选）

**安全约束：对端不在可信 CIDR 内时，所有 `X-Forwarded-*` 一律忽略。**

### 4.3 会话 ID（SessionID）

| 客户端 | SessionID 来源 |
|---|---|
| 浏览器 | `ua_sid` cookie（首次访问生成 32 hex，HttpOnly、SameSite=Lax、HTTPS 时 Secure、1 年） |
| 带 Bearer 的 API/MCP | `sha256(token)` 前 16 位 |
| 无 cookie 的脚本 | `hash(ip + User-Agent + Identity.ID)` 兜底，保证同一客户端身份稳定 |

兜底值包含已解析的身份：同一个反代后面或同一台机器上的两个登录用户往往 IP 和 User-Agent 完全相同，只有把身份算进 hash，两个人才不会共用同一个 presence 会话（否则后到者会直接接管前者的设备）。匿名请求没有身份可用，仍按 `ip + User-Agent` 计算。

匿名身份按 **cookie** 区分，因此：

- 同一浏览器的多个标签页 = 同一身份 = 一起使用，不冲突。
- 不同浏览器 / 无痕窗口 / 不同电脑 = 不同身份 = 按抢占权限处理。
- 清除 cookie 后会变成新的匿名身份。

### 4.4 当前用户接口

`GET /api/v1/me`：

```json
{
  "id": "anon:3f2a",
  "name": "Alice",
  "nickname": "Alice",
  "email": "",
  "anonymous": true,
  "auth_source": "anonymous",
  "avatar_url": "",
  "signout_url": "/oauth2/sign_out",
  "presence_enabled": true
}
```

`auth_source` 枚举：`proxy | login | anonymous`。

匿名浏览器首次打开网页时，前端会先要求填写昵称（`PATCH /api/v1/me`，body `{"nickname":"Alice"}`）。昵称去掉首尾空白后必须为 1–32 个字符且不含控制字符和不可见字符（Cf/Zl/Zp，如 bidi 覆盖符、零宽字符），保存在 `ua_nickname` cookie 中（base64 编码，与 `ua_sid` 同寿命），并写入 `Identity.Name`，因此设备占用列表显示的是昵称而不是 `Anonymous`。`nickname` 字段只对匿名身份有意义，前端用它判断是否需要弹窗；内嵌页面默认只读，不弹窗，`?mode=control` 的内嵌页面仍需要昵称。非匿名身份调用该接口返回 409。

**匿名（未填昵称）的调用者不能占用设备**：`canOccupyDevice` 要求匿名身份带昵称。`Acquire` 在 `control` 模式下对未填昵称的匿名身份返回 403 `nickname_required`，`AcquireAuto` 会把它们降级为只读观察会话，`canTakeover` 恒为 false；MCP `acquire_device` 返回同名工具错误，隐式工具调用同样只能观察。显式 `PUT .../presence`（单个/批量）在处理前校验并返回 403。已填昵称的匿名浏览器（网页端流程）不受影响。

`signout_url` 来自配置，为空时前端使用默认值 `/oauth2/sign_out`；非匿名身份始终显示“退出登录”。

## 5. 配置：config.json + 设置界面

### 5.1 不再新增命令行参数

除现有 `--addr`、`--config-dir`、`--auth` 等，本功能不新增 flag。所有开关放在设置页，写入 `config.json`。

### 5.2 配置结构

```go
type appConfig struct {
    // ...
    Access *AccessConfig `json:"access,omitempty"`
}

type AccessConfig struct {
    Auth     AuthAccessConfig     `json:"auth"`
    Presence PresenceAccessConfig `json:"presence"`
}

type AuthAccessConfig struct {
    TrustedProxies  []string `json:"trusted_proxies"`  // CIDR 或 IP
    RequireIdentity bool     `json:"require_identity"` // 无身份头时 401
    SignoutURL      string   `json:"signout_url"`      // 例如 /oauth2/sign_out
}

type PresenceAccessConfig struct {
    Enabled        bool           `json:"enabled"`
    Takeover       TakeoverPolicy `json:"takeover"`
    IdleTimeout    IdleTimeout    `json:"idle_timeout"`
    AllowObservers bool           `json:"allow_observers"`
}
```

`AccessConfig` / `PresenceAccessConfig` 实现了 `UnmarshalJSON`：缺失的字段取默认值，只有显式写出的值（包括 `false`）才覆盖默认。否则像 `{"access":{"auth":{...}}}` 这样的配置会让 `enabled` / `allow_observers` 落到 bool 零值 `false`，静默关闭占用功能。旧的 `conflict_policy` 字段仍兼容读取，并映射为 `takeover`：`exclusive` → `admin`（旧版管理员 token 本来就始终可抢占），`preempt` → `all`（旧版 `user` token 永远不能抢占，`all` 则允许其显式抢占，这是有意的语义变化）。非法 `takeover` 按 `none` 处理并记录警告。

### 5.3 枚举

```go
type TakeoverPolicy string

const (
    TakeoverNone  TakeoverPolicy = "none"
    TakeoverAdmin TakeoverPolicy = "admin"
    TakeoverAll   TakeoverPolicy = "all"
)

type DeviceAccessMode string

const (
    AccessModeControl  DeviceAccessMode = "control"
    AccessModeReadOnly DeviceAccessMode = "readonly"
)

type IdleTimeout string

const (
    IdleTimeout1m  IdleTimeout = "1m"
    IdleTimeout5m  IdleTimeout = "5m"
    IdleTimeout10m IdleTimeout = "10m"
    IdleTimeout30m IdleTimeout = "30m"
    IdleTimeout1h  IdleTimeout = "1h"
)

type OccupancyState string

const (
    OccupancyFree      OccupancyState = "free"
    OccupancyMine      OccupancyState = "mine"
    OccupancyShared    OccupancyState = "shared"
    OccupancyReadOnly  OccupancyState = "readonly"
    OccupancyBusy      OccupancyState = "busy"
    OccupancyPreempted OccupancyState = "preempted"
)
```

每个枚举提供 `Valid()`，设置接口保存前校验。前端在 `schemas.ts` 用 `as const` 数组 + union 类型镜像同一组取值。

### 5.4 默认值

| 配置 | 默认 |
|---|---|
| `presence.enabled` | `true` |
| `presence.takeover` | `all` |
| `presence.idle_timeout` | `10m` |
| `presence.allow_observers` | `true` |
| `access.auth.trusted_proxies` | `["127.0.0.1/32", "::1/128"]`（只信任本机回环代理） |
| `access.auth.require_identity` | `false` |
| `access.auth.signout_url` | `"/oauth2/sign_out"` |

释放宽限期固定 10 秒，不做配置。

### 5.5 配置文件示例

```json
{
  "access": {
    "auth": {
      "trusted_proxies": ["127.0.0.1/32", "::1/128"],
      "require_identity": false,
      "signout_url": "/oauth2/sign_out"
    },
    "presence": {
      "enabled": true,
      "takeover": "all",
      "idle_timeout": "10m",
      "allow_observers": true
    }
  }
}
```

支持提前手写该文件完成部署配置；手工修改后需要重启生效。

### 5.6 加载与热更新

- 启动时读取 `config.json`，校验后放入 `atomic.Pointer[AccessConfig]`。
- 设置页保存后立即更新内存缓存，presence 中间件、清扫协程、身份解析都读缓存，无需重启。
- 配置非法（手写错误）时记录警告并回退到默认值，不阻止服务启动。

### 5.7 接口

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/settings/access` | 读取配置（管理会话保护） |
| PUT | `/api/v1/settings/access` | 覆盖保存（`managementAuthMiddleware`） |

校验规则：

- `trusted_proxies`：每个元素必须是合法 IP 或 CIDR，否则 400。
- `signout_url`：留空时使用默认值 `/oauth2/sign_out`；或站内相对路径 / http(s) URL。
- 枚举值必须在白名单内。
- `require_identity=true` 且 `trusted_proxies` 为空时允许保存，但设置页显示警告（此时只有已登录用户能通过）。
- `require_identity` 只拦截 `/api/`、`/avatars/`、`/proxy/`、`/stream/` 请求（`/api/v1/me` 除外）：前端静态资源仍可加载，`/mcp/` 由 named API token 或登录/可信代理身份自行认证，否则合法 MCP 客户端会被提前 401。配置了任意 API token 后，匿名 `/mcp/*` 返回 401（`/mcp/tools` 除外），保留旧 `mcp_token` 的门禁。

### 5.8 设置界面

新增 `frontend/src/lib/components/settings/AccessSettings.svelte`，在 `/config` 导航增加「访问与占用」。

表单项：

- 可信代理由多行文本维护（每行一个 CIDR）。
- 要求身份头：Switch。
- 退出登录地址：Input。
- 启用占用管理：Switch。
- 空闲释放：Select（1 / 5 / 10 / 30 / 60 分钟）。
- 抢占权限：Select（禁止抢占 / 仅允许管理员抢占 / 允许所有人抢占）。
- 允许观察者：Switch。
- 底部显示当前配置文件路径。

## 6. 设备占用（Presence）

### 6.1 内存结构

```go
type PresenceManager struct {
    mu          sync.Mutex
    devices     map[string]*devicePresence
    emptySince  map[string]time.Time      // 显式离开后的释放宽限
    evicted     map[string]evictionRecord // 被抢占会话，保留 2 分钟
    onIdle      func(deviceID string)     // ReleaseDevice
}

type devicePresence struct {
    Since    time.Time
    Sessions map[string]*presenceSession // SessionID -> 会话
}

type presenceSession struct {
    Identity   Identity
    Mode       DeviceAccessMode
    LastSeen   time.Time
    LeaseUntil time.Time // ttl 显式租约截止时间；零值表示从未申请
    Remote     string
    UA         string
    Kick       func(reason string) // WS 流注册的踢出回调
    Streams    int                 // 已注册的 WS 流数量，>0 时不参与空闲回收
}

type evictionRecord struct {
    Reason string
    By     Occupant
    At     time.Time
}
```

- 占用者按 `Identity.ID` 聚合，同一身份多个会话合并显示。
- 匿名 ID 已经按浏览器区分，因此两个匿名浏览器就是两条占用者记录。

### 6.2 占用状态

| state | 含义 |
|---|---|
| `free` | 无人控制、无人观察 |
| `mine` | 我是唯一控制者 |
| `shared` | 我所在的身份在控制，且有多个会话 |
| `readonly` | 我是观察者 |
| `busy` | 他人控制中，我不能直接操作 |
| `preempted` | 我的会话刚被抢占 |

### 6.3 续期来源

1. 设备维度 HTTP 请求：`/api/v1/devices/:id/*`、`/stream/devices/:id/*`、`/proxy/devices/:id/*` 命中后刷新 `LastSeen`。
2. 显式心跳：设备页每 30 秒 `PUT /api/v1/devices/:id/presence`；多设备页用批量 `PUT /api/v1/presence`，不用 N 个请求。
3. WebSocket：流建立和断开时刷新 `LastSeen`；有流注册期间会话不参与空闲回收（持续出画面但没有任何 HTTP 请求也算活跃）。被抢占或 `DELETE .../presence` 释放时通过 `Kick` 主动关闭（关闭码 4001，reason 带原因）。
4. 显式租约 `ttl`：`PUT .../presence` 请求体或 MCP `acquire_device` 的 `ttl` 参数（Go duration 字符串，如 `2h`）把会话的 `LeaseUntil` 设为 `now + ttl`。省略 `ttl` 时，仅 API token / MCP 身份的控制占用在会话从未有过租约（新建或此前未设置过 `ttl`）时使用默认的 12 小时租约；浏览器 cookie/可信代理/登录/匿名、只读观察者不应用默认租约（仍按 `idle_timeout` 回收，页面心跳不会钉住设备 12h），已有租约的会话沿用当前租约（即使已过期也不会被心跳重置为 12h）——心跳既不续租也不清除租约，只有再次显式携带 `ttl` 才能改变；非法、非正数或超过 24 小时上限返回 400（MCP 为工具错误）。

页面不可见（`visibilitychange`）时停止心跳，让空闲超时自然生效。

### 6.3.1 租约与 idle_timeout 的优先级

会话的有效回收期限是：

```
expires_at = max(LeaseUntil, LastSeen + idle_timeout)
```

清扫判定从 `now - LastSeen > idle` 扩展为：

```
if now < LeaseUntil:   不回收（哪怕没有任何请求、心跳或流）
else:                 now - LastSeen > idle 才回收
```

即租约期内不因空闲回收，租约到期后回到普通空闲规则。`Occupancy.expires_at` 把调用方自己会话的这个期限返回给客户端（无会话时省略），便于决定何时续租。租约到期后客户端若持续心跳，会话因 `LastSeen` 刷新继续存活，这是「到期后按空闲规则回收」的预期语义；心跳省略 `ttl` 不会把已过期的租约重新套上默认 12h，只有再次显式携带 `ttl` 才会建立新租约。

API token / MCP 控制占用省略 `ttl` 时默认 12 小时（`defaultLeaseTTL`；浏览器/匿名/只读不应用该默认值，仍按 `idle_timeout` 回收），显式传值时上限为 24 小时（`maxLeaseTTL`）：没有上限时，任何能占用设备的身份（包括匿名）都能在 `none` 时把设备钉死到几乎永久，崩溃的 CI 也不会再被空闲清扫兜底；超过上限返回 400。运维估算自动释放时间时必须用 `max(租约截止, LastSeen + idle_timeout)`，`idle_timeout` 只对没有有效租约的会话是上限。

会话有活跃 WebSocket 流（`streams > 0`）时 `expires_at` 会被省略：清扫在流打开期间直接跳过该会话，返回任何截止时间都会误导客户端以为自己即将过期。流关闭后按 `max(LeaseUntil, LastSeen + idle)` 重新给出期限。

### 6.4 释放

| 触发 | 行为 |
|---|---|
| 页面卸载 / `pagehide` | `DELETE .../presence`，最后一个会话离开后进入 10 秒宽限，期间有人进入则取消；若设备上仍有其他身份的观察者，到期只释放离开身份的端口 |
| 空闲超时（10 分钟） | 清扫会话，设备空了立即释放；设备仍被其他身份使用时只关闭超时身份的端口 |
| `DELETE /api/v1/devices/:id/connect` | 释放调用者自己的转发端口，不结束任何会话 |
| 被抢占 | 移除被抢占的控制会话，资源直接移交新控制者；被抢占身份的转发端口立即关闭，不走 10 秒宽限 |
| Slave 掉线 | 释放该 Slave 上次快照中设备的所有会话并关闭 WebSocket；设备条目仍保留用于展示离线状态，心跳或新请求到达时继续按不可用拒绝 |

`onIdle` 调用现有 `deviceManagerInstance.ReleaseDevice(deviceID)`，只关闭 adbkit 的 tcpusb 本地转发端口，不执行 `adb disconnect`。

`deviceCacheManager` 的固定 1 小时超时与缓存 key：

- `presence.enabled=true`：改为长兜底（8 小时），实际释放由 presence 驱动；过期清理前按「设备 + 该缓存条目的身份」查询 `PresenceManager.HasSessions`，该身份仍有会话才续期。另一个身份的观察会话不会让已释放身份的端口无限期存活。
- `presence.enabled=true`：缓存 key 从 deviceID 改为「身份 ID + deviceID」。同一身份重入复用原端口；换一个身份取同一台设备时先释放该设备其它身份的缓存并关闭旧端口，再分配新端口，避免上一个人干扰下一个人。
- 某身份离开但设备仍被其他身份的观察者占用时，`PresenceManager` 按「设备 + 身份」记录宽限；到期后只调用 `deviceCacheManager.ReleaseOwner(deviceID, identityID)` 关闭该身份的端口，另一个身份仍可继续使用。空闲超时删除某身份的最后一个会话时同样只释放该身份的端口。
- 抢占不走宽限：被驱逐身份的会话被移除后立即调用 `ReleaseOwner` 关闭其转发端口，因为它已经失去控制权；10 秒宽限只服务于显式离开时的浏览器刷新。
- 集群代理设备（`device.RemoteDevice`）的 `ReleaseDeviceConnect` 是 slave 的整机 `DELETE /connect`，会驱逐该 slave 设备上的所有使用者。所有按身份释放的路径（`ReleaseOwner`、换人时的 owner 驱逐、缓存过期清理）对这类设备只删除 master 本地缓存、不调用它，整机释放仍交由 `ReleaseDevice`。远端设备的占用只记录在 master：`PUT/DELETE .../presence` 与 `GET/DELETE .../connect` 在 `DeviceRouteMiddleware` 里被拦截，不会把 master 的会话写到 slave。经鉴权隧道或 direct 模式中管理端创建的具名 API Token（admin / user 角色）+ `X-Uiautodev-Presence-Mode: control|readonly` 转发的请求在 slave 上跳过 presence（master 已按真实用户判定），Master 自身的设备内部请求也带该头；`readonly` 让 slave 继续丢弃观察者的输入并拒绝非流式控制请求（403），控制者带 `control`；登录用户的持久化 user Token、observer token、匿名或登录请求伪造该头不生效。slave 的 4xx 原样透传，只有 404 才映射成 `device not found`。
- 缓存的查表/新建、`AcquireDeviceConnect` 和 `ReleaseDeviceConnect` 由同一 deviceID 的 `deviceLocks` 互斥锁串行化，防止换人时的关闭动作与对方进行中的 `/connect` 并发操作 adbkit 字段；`AndroidDevice` 的 adbkit 字段另有互斥锁。锁带引用计数，最后一个使用者退出后从 map 删除，随机 device_id 不会累积锁条目。
- `presence.enabled=false`：保持现有一小时行为和按 deviceID 的缓存，接口不做任何拦截。
- 顺手修复 `deviceCacheItem.deadline` 无锁读写的竞态。

### 6.5 空闲清理

- 清扫协程每 2 秒运行一次，空闲阈值从 AccessConfig 实时读取。
- 会话级判定：`streams > 0` 不回收（此时 `expires_at` 省略，避免报告一个清扫并不执行的期限）；`now < LeaseUntil`（ttl 租约内）不回收；否则 `now - LastSeen > idle` 回收，等价于 `expires_at = max(LeaseUntil, LastSeen + idle)`。
- 清理顺序：过期会话 → 空设备 → 触发 `onIdle` → 清理过期 `evicted` 记录。
- 回调在锁外执行，避免死锁；调用前会在锁内再次确认设备仍然为空，避免刚被重新获取的会话被这次释放连带断开。

### 6.6 CI 流程

CI 不新增端点，复用显式占用接口：

1. `PUT /api/v1/devices/:id/presence` 且 `mode=control` 占用设备；请求带固定 Bearer token，身份会话因此稳定（API token 控制占用默认 12h 租约）。可加 `"ttl":"2h"` 覆盖默认的 12h 租约：租约期内不心跳也不会因 `idle_timeout` 被回收，到期后回到空闲规则；响应的 `expires_at` 是 `max(租约截止, lastSeen + idle_timeout)`，到期前再次带 `ttl` 即续租。
2. `GET /api/v1/devices/:id/connect` 取 adb 地址；占用期间同一身份重复调用返回同一端口（缓存 key 为身份 + deviceID）。
3. 自动化运行期间按小于 `idle_timeout` 的间隔重复 `PUT .../presence` 续期（省略 `ttl` 沿用租约），并放在后台进程里；文档示例用 30s 间隔（对最小 1m 配置也安全）和 `trap ... EXIT` 在成功、失败或取消时停止续期并 `DELETE .../presence`。
4. 完成后 `DELETE .../presence`：最后一个会话离开 10 秒后关闭端口；同一身份在宽限内重入仍复用原端口，换一个身份则关闭旧端口并分配新端口。
5. `DELETE .../connect` 只释放调用者自己的转发端口（例如重置 adb 地址），不结束会话、不影响其他人；集群内部用它释放该 Master 在 Slave 上打开的端点。

## 7. 抢占权限

| 场景 | 结果 |
|---|---|
| 同一身份（包括同一浏览器多标签） | 允许加入，`mine` / `shared` |
| 不同身份，设备空闲 | 直接获得控制权 |
| 不同身份，已被控制，抢占权限 `none` | 返回 423 + `can_takeover=false`；所有身份都不能抢占 |
| 不同身份，已被控制，抢占权限 `admin` 且调用者是管理员 token | 返回 423 + `can_takeover=true`；确认后带 `takeover=true` 重新 PUT，踢掉原控制会话 |
| 不同身份，已被控制，抢占权限 `admin` 且调用者不是管理员 token | 返回 423 + `can_takeover=false`；只能等待或只读观察 |
| 不同身份，已被控制，抢占权限 `all` | 返回 423 + `can_takeover=true`；已填昵称的身份都可以带 `takeover=true` 抢占 |
| 未填昵称的匿名身份请求 `control` | 403 `nickname_required`；隐式请求只按观察者加入 |
| 观察者 | 不参与冲突，任何时候都能加入（开关允许时） |

抢占细节：

- 只驱逐控制会话，观察者保留。
- 被驱逐的会话记录 `evicted`，下一次设备请求返回 409 `preempted` + 抢占者信息。
- 被驱逐会话正在使用的 WS 立即关闭。
- 前端收到 `preempted` 后 toast 提示并返回设备列表。

无排队、无顺位、无通知。

## 8. 观察者模式

### 8.1 进入方式

- 设备列表的主操作按钮跟随占用状态：无人控制或自己控制时显示「控制」；他人控制且 `can_takeover=true` 时显示「抢占设备」，按钮提示说明点击只是进入设备页确认；他人控制且不能抢占时显示置灰的「不可用」，并说明原因。
- 列表上的「抢占设备」只进入设备页，不直接抢占；设备被占用时，弹窗提供「仅观察」/「取消」，「抢占设备」只在 `can_takeover=true` 时出现（抢占权限为 `all`，或为 `admin` 且调用者是管理员 token），点击后才带 `takeover=true` 执行抢占。
- 设备空闲时也可以直接以观察者身份进入（列表上眼睛按钮或设备页 `?mode=readonly`）。
- 控制者可在设备页切换为只读，交出控制权但不断开画面。

### 8.2 权限矩阵

| 接口 | 观察者 | 控制者 |
|---|---|---|
| `GET /devices/:id`、`GET/PUT/DELETE /meta` | ✅ | ✅ |
| `screenshot`、`screens`、`uitree`、`window/size`、`encoders` | ✅ | ✅ |
| `stream/.../scrcpy`、`mjpeg`、`frames` | ✅ 只出画面，注入的输入事件被丢弃 | ✅ |
| `actions/tap`、`long-press`、`swipe`、`press-key`、`input-text`、`clear-text`、`open-url` | ❌ 403 `readonly` | ✅ |
| `POST /shell` | ❌ 403 | ✅ |
| `GET /apps`、`GET /apps/current` | ✅ | ✅ |
| `apps/:id/start`、`apps/:id/stop`、`DELETE /apps/:id`、`POST /apps`（上传安装） | ❌ 403 `readonly` | ✅ |
| `GET /connect` | ❌ 403 | ✅ |
| `/proxy/devices/:id/*` | ❌ 403 | ✅ |
| `DELETE /connect` | ❌ 403 | ✅ |

`allow_observers=false` 时，被占用设备的读接口也返回 423，弹窗只剩抢占/取消。

### 8.3 无会话请求的兜底

| 请求 | 设备空闲 | 设备被他人控制 |
|---|---|---|
| 读接口（已填昵称） | 自动建立 control 会话（兼容插件） | 允许观察时自动建立 readonly 会话，否则 423 |
| 控制接口（已填昵称） | 自动建立 control 会话（兼容旧行为） | 423；抢占必须在占用弹窗里显式确认后再带 `takeover=true`，列表按钮不会隐式抢占 |
| 读/控制接口（未填昵称的匿名） | 只读观察会话 | 只读观察会话（允许观察时） |

普通 `GET /api/v1/devices/:id` 和 `/meta` 属于被动请求：不会自动建立会话（只续期已有会话）。其中 `GET /api/v1/devices/:id` 仍会校验设备是否存在以及集群设备是否可用；`/meta` 跳过这项校验。

## 9. 接口清单

### 9.1 Presence

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/presence` | 全量占用快照 |
| PUT | `/api/v1/presence` | 批量续期/获取，body `{"devices":{"a-1":{"mode":"control","ttl":"2h"}}}` |
| PUT | `/api/v1/devices/:device_id/presence` | 单设备续期/获取，body `{"mode":"control","takeover":false,"ttl":"2h"}` |
| DELETE | `/api/v1/devices/:device_id/presence` | 释放自己的会话 |

`ttl` 为可选的 Go duration 字符串（如 `2h`、`30m`），建立或续签该会话的显式租约；省略时仅 API token / MCP 身份的控制占用且会话从未有过租约时默认建立 12h 租约，已有租约沿用当前租约（过期后回到空闲规则），浏览器/匿名/只读及隐式自动占用不套用默认租约，非法、非正数或超过 24 小时上限返回 400。有活跃 WebSocket 流时 `expires_at` 省略。

响应统一为 `{"devices": {"<id>": Occupancy}}`（单设备接口直接返回 `Occupancy`）。

### 9.2 数据结构

```go
type Occupant struct {
    ID        string    `json:"id"`
    Name      string    `json:"name"`
    Nickname  string    `json:"nickname,omitempty"` // 匿名浏览器选择的昵称
    Email     string    `json:"email,omitempty"`
    AvatarURL string    `json:"avatar_url,omitempty"`
    Anonymous bool      `json:"anonymous"`
    Sessions  int       `json:"sessions"`
    LastSeen  time.Time `json:"last_seen"`
}

type Occupancy struct {
    DeviceID    string         `json:"device_id"`
    State       OccupancyState `json:"state"`
    InUse       bool           `json:"in_use"`
    Mine        bool           `json:"mine"`
    Since       *time.Time     `json:"since,omitempty"`
    Occupants   []Occupant     `json:"occupants,omitempty"`
    Observers   []Occupant     `json:"observers,omitempty"`
    Takeover    TakeoverPolicy `json:"takeover"`
    Policy      TakeoverPolicy `json:"policy"` // 已弃用，镜像 Takeover，保留一个版本
    CanTakeover bool           `json:"can_takeover"`
    CanObserve  bool           `json:"can_observe"`
    Notice      *Notice        `json:"notice,omitempty"`
    ExpiresAt   *time.Time     `json:"expires_at,omitempty"` // 调用方自己会话的 max(租约, lastSeen+idle)；有活跃流时省略
}

type Notice struct {
    Reason string   `json:"reason"` // preempted
    By     Occupant `json:"by"`
    At     time.Time `json:"at"`
}
```

`GET /api/v1/devices` 的每个 `APIDevice` 内嵌 `occupancy`，沿用现有 3 秒轮询，不新增轮询。

### 9.3 错误码

| HTTP | 场景 |
|---|---|
| 401 | `require_identity=true` 且无身份 |
| 403 | 观察者调用控制接口（`readonly`） |
| 409 | 会话已被抢占（`preempted`，带 notice） |
| 423 | 设备被他人控制（`device_busy`，带 Occupancy） |

## 10. 前端设计

### 10.1 身份与头像

- `UserAvatar.svelte`：确定性 identicon，seed = `identity.id`，不请求网络。
  - 5×5 镜像格子，哈希决定图案与颜色，HSL 取色保证暗色模式可读。
  - 反代提供 `avatar_url` 时优先图片，加载失败回退 identicon。
  - 匿名用户各自不同的头像；同一浏览器 cookie 不变则头像稳定。
- `AvatarStack.svelte`：控制者优先、最多 4 个、其余显示 `+N`；`mine` 排最前。
- 角色边框：
  - 控制中：`ring-2 ring-emerald-500 ring-offset-2 ring-offset-background` + 右下角实心圆点；
  - 控制中且是自己：额外显示「我」角标；
  - 观察者：`ring-1 ring-border` 弱化显示。
- 匿名显示名：网页端（只读内嵌页除外）首次打开时强制填写的昵称；未填写的 API/MCP 客户端和只读内嵌页仍是 `Anonymous`。tooltip / 弹窗使用 `<昵称> · 3f2a`（ID 后 4 位）区分。
- `NicknameDialog.svelte`：挂载在根布局，`/api/v1/me` 返回匿名且无 `nickname` 时阻塞页面渲染并弹出不可关闭的昵称窗口；等待 `/me` 最多 5 秒，失败或超时放行。桌面端与只读内嵌页面不弹窗，`?mode=control` 的内嵌页面仍要求昵称。

### 10.2 导航

`AppHeader.svelte` 右侧增加头像 + 名字（窄屏只显示头像），Tooltip 显示邮箱/登录方式，点击菜单：

- 身份信息；
- 退出登录（非匿名身份始终显示，`signout_url` 留空时使用 `/oauth2/sign_out`）。

### 10.3 设备列表

- 新增「状态」列：空闲 / 我 / 共享 / 观察 / Alice 使用中。
- 占用者头像叠层 + 观察者头像 + 眼睛数量。
- 数据来自 `GET /api/v1/devices` 内嵌的 occupancy，不新增请求。

### 10.4 设备详情页

- `DeviceGuard.svelte`：先 `PUT presence`，拿到 `mine/shared` 后才渲染视频流和操作区；`busy` 弹窗，`readonly` 只读，`preempted` 跳转。
- 心跳：可见时每 30 秒一次，隐藏时停止；卸载 / `pagehide` 用 `fetch keepalive` 调 DELETE。
- 观察者模式：顶部黄色提示条，控制按钮统一禁用；可一键“切换为只读”。
- 被抢占：WS 关闭 + 心跳 409 → toast 并返回列表。

### 10.5 多设备页

- 每路画面标题旁显示头像叠层与角色边框。
- 被占用时显示遮罩（`can_takeover` 时提供抢占按钮），不持续拉流。
- 心跳合并为一次批量 `PUT /api/v1/presence`，按设备记住用户选择的模式：观察中的设备继续用 `readonly` 续期，其余设备保持 `control`，避免 30 秒心跳把正在观看的画面换回 `busy` 占位；点开设备时会重新申请 `control`。

### 10.6 前端模块

- `lib/stores/identity.svelte.ts`：`/api/v1/me`、匿名昵称。
- `lib/components/NicknameDialog.svelte`：匿名昵称弹窗。
- `lib/api/api.ts`：`getMe`、`updateNickname`、`putDevicePresence`、`deleteDevicePresence`、`putPresenceBatch`、`getPresence`、`getAccessConfig`、`setAccessConfig`。
- `lib/api/schemas.ts`：枚举数组、`Occupancy`、`Occupant`、`AccessConfig`、`Me`。
- i18n：`en.json` 与 `zh-CN.json` 同步新增 `presence.*`、`access.*`、`me.*`。

## 11. 安全

- 默认只信任本机回环地址的 `X-Forwarded-*`；只有对端 IP 在 `trusted_proxies` 内才解析身份。
- 建议部署方式：uiautodev 只监听 `127.0.0.1`，由 oauth2-proxy 对外。
- `require_identity=true` 时拒绝匿名的 API / 设备流 / 头像请求；恢复方式是编辑 `config.json` 后重启。
- `ua_sid` 只用于区分匿名会话，本身不是认证凭证。
- 设置接口受管理会话保护（`managementAuthMiddleware`），桌面版保持现有的免密行为。
- 配置校验失败不覆盖原配置；写入沿用现有 `0600` 权限。

## 12. 文件改动清单

### 后端

| 文件 | 改动 |
|---|---|
| `webserver/identity.go` | 新增：Identity、cookie、代理头解析、`/api/v1/me` |
| `webserver/presence.go` | 新增：PresenceManager、状态机、清扫、kick |
| `webserver/access_config.go` | 新增：配置读写、校验、枚举定义 |
| `webserver/config.go` | `appConfig.Access`、默认值 |
| `webserver/server.go` | 中间件注册、路由、`APIDevice.occupancy`、去掉写死 1h |
| `webserver/manager.go` | 竞态修复、释放回调、presence 开关下的超时策略 |
| `webserver/auth.go` | 复用 username，避免重复解析 |

### 前端

| 文件 | 改动 |
|---|---|
| `lib/components/UserAvatar.svelte` | 新增 |
| `lib/components/AvatarStack.svelte` | 新增 |
| `lib/components/device/DeviceGuard.svelte` | 新增 |
| `lib/components/device/PresenceBadge.svelte` | 新增 |
| `lib/components/settings/AccessSettings.svelte` | 新增 |
| `AppHeader.svelte` | 头像菜单 |
| `routes/+page.svelte` | 状态列 |
| `routes/device/[id]/+page.svelte` | Guard、心跳、观察者、抢占 |
| `routes/multi-device/*` | 批量心跳、占用遮罩 |
| `routes/config/+page.svelte` | 新增设置章节 |
| `lib/api/api.ts`、`schemas.ts` | 新接口与类型 |
| `lib/i18n/locales/{en,zh-CN}.json` | 文案 |

### 文档

- `AGENTS.md`、`Claude.md`：枚举规则（已完成）。
- `README.md`：oauth2-proxy / nginx auth_request 部署示例、`config.json` 引导配置。

## 13. 实施步骤

1. 枚举 + AccessConfig 持久化 + 设置界面。
2. Identity + `ua_sid` + `/api/v1/me` + 导航头像。
3. PresenceManager：control/readonly 会话、PUT/DELETE 接口、空闲清扫、ReleaseDevice。
4. 设备接口权限矩阵 + `none` / `admin` / `all` + WS 踢出 + preempted 提示。
5. 设备页 DeviceGuard、观察者 UI、列表状态列、多设备页、i18n。
6. README、测试补全、回归检查。

## 14. 测试计划

### 后端

- 身份：
  - 非可信来源的 `X-Forwarded-*` 被忽略；
  - 可信来源正确解析 user/email/groups/avatar；
  - 同一 cookie 匿名身份稳定，不同 cookie 不同身份；
  - 无 cookie 脚本按 IP+UA+Identity 稳定；
  - `require_identity=true` 时匿名 401，带 API token 的请求与静态资源不受影响；
- 占用：
  - 同一身份多会话 `shared`；
  - 不同匿名浏览器冲突；
  - `all` 抢占只驱逐控制会话，观察者保留；
  - `none` 下无法抢占；
  - 409 preempted 记录 2 分钟后清理。
- 权限：
  - 观察者读接口通过；
  - 观察者调用 tap/swipe/shell/connect/proxy 全部 403；
  - `allow_observers=false` 时读接口 423。
- 生命周期：
  - 空闲 10 分钟释放，`ReleaseDevice` 只触发一次；
  - 显式离开 10 秒宽限，期间重连取消释放；
  - `presence.enabled=false` 时保持旧行为。
- 配置：
  - 非法 CIDR / 非法枚举返回 400；
  - 保存后立即生效且写入 `config.json`；
  - 手写配置启动加载成功；
  - 损坏配置回退默认值并记录警告。

### 前端

- `bun run --cwd frontend check`。
- 头像：不同 ID 不同图案、同 ID 稳定、控制者绿框、观察者弱化、`mine` 角标、超过 4 人显示 `+N`。
- 设备页：busy 弹窗、观察者只读、抢占后跳转、隐藏标签页停止心跳。
- 多设备页：批量心跳只发一次请求。

## 15. 默认值与后续可选项

已确定默认值：

- `takeover = all`
- `idle_timeout = 10m`
- `allow_observers = true`
- `presence.enabled = true`
- 释放宽限 10 秒
- 不做排队

后续可考虑（本次不做）：

- 观察者限制人数；
- 抢占历史审计日志；
- 基于可信代理组 / 登录用户的权限（管理员 token 已支持只允许管理员抢占，组/用户维度仍可扩展）；
- 通知渠道接入（邮件 / IM）。

## 16. 实现备注

- 所有新接口沿用现有 `{"code","message","data"}` 响应包裹，`data` 内才是本文档描述的结构。
- `/api/v1/devices/:id/meta` 和普通 `GET /api/v1/devices/:id` 属于被动请求：只在已有会话时续期，不会因为修改备注或设备列表后台读取设备信息而占用设备；设备页仍通过显式 `PUT .../presence` 申请占用。
- 浏览器首次导航（`Accept: text/html`）会生成 32 位随机 `ua_sid` 并写入 cookie；无 cookie 的脚本请求继续按 `IP + User-Agent` 哈希兜底，保证同一脚本身份稳定。
- 空闲超时直接释放设备；只有显式 `DELETE .../presence` 才走 10 秒宽限期。
- MCP 复用 named API token 身份（`token:<id>`，显示名为 token 名称），每个 token 有独立身份；`acquire_device` / `release_device` 工具用于显式申请/释放设备，`acquire_device` 可带 `ttl` 建立与 HTTP API 相同的显式租约（仅控制模式且 API token/MCP 身份省略时对从未有过租约的会话默认 12h；只读观察者不应用默认值，已有租约沿用且过期后回到空闲规则），其他设备工具在读/控制两类上自动申请会话（不带 `ttl`，不套用默认 12h 租约，仍按 `idle_timeout` 回收），语义与 HTTP 一致。旧的全局 `mcp_token`（固定 `mcp:admin` 身份）已由该模型取代。
- 所有 MCP 来源（token、登录、可信代理、匿名）都会把 `identityMiddleware` 解析出的身份写入工具处理器的 context，避免登录/匿名请求绕过占用与只读检查。
