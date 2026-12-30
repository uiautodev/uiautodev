# 访问控制与设备占用

多人共用一台服务器时，uiautodev 可以复用第三方认证提供的身份，并显示每台设备的占用者与观察者。设计背景见 [设计文档](design/device-presence-and-auth.md)。

## 身份

身份来源优先级从高到低：

| 来源 | 条件 | 身份 |
|---|---|---|
| API Token | 请求带 `Authorization: Bearer <token>` 或 `?token=<token>` 且命中配置 | 具名 token 为 `token:<id>`（显示名为 token 名称）；用户 token 沿用自己的身份 ID |
| 可信反代头 | 直连对端 IP 在 `access.auth.trusted_proxies` 内 | `proxy:<user>` |
| 内置登录 | `-auth` 的 JWT / Basic Auth 通过 | `login:<username>` |
| 匿名 | 以上都没有 | `anon:<sessionID 前 8 位>` |

匿名身份的 `sessionID` 来源：

| 客户端 | 来源 |
|---|---|
| 浏览器首次导航 | 随机 32 位 `ua_sid` cookie（HttpOnly、SameSite=Lax、HTTPS 时 Secure、1 年） |
| 带 Bearer 的脚本 | `sha256(token)` 前 16 位 |
| 无 cookie 的脚本 | `sha256(IP + User-Agent + 身份 ID)` 前 16 位（匿名请求没有身份，只用 IP + User-Agent） |

- 同一浏览器的多个标签页视为同一个身份。
- 不同浏览器、无痕窗口、清除 cookie 后都会变成新的匿名身份。
- 匿名浏览器首次打开网页时必须先填写昵称（`PATCH /api/v1/me`，body `{"nickname":"Alice"}`），昵称保存在 `ua_nickname` cookie 中（与 `ua_sid` 同寿命），并作为设备占用里显示的名字。昵称去掉首尾空白后为 1–32 个字符，不接受控制字符和不可见字符（Cf/Zl/Zp，如 bidi 覆盖符、零宽字符）。
- 所有身份都可以在右上角头像菜单中上传自定义头像（`PUT /api/v1/me/avatar`，multipart 的 `file` 字段支持 PNG / JPEG / GIF，最大 2 MB、单边不超过 1024 像素；服务端会校验后统一转存为 PNG）。头像文件按身份 ID 的哈希保存在配置目录的 `avatars/` 下，`GET /avatars/:id` 返回图片；`GET /api/v1/me`、设备占用和用户管理列表（`GET /api/v1/users`）中的 `avatar_url` 会优先指向上传的头像并带版本参数，删除（`DELETE /api/v1/me/avatar`）后恢复代理提供的 `X-Forwarded-Avatar` 或前端默认图案。目录最多保留 1024 个头像且总大小不超过 128 MB，超出时淘汰最旧的文件；超过 180 天未更新的头像会在上传时清理。开启 `require_identity=true` 后匿名的头像上传、删除和读取请求都返回 401。
- 内嵌页面 `/device/<id>/embed` 默认只读（或显式 `?mode=readonly`），不弹昵称窗口；`?mode=control` 能控制设备，仍按匿名身份要求填写昵称。
- 只有直连对端 IP 在可信代理列表内时才会解析 `X-Forwarded-*` / `X-Auth-Request-*` 头，默认只信任本机回环地址（`127.0.0.1/32`、`::1/128`）。
- 兜底会话把身份算进 hash：经同一反代或同一台机器访问的两个登录用户即使 IP 和 User-Agent 相同，也不会共用 presence 会话。
- `require_identity=true` 时匿名的 API / 设备流 / 头像（`/avatars/`）请求返回 401；`/api/v1/me` 与前端静态资源不受影响，携带有效 API token 的请求视为已登录身份。

支持的请求头：`X-Forwarded-User` / `X-Auth-Request-User`（必需其一）、`X-Forwarded-Email` / `X-Auth-Request-Email`、`X-Forwarded-Preferred-Username`、`X-Forwarded-Groups`、`X-Forwarded-Avatar`。

## 配置

桌面端（Wails）是单用户客户端，始终关闭设备占用，设置页也不显示占用相关选项；下面的占用配置只对单独部署的 server 生效，桌面端会保留但忽略这些值。

设置页「访问与占用」可直接修改，也可以提前手写 `config.json`（手工修改后需要重启）：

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

| 字段 | 默认值 | 说明 |
|---|---|---|
| `trusted_proxies` | `["127.0.0.1/32", "::1/128"]` | 可信代理 IP 或 CIDR，每项一个；显式写 `[]` 表示不信任任何代理 |
| `require_identity` | `false` | 无身份时拒绝 API / 设备流 / 头像请求 |
| `signout_url` | `"/oauth2/sign_out"` | 导航头像菜单始终显示「退出登录」；留空时使用默认值 `/oauth2/sign_out` |
| `presence.enabled` | `true` | 是否启用设备占用管理（桌面端始终视为 `false`） |
| `presence.takeover` | `all` | `none` 禁止抢占；`admin` 仅允许管理员 token 抢占；`all` 允许所有身份抢占 |
| `presence.idle_timeout` | `10m` | 空闲释放时间：`1m` / `5m` / `10m` / `30m` / `1h` |
| `presence.allow_observers` | `true` | 是否允许其他用户以只读方式加入 |

旧版本使用 `presence.conflict_policy`（只有 `exclusive` / `preempt` 两个取值，默认 `preempt`）。读取时仍兼容，并按下表映射；下次保存后会改写为 `presence.takeover`。这不是纯改名：

| 旧取值 | 新取值 | 权限变化 |
|---|---|---|
| `exclusive` | `admin` | 旧版管理员 token 不受全局策略限制、始终可以抢占；`admin` 保留这一豁免，其他身份仍然不能抢占。 |
| `preempt` | `all` | 旧版浏览器、可信代理和匿名身份可以抢占，但 `user` token 永远不能；`all` 允许包括 `user` token 在内的所有身份在显式 `takeover=true` 时抢占。这是有意的扩权。 |

升级提示：旧默认值就是 `preempt`，所以从旧版本升级后 `presence.takeover` 默认为 `all`，`user` token 也会获得显式抢占能力。如果不希望 `user` token 抢占，请在升级后显式把 `presence.takeover` 设为 `admin`（仅管理员可抢占）或 `none`（谁都不能抢占）；`admin` 同时会禁止浏览器和匿名身份的抢占。

非法或拼错的 `takeover`（例如 `adminn`、空字符串）不会回落到最宽松的 `all`，而是按 `none` 处理并记录一条警告，避免手写配置的一个笔误把设备开放给所有人抢占。

缺失的字段取默认值，显式写出的值（包括 `false`）优先。因此只写 `access.auth`（上面的 oauth2-proxy 示例）时占用功能仍然开启。

## 设备占用

| 状态 | 含义 |
|---|---|
| `free` | 无人控制、无人观察 |
| `mine` | 我是唯一控制者 |
| `shared` | 我所在的身份有多个控制会话 |
| `readonly` | 我是观察者 |
| `busy` | 他人控制中 |
| `preempted` | 我的会话刚被抢占 |

设备列表的主操作按钮跟随占用状态：无人控制或自己控制时显示「使用」；他人控制且当前身份可以抢占时显示「抢占设备」，按钮提示说明点击只是进入设备页、由占用弹窗确认后再抢占；他人控制且不能抢占时按钮置灰并显示「不可用」，悬停或键盘聚焦可看到无法抢占的说明。`allow_observers=true` 时，他人控制下仍可用「查看」进入只读模式。

占用响应里的抢占策略字段已从 `policy` 改名为 `takeover`；为兼容旧客户端，响应同时保留一个已弃用的 `policy` 别名（值与 `takeover` 相同），将在后续版本移除。HTTP 错误响应、MCP 工具错误和快照使用同一份 `Occupancy` 结构。

分享会话：

- 申请占用后地址栏就是 `/device/s-<session_id>` 这样的会话链接，它就是一张**凭证**：拿到链接的人（包括匿名、没有昵称的访客）打开后直接进入同一个会话，按申请人的模式使用设备（control 分享等于把设备操作、终端、文件读写和 `/proxy` 都交给对方），不会弹出填写昵称的对话框，也不会在占用列表里多出一个占用者。访客的占用响应带 `shared: true`，前端据此隐藏只有申请者能用的操作。
- 只有申请者本人能通过会话接口修改会话（切换 `control`/`readonly`、`takeover` 或更新 `ttl`）或结束会话；非申请者的“离开”只退出查看、不会停用设备，最后一个查看者离开后仍按 10 秒宽限期回收。`DELETE .../connect` 只释放调用者自己的转发端口（例如 adb connect 地址），不结束会话、也不影响其他人。MCP 的 `session_id` 仍只对申请者有效，不随链接共享。
- 会话所有权绑定在当前身份（浏览器 cookie 或 token）上：换浏览器、清 cookie 或换 token 后，原来的申请人也会变成普通访客。访客的请求、心跳和订阅都会刷新会话活跃时间，因此分享出去后可以由查看者维持会话；申请者可以随时从设备列表“停用”结束它。
- 抢占策略仍独立于分享：`presence.takeover` 允许的身份可以按原有规则抢占设备，抢占会结束当前会话（链接随之失效）。
- 申请者能在设备页看到谁正在通过分享查看：占用响应新增 `shared_viewers`（当前通过会话事件流订阅该链接的访客，按身份聚合，含昵称/头像），界面在占用徽标旁显示“通过分享查看”的人数与头像，访客加入或离开都会实时更新（不需要刷新）；访客自己的页面不会显示这份列表。访客不是设备占用者，因此不会出现在 `occupants`/`observers` 里，也不影响抢占和空闲回收规则。
- 把链接发给不信任的人等于把设备交给对方，转发前请确认；会话被抢占、释放或空闲回收后链接立即失效（打开只显示“会话已结束”）。

续期与释放：

- HTTP 请求、心跳 `PUT /api/v1/devices/:id/presence` 都会刷新 `LastSeen`。
- 只有当前存在的设备才能建立新的占用会话：设备页首次请求、单个/批量 `PUT .../presence` 和 MCP `acquire_device` 都会在创建会话前校验设备，不存在的设备返回 404 `device_not_found`。集群设备还要求所属 Slave 在线且设备本身可用，Master 缓存里保留的离线子节点设备同样返回 404，不会因为快照还存在就被重新占用。Slave 掉线时 Master 会立即释放其缓存设备上的已有会话并关闭对应 WebSocket，打开的设备页不能再通过心跳续期；Slave 恢复后由后续请求重新建立。枚举设备失败（adb/usbmuxd/hdc 或 master 快照）返回 503 `device_inventory_unavailable`，不与“设备不存在”混淆。本地设备或在线集群设备上的已有会话心跳仍不做完整校验，平台列表暂时失败时不会误释放正在使用的设备。
- 正在传输的 WebSocket 流（`scrcpy` / `frames`）注册期间不参与空闲回收：持续出画面但没有 HTTP 请求也算活跃；流断开时刷新 `LastSeen`。
- 空闲超过 `idle_timeout` 后自动释放，并关闭 uiautodev 自己开启的本地转发端口（Android 的 adbkit 或 iOS 的 WDA/devicekit 转发端口；不执行 `adb disconnect`）。集群设备的 Slave 掉线时立即释放，不等待空闲或租约到期。
- 显式租约 `ttl`：`PUT .../presence`（或 MCP `acquire_device`）带 `"ttl":"2h"` 这类 Go duration 字符串，即为本次会话建立/续租一个租约。租约期内**不会因空闲被回收**——即使一个请求都不发；租约到期后恢复按 `lastSeen + idle_timeout` 的空闲规则回收。会话的有效期限等价于 `expires_at = max(租约截止时间, lastSeen + idle_timeout)`，并把 `expires_at` 返回给调用方（无会话时省略；会话有活跃 WebSocket 流时也省略，因为流打开期间本就不会被回收）。省略 `ttl`（或传空字符串）时，只有 **API token / MCP 身份的控制占用**在会话从未有过租约（新建会话或此前未设置过 `ttl`）时默认建立 12 小时租约；已有租约的会话沿用当前租约（即使租约已过期也不会被心跳重置为 12h）：心跳既不会续租也不会清除租约；只有再次显式带 `ttl` 才能改变。浏览器 cookie、可信代理、登录和匿名身份，以及只读观察者（`mode=observe`/`readonly`）不应用默认租约，仍按 `idle_timeout` 回收；页面每 30 秒的心跳不会把会话钉住 12 小时。`ttl` 上限为 24 小时，非法、非正数或超过上限都返回 400。
- 占用会话会持久化到 `config.json` 同目录下的 `sessions.json`（权限 0600；建立、释放、切换模式等结构性变更立即落盘，只有 `last_seen` 心跳最多落后 1 秒，从面板退出或进程正常结束时还会再写一次；被 SIGTERM/SIGKILL 直接终止时最多少个 1 秒内的 `last_seen`，结构性变更已立即落盘）：重启服务端后，仍在租约或 `idle_timeout` 内的会话、会话 ID、模式、身份和 `expires_at` 都会恢复，不用重新点「使用」。恢复的会话保留原有的空闲/租约规则，超过期限的会话在启动后的第一次巡检就回收；停机期间被吊销的 token、被删除的登录用户不会带回会话，被降级为 `observer` 的身份只保留只读会话，被抢占或释放的会话也不会回来。关闭占用（`Presence.Enabled=false`，包括桌面端）时会删除这个文件，之后重新打开占用不会恢复关闭前的旧会话。同一台机器上跑多个服务端时请用 `-config-dir` 隔离，否则它们会共用并互相覆盖这份占用记录。
- 页面卸载时 `DELETE .../presence` 释放会话，最后一个会话离开后有 10 秒宽限期；如果同设备上还有别的身份在观察，宽限到期只关闭离开身份的转发端口，不会断开仍在使用的观察者。释放会同时关闭该会话的 WebSocket 流。
- 设备列表操作列在持有控制会话（`mine` / `shared`）时显示「停用」按钮：直接调用 `DELETE .../presence` 释放当前会话，仅在状态为 `mine` 时就地清空该行占用，`shared` 保留原状态等待服务端推送。只读、被他人占用或桌面端无占用时不显示。释放失败时保留当前页面并提示错误。设备页头部不再显示「停用」按钮，返回设备列表或关闭页面时由页面卸载释放会话。
- `GET /api/v1/devices/:id/connect` 的转发端口按「身份 + 设备」缓存：同一身份重入复用同一端口，换一个身份取设备会先关闭上一个人的端口并分配新端口。
- 设备仍被该身份的会话占用时，即使超过设备缓存的 8 小时兜底时间也不会关闭转发端口，地址在会话期间保持不变；另一个身份（例如观察者）的会话不会延长已释放身份的端口，也不会阻止该身份的端口在宽限期后被关闭。
- `DELETE /api/v1/devices/:id/connect` 只释放调用者自己缓存的转发端口（Android 的 adbkit 或 iOS 的 WDA/devicekit 端口），会话和其他人的端口都不受影响；再次 `GET .../connect` 会得到新地址。集群内部用它释放 Slave 上该 Master 打开的端点：Master 上的 adb relay 按设备共享，所以对集群远端设备调用它会关闭这台设备共享的 relay（占用会话仍然保留）。
- `/api/v1/devices/:id/meta` 和普通 `GET /api/v1/devices/:id` 属于被动请求：只续期已有会话，不会因为修改备注或设备列表后台读取设备信息而占用设备；设备页仍通过显式 `PUT .../presence` 申请占用。

抢占权限：

| 场景 | 结果 |
|---|---|
| 同一身份 | 直接加入，`mine` / `shared` |
| 设备空闲 | 直接获得控制权 |
| 已被控制，`none` | 423，`can_takeover=false`，所有身份都不能抢占 |
| 已被控制，`admin`，调用者为管理员 token | 423，`can_takeover=true`；带 `takeover=true` 可驱逐其他控制会话 |
| 已被控制，`admin`，调用者为 `user` token、浏览器登录、可信代理或已填昵称的匿名身份 | 423，`can_takeover=false`，只能等待或只读观察 |
| 已被控制，`all`，已填昵称的身份 | 423，`can_takeover=true`；带 `takeover=true` 可抢占（管理员 token 的控制请求会直接抢占） |
| 观察者 | 不参与冲突，`allow_observers=true` 时随时加入 |

匿名（未填昵称）的调用者不能通过 HTTP 占用设备：

- 显式 `PUT .../presence`（单个或批量）请求 `control` 返回 403 `nickname_required`，`takeover=true` 也一样被拒。
- 隐式的设备请求（打开设备页、拉流）不会建立控制会话，只按观察者处理（`allow_observers=true` 时），占用列表里仍显示 `Anonymous`。
- 网页端在填完昵称后即可正常占用；API 调用方应改用 Bearer token 身份。
- MCP 的 HTTP/SSE transport 直接禁止匿名身份（需要 API token、登录或可信代理，见下文 MCP 一节）；独立的 stdio MCP Server（`npx -y uiautodev mcp`）不走 HTTP，匿名本机用户仍可使用。

抢占后，被驱逐的会话下一次请求返回 409 `preempted`（保留 2 分钟），其 WebSocket 会以 4001 关闭码断开；其转发端口会立即关闭，被驱逐方不能再通过 adb 继续操作设备。10 秒宽限只用于显式 `DELETE .../presence`，避免浏览器刷新导致端口变化。

## CI 中使用设备

CI 里用「显式占用 + 定时续期 + 显式释放」三个已有接口即可，不需要新增端点。所有请求带同一个 `Authorization: Bearer <token>`，服务端会把它哈希成稳定的会话身份，这样每次请求都落在同一个占用会话上。

```bash
set -euo pipefail
BASE=https://uiautodev.example.com
DEVICE=a-1234567890
TOKEN=your-ci-token

# 1. 占用设备并声明租约；被他人控制时返回 423，可带 takeover:true 抢占。
#    ttl 是显式租约（API token 控制占用省略时默认 12h）：租约期内即使
#    不心跳也不会因 idle_timeout 被回收，到期后按 lastSeen + idle_timeout 的空闲规则回收。
curl -fsS -X PUT "$BASE/api/v1/devices/$DEVICE/presence" \
  -H "Authorization: Bearer $TOKEN" \
  -H 'Content-Type: application/json' \
  -d '{"mode":"control","ttl":"2h"}'

# 2. 取设备转发地址（Android 为 adb，iOS 为 WDA/devicekit）；占用期间同一身份重复调用会返回同一个端口
curl -fsS "$BASE/api/v1/devices/$DEVICE/connect" \
  -H "Authorization: Bearer $TOKEN"

# 3. 后台续期；间隔必须小于 presence.idle_timeout（默认 10m，最小 1m）。
#    这里用 30s，即使配置成 1m 也不会在两次续期之间被回收。
#    省略 ttl 即沿用第 1 步的租约：心跳不会延长也不会清除它。
RENEW_INTERVAL=30
( while sleep "$RENEW_INTERVAL"; do
    curl -fsS -X PUT "$BASE/api/v1/devices/$DEVICE/presence" \
      -H "Authorization: Bearer $TOKEN" \
      -H 'Content-Type: application/json' \
      -d '{"mode":"control"}' >/dev/null || exit 1
  done ) &
RENEW_PID=$!
trap 'kill "$RENEW_PID" 2>/dev/null || true
      wait "$RENEW_PID" 2>/dev/null || true
      curl -fsS -X DELETE "$BASE/api/v1/devices/$DEVICE/presence" \
        -H "Authorization: Bearer $TOKEN" >/dev/null || true' EXIT

# 4. 在这里运行自动化任务；正常退出、报错或被取消时 trap 都会停止续期并释放。
#    最后一个会话离开 10 秒后关闭转发端口。
# your-ci-command
```

注意事项：

- 没有任何有效租约时（隐式占用、页面占用、只读观察者或从未申请），`idle_timeout` 仍是资源上限：超过该时间没有任何请求、心跳或 WebSocket 流，会话会被回收，端口随之关闭。续期间隔必须小于该值（默认 `10m`；示例的 30s 对最小 `1m` 配置也安全）。申请了 `ttl` 租约（或 API token / MCP 控制占用的默认 12h 租约）后以租约为准：租约期内即使完全没有请求也不会回收。
- `ttl` 本身有 24 小时上限（超过返回 400），但租约仍然可以远长于 `idle_timeout`。API token / MCP 控制占用省略 `ttl` 时默认建立 12 小时租约；运维估算设备何时自动释放时，要按 `max(租约截止, lastSeen + idle_timeout)` 计算，而不是只看 `idle_timeout`。
- 需要自定义占用时长时用 `ttl` 声明显式租约（API token / MCP 控制占用省略即默认 12h）：租约期内不因空闲回收，租约到期后回到空闲规则。会话的 `expires_at = max(租约截止, lastSeen + idle_timeout)`，占用响应会返回它（会话有活跃 WebSocket 流时省略），客户端可以在到期前再次带 `ttl` 续租。租约到期后客户端仍在心跳时，会话按 `lastSeen + idle_timeout` 继续存活，这是预期语义。
- `GET /connect` 的端口绑定到调用者身份。同一身份在 10 秒宽限期内重入仍拿到原端口；换一个身份取同一台设备会关闭上一个人的端口并分配新端口，避免两人互相干扰。
- CI 结束时请用 `DELETE .../presence` 退出自己的会话；`DELETE .../connect` 只关闭自己的调试端口，可以随时用来重置 adb 连接地址，不会影响其他人的会话。
- 进程崩溃或没发 `DELETE` 时，有租约的占用要等到 `max(租约截止, lastSeen + idle_timeout)` 才回收（API token / MCP 控制占用默认带 12 小时租约，显式 `ttl` 按该值）；页面占用、隐式自动占用、只读观察者以及从未有过租约的会话仍只等 `idle_timeout`。也可由其他用户按抢占权限抢占。
- 默认 12h 租约只作用于显式占用接口（`PUT .../presence`、`PUT /api/v1/presence`、MCP `acquire_device`）的 API token / MCP 控制请求；其他 MCP 工具隐式自动占用和 HTTP 被动自动占用不套用默认租约，仍按 `idle_timeout` 回收。

## 观察者权限

| 接口 | 观察者 | 控制者 |
|---|---|---|
| 设备信息、`/meta`、截图、screens、uitree、window/size、encoders、apps 列表、clipboard GET、`GET .../settings` | ✅ | ✅ |
| `stream/.../scrcpy`、`mjpeg`、`frames` | ✅ 只出画面，注入的输入事件被服务端丢弃 | ✅ |
| `actions/*`、`shell`、`GET/DELETE connect`、clipboard PUT、location PUT/DELETE、`PATCH .../settings`、apps start/stop/uninstall、`POST apps`（上传安装包） | ❌ 403 `readonly` | ✅ |
| `/proxy/devices/:id/*` | ❌ 403 `readonly` | ✅ |

`allow_observers=false` 时，被占用设备的读接口也返回 423。

观察者的只读在服务端生效，而不只依赖前端 `control=false`：`scrcpy` 与 `frames` 是双向 WebSocket，服务端会丢弃观察者发来的输入消息，所以观察者无法通过该连接操作设备。

## API Token

Token 代表一个使用者身份，既可以调用 MCP，也可以调用其他 API。

- 已登录用户（可信代理 / 内置登录，不含匿名）首次访问时自动生成个人 Token，写入 `user.json`（格式为 `{"version":1,"users":{...}}`，按身份 ID 索引，字段可向后扩展）。点击右上角头像可在下拉菜单中复制自己的 Token。
- 设置页「Token」列出全部登录用户，支持按名称、ID、邮箱搜索，调整身份（`admin` / `user` / `observer`）和重置 Token；也可以创建具名 API Token、调整身份、重置或删除。token 由服务端生成（`ua-` 前缀）。
- `observer` 身份只读：只能查看设备，不能控制或抢占设备；即使在允许所有人抢占时也不会获得控制权。
- 已登录用户打开 MCP 页面默认使用自己的 Token；匿名用户回退到设置页的具名 API Token。
- 调用 API 使用 `Authorization: Bearer <token>`；MCP 客户端还可以在 `/mcp/*` 地址后追加 `?token=<token>`。query 形式不接受用于其他 API，避免 token 进入反代日志或浏览器历史。具名 token 命中后身份为 `token:<id>`；用户 token 命中后沿用登录用户的身份 ID，Web 与 MCP 的占用和显示名一致。
- `admin` token 在抢占权限为 `admin` 和 `all` 时可以抢占使用中的设备，`none` 下不能。即使先以只读观察者加入，后续控制请求也会在允许时升级并抢占。
- `user` token、浏览器登录、可信代理和匿名身份只在抢占权限为 `all` 时可以抢占（`user` token 和只读观察者需要显式 `takeover=true`）；`admin` 和 `none` 下都不能抢占，只能等待或只读观察。
- 具名 token 以明文保存在 `config.json` 的 `api_tokens` 中，与旧的 `mcp_token` 一致；登录用户 token 保存在 `user.json`。启动时旧的 `mcp_token` 会迁移为名为 `MCP` 的管理员 token 并清空旧字段；手工修改后下一次请求即生效，无需重启。
- `GET/POST /api/v1/tokens`、`PATCH /api/v1/tokens/:token_id`、`PUT /api/v1/tokens/:token_id/token`、`DELETE /api/v1/tokens/:token_id` 以及 `GET /api/v1/users`、`PATCH /api/v1/users/:user_id`、`PUT /api/v1/users/:user_id/token` 受管理密码保护；创建和重置时服务端生成 token。

## MCP

MCP 复用同一套 API token 身份，占用与冲突规则和 Web 端一致。

- `list_devices()`：无参数，返回范围由传输决定，名字本身不承诺“全部设备”。HTTP/SSE MCP（token、登录、匿名身份都一样）只返回自己已经 `acquire_device` 的设备（含 `session_id`、`mode`、`expires_at`），不会暴露其余设备列表；stdio MCP Server 返回本节点当前可见的全部设备（其中已申请的设备同时带上会话信息）。旧名 `list_available_devices` 暂时作为 deprecated 别名保留，行为与 `list_devices` 相同，后续版本移除。
- 读类工具（`screenshot`、`dump_xml`、`get_device_info` 等）自动申请：空闲时控制，被占用时观察。
- 控制类工具（`tap`、`swipe`、`shell`、`app_start` 等）必须有控制权；观察者返回 `readonly`，他人控制返回 `device_busy`（抢占权限为 `admin`/`all` 时管理员 token 会直接抢占并升级只读会话；其他身份只有在 `all` 时通过显式 `acquire_device(takeover=true)` 抢占）。
- `acquire_device(device_id, mode=control|readonly, takeover=false, ttl=<Go duration>)`：显式申请设备；`takeover=true` 在管理员 token 且抢占权限为 `admin` 或 `all` 时生效，其他身份仅在 `all` 时生效。可选 `ttl`（如 `"2h"`，上限 24 小时）建立/续签显式租约：租约期内不因空闲回收，到期后按空闲规则回收；省略 `ttl` 时，仅控制模式且调用方为 API token / MCP 身份、会话从未有过租约时默认建立 12h 租约，已有租约沿用当前租约（过期后回到空闲规则）；只读模式和匿名/登录/代理身份不应用默认租约，其他工具隐式自动占用仍按 `idle_timeout` 回收，非法取值返回工具错误。
- `release_device(device_id)`：释放当前 MCP 会话对设备的占用。
- 设备环境控制工具：`set_location` / `clear_location`，以及 `set_language` / `set_country` / `set_timezone`。它们都是控制类工具，会复用占用检查。定位支持 Android 模拟器、华为 CPH 云手机、iOS 模拟器/真机/vphone 和 MYT 云手机（华为 CPH 云手机通过向 `/data/gps/fifo` 注入 `longitude=...:latitude=...` 生效（只写 GPS 字段，海拔可选，基站/WiFi 字段由设备自行处理）；Android 模拟器、华为 CPH 云手机与 MYT 不支持清除定位；iOS 真机定位不依赖 WDA，iOS 27+ 走原生控制定位、iOS 17–26 走 RSD 隧道 instruments、iOS 16 及以下走 lockdown simlocation，仅支持经纬度，传入 altitude 返回不支持错误（HTTP 接口为 400），清除失败会返回错误且下一次请求会重新建连重试）；语言支持 Android 模拟器、iOS 模拟器和华为 CPH 云手机（走 `am update-config --locale`），国家和时区目前仅支持 Android 模拟器，其他平台返回不支持。模拟器上的语言、国家和时区改动可能需要重启应用或重启设备后生效。
- 设备动作工具：`open_url(session_id, url)` 在设备上打开 http/https 链接，支持 Android、MYT 云手机、iOS 模拟器和 vphone（通过 vphoned 的 `apps.open_url`），物理 iOS 真机及其他平台返回不支持。它也是控制类工具，只读会话调用会返回 `readonly`。
- 元素定位与手势：`list_elements_on_screen` 为每个元素返回 `@eN` 引用（text 输出首列，json 输出的 `ref` 字段）；`tap`、`double_tap`、`long_press` 和 `drag` 都可传 `ref` 直接按元素操作（`drag` 的 `ref` 是起点），与坐标同时传入时 `ref` 优先。引用属于单个会话，只对最近一次列表有效，且已是设备像素，不能和 `width/height` 一起使用（同时传返回错误）；屏幕变化后需要重新列表，否则引用会沿用上次列表里计算出的坐标。
- 输入工具：`fill_text` 先清空焦点输入框再输入新值（`text` 传空字符串等价于清空）；`input_text(submit=true)` 输入完成后按回车提交（搜索框、登录表单）。
- `clipboard(action=read|write, text)` 读写设备剪贴板文本，Android 和鸿蒙支持，iOS 与 demo 设备返回不支持；图片剪贴板只返回类型、MIME 和字节数，不内联图片数据。
- `app_install(path|url)` 安装应用：`path` 是 uiautodev 服务端主机上的安装包路径，**只允许 stdio MCP Server 使用**；HTTP/SSE（包括本机同址的 streamable HTTP）一律拒绝 `path`，防止持 token 的远程调用方读取服务端磁盘上的任意文件，远程请用 `url`，由服务端下载后安装（扩展名按平台补齐：`.apk` 为 Android/MYT、`.hap` 为鸿蒙、`.ipa` 为 iOS；非公网地址会被拒绝，下载与安装受 15 分钟工具超时约束）。`path` 和 `url` 必须二选一。需要由客户端上传自己的文件或跟踪下载/安装进度时，用 HTTP 接口 `POST /api/v1/devices/{device_id}/apps`：multipart 上传 `file`，或 JSON `{"url": "https://..."}`（异步任务）。`app_uninstall(app_id)` 卸载应用，两者都是控制类工具。
- `batch_commands(commands=[{tool, arguments, delayMs}], delayMs)` 在一次 MCP 往返里按顺序执行多个工具，每步自动注入同一个 `session_id`（步骤里传别的 `session_id` 会报错），每步仍走相同的占用/只读/超时检查；某步失败即停止，返回带 `completed` / `failed_step` 的结果并把整体标记为错误。它本身是控制类工具，只读会话不能调用（只读请求请直接调用读类工具）。为安全起见不允许嵌套 `batch_commands`，也不允许把 `acquire_device`、`release_device`、`list_devices` 或 `list_available_devices` 作为步骤；所有步骤在开始执行前先一次性校验格式、工具名和会话，非法步骤会使整批直接报错而不执行任何步骤；单批最多 50 步，单步 `delayMs` 上限 10 秒。
- 每个 token 有独立身份和名称，可以在占用列表里区分是谁在使用设备。

MCP 客户端可在地址后追加 `?token=<token>`，或发送 `Authorization: Bearer <token>`（同时存在时以 Bearer 为准）。**匿名身份不能使用 HTTP/SSE MCP**：即使没有配置任何 API token，没有 token 的 MCP 请求也必须带登录身份（`-auth` 或可信代理），否则返回 401；只有独立的 stdio MCP Server（`npx -y uiautodev mcp`）不经过 HTTP，仍可匿名在本机使用。`/mcp/tools` 的工具元数据始终公开，启用 `-auth` 时也不需要登录。

## 接口与错误码

| 方法 | 路径 | 说明 |
|---|---|---|
| GET | `/api/v1/me` | 当前身份 |
| PUT/DELETE | `/api/v1/me/avatar` | 上传 / 删除当前身份的自定义头像 |
| GET | `/avatars/:id` | 读取某个身份上传的头像图片（受 `require_identity` 保护） |
| GET/POST | `/api/v1/tokens` | 列出 / 创建 API token（管理密码保护） |
| PATCH | `/api/v1/tokens/:token_id` | 修改 API token 身份（管理密码保护） |
| PUT | `/api/v1/tokens/:token_id/token` | 重置 API token（管理密码保护） |
| DELETE | `/api/v1/tokens/:token_id` | 删除 API token（管理密码保护） |
| GET | `/api/v1/users` | 列出登录用户 Token，可用 `?q=` 过滤（管理密码保护） |
| PATCH | `/api/v1/users/:user_id` | 修改登录用户身份（管理密码保护） |
| PUT | `/api/v1/users/:user_id/token` | 重置登录用户 Token（管理密码保护） |
| GET/PUT | `/api/v1/settings/access` | 读取/保存配置（管理密码保护） |
| GET/PUT | `/api/v1/presence` | 全量占用快照 / 批量续期（每台设备可带 `ttl`） |
| PUT/DELETE | `/api/v1/devices/:id/presence` | 单设备续期（可带 `ttl` 租约）/ 释放 |
| GET | `/api/v1/devices/:id/connect` | 取设备转发地址（Android 为 adb，iOS 为 WDA/devicekit，占用期间同一身份不变） |
| DELETE | `/api/v1/devices/:id/connect` | 释放调用者自己的转发端口，不影响会话和其他人 |

### 集群中的远端设备

远端设备（ID 形如 `r-<slave>-<local>`）的占用由 master 负责，slave 只执行 API：

- `PUT/DELETE .../presence`、`GET/DELETE .../connect` 命中远端设备时，占用会话始终记录在 master 上，不再转发给 slave。因此 `DELETE .../presence` 会立即释放 master 侧会话，不会像以前那样被转发到 slave 而让占用一直悬挂到 `idle_timeout`。
- slave 只信任经过鉴权隧道的转发请求（push 模式），或使用管理端创建的具名 API Token（admin / user 角色，`Authorization: Bearer <token>`）且带有 `X-Uiautodev-Presence-Mode: control|readonly` 的 direct 模式请求（包括 Master 自身的 `/connect`、MCP、剪贴板、定位等内部设备请求）；这类请求会跳过 slave 自身的占用检查，因为 master 已经按真实用户判定过占用。登录用户的持久化 user Token 可从 `/api/v1/me` 读取，与 observer token、匿名、登录身份一样伪造该头不会跳过检查。
- 为了让远端观察者仍然只读，master 会为转发请求带 `X-Uiautodev-Presence-Mode: readonly`，slave 的流处理器据此丢弃输入，且非流式控制请求会直接返回 403 `readonly`；控制者的请求带 `control` 且保持可写。direct 模式下 Master 清除客户端伪造的认证头与 Cookie，并使用配置的 API Token 或 Basic Auth（Token 优先）。
- slave 返回的 4xx 会原样透传（例如 423 `device_busy` 带 Occupancy），只有真正的 404 才会变成 `device not found`，避免把占用冲突误报成"设备不存在"。
- direct 模式使用 slave 已有的 API Token 时不再需要关闭 `presence.enabled`；只配置 Basic Auth 的节点仍会执行 slave 本地占用检查。

`GET /api/v1/settings/access` 返回的是存储值（包括 `presence.enabled`），不代表当前进程实际生效的配置；桌面端会忽略它，并以 `GET /api/v1/me` 的 `presence_enabled=false` 为准。桌面端的 presence 写入接口都是 no-op：单设备和批量续期返回 `free`，快照为空，`DELETE` 不会释放会话。

| HTTP | 场景 |
|---|---|
| 401 | `require_identity=true` 且匿名的 API / 设备流 / 头像请求 |
| 403 | 观察者调用控制接口（`readonly`）；未填昵称的匿名调用者请求占用（`nickname_required`） |
| 409 | 会话已被抢占（`preempted`，带 notice） |
| 423 | 设备被他人控制（`device_busy`，带 Occupancy） |

## oauth2-proxy 部署示例

建议 uiautodev 只监听 `127.0.0.1`，由 oauth2-proxy 对外提供认证并转发身份头：

```nginx
location / {
    auth_request /oauth2/auth;
    auth_request_set $user   $upstream_http_x_auth_request_user;
    auth_request_set $email  $upstream_http_x_auth_request_email;
    auth_request_set $name   $upstream_http_x_auth_request_preferred_username;
    proxy_set_header X-Forwarded-User  $user;
    proxy_set_header X-Forwarded-Email $email;
    proxy_set_header X-Forwarded-Preferred-Username $name;
    proxy_pass http://127.0.0.1:33299;
}
```

对应配置：

```json
{ "access": { "auth": { "trusted_proxies": ["127.0.0.1/32"] } } }
```
