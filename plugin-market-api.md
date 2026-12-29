# UIAutoDev 插件市场 API

本文档定义插件市场（Plugin Market）的接口契约，分为两层：

- **A. Registry API**：自建插件仓库服务对外提供的接口，App 作为客户端消费。
- **B. App Market API**：App 后端向自身前端暴露的市场接口（前端不直连 Registry）。

Registry 由独立仓库实现，本文档只约束接口，不约束实现。

## 通用约定

- 传输：HTTPS（回环地址允许 HTTP）。
- 编码：UTF-8，JSON 字段使用 `snake_case`。
- 响应信封（与 App 现有 `APIResponse` 一致）：

```json
{ "code": 0, "message": "ok", "data": {} }
```

- `code = 0` 表示成功，非 0 为业务错误，`message` 为可展示的错误信息。
- HTTP 状态码为准，必须与 `code` 保持一致：
  - `200 OK`：读取、更新成功。
  - `201 Created`：创建成功，必须携带 `Location` 头指向新资源。
  - `204 No Content`：删除成功，响应体为空（不套用信封）。
  - `400`：参数错误；`401/403`：鉴权失败；`404`：未找到；`409`：资源冲突；`500`：服务错误。
- 时间戳统一 RFC3339（如 `2026-09-16T10:00:00Z`）。
- 版本号遵循 semver（`MAJOR.MINOR.PATCH`）。
- 资源路径以 `/api/v1/market` 为市场根：
  - `/api/v1/market/plugins`（插件集合）
  - `/api/v1/market/plugins/{plugin_id}/versions`（版本子集合）
  - `/api/v1/market/tags`（标签集合）
  - App 端市场源设置：`/api/v1/settings/market`（本地配置，不属于 Registry 资源）

  与插件管理接口 `/api/v1/plugins/:plugin_id`、静态资源 `/plugins/:id/*` 完全隔离，避免路由歧义。

### ID 规则

- 插件全局唯一 ID 为 `id`，**必须等于插件 `plugin.json` 中的 `id`**。
- App 安装时以 `id` 作为插件目录名，运行时 ID 即目录名，三者必须一致。
- 允许字符：`[a-z0-9_-]` 开头，其余为 `[a-z0-9._-]`；不允许以 `.` 开头（点前缀目录保留给
  内部使用，如安装备份，且不会被插件扫描加载），建议反向域名风格（如 `com.example.foo`）。
- Registry 与 App 都要校验该字符集：App 安装时若 `id` 含非法字符必须直接拒绝
  （返回 `400`），不得静默改名（`sanitizePluginDirName` 仅作为兜底，不改变校验语义）。

---

## A. Registry API

基础路径：`{base}/api/v1/market`

### A1. 插件列表 / 搜索

```
GET {base}/api/v1/market/plugins
```

查询参数：

| 参数 | 类型 | 说明 |
|---|---|---|
| `q` | string? | 关键词，匹配 id/name/description |
| `tag` | string? | 按标签过滤 |
| `platform` | string? | 按平台过滤（`android` / `ios` / `harmony`） |
| `author` | string? | 按作者过滤 |
| `sort` | string? | `updated`(默认) / `downloads` / `name` |
| `page` | int? | 页码，从 1 开始，默认 1 |
| `page_size` | int? | 每页数量，默认 20，上限 100 |

响应 `data`：

```json
{
  "total": 42,
  "page": 1,
  "page_size": 20,
  "items": [ PluginSummary ]
}
```

`PluginSummary`：

| 字段 | 类型 | 说明 |
|---|---|---|
| `id` | string | 全局唯一 ID |
| `name` | string | 显示名称 |
| `author` | string | 作者 |
| `description` | string | 描述 |
| `icon_url` | string? | 图标 URL |
| `homepage` | string? | 主页 |
| `repository` | string? | 源码仓库 |
| `license` | string? | 许可证 |
| `tags` | string[] | 标签 |
| `platforms` | string[] | 支持平台，空表示全平台 |
| `latest_version` | string | 最新版本号 |
| `downloads` | int | 累计下载次数 |
| `price_points` | int | 一次性买断价（点），0 表示免费 |
| `updated_at` | string | 最近更新时间 |
| `official` | bool | 最新版本是否带官方签名（Registry 标注，非本地验签结果） |
| `key_id` | string? | 官方签名使用的公钥 ID |
| `owned` | bool? | 仅当请求携带客户端 token 时返回：当前账号是否已购买 |

价格按插件维度设置，购买一次后该插件的后续版本都可免费安装；改价只影响新买家。

`official` 只是 Registry 的展示元数据，App 的市场列表不会据此显示「官方」徽标，而是显示中性的
「市场标注」；安装后由本地验签决定是否显示官方。

### A2. 插件详情

```
GET {base}/api/v1/market/plugins/{id}
```

响应 `data` 为 `PluginSummary` 全部字段，外加内联的 `versions`（版本子集合的展开形式，
规范入口见 A3 / A4）：

```json
{
  "...": "PluginSummary 字段",
  "versions": [ PluginVersion ]
}
```

`PluginVersion`：

| 字段 | 类型 | 说明 |
|---|---|---|
| `version` | string | 版本号 |
| `sha256` | string | zip 的 SHA-256（十六进制小写） |
| `size` | int | zip 字节数 |
| `price_points` | int | 插件买断价（点），与 `PluginSummary` 一致；0 免费 |
| `min_app_version` | string? | 所需最低 App 版本 |
| `changelog` | string? | 更新日志 |
| `published_at` | string | 发布时间 |
| `download_url` | string | 下载地址（绝对 URL） |
| `official` | bool | 该版本是否带官方签名 |
| `key_id` | string? | 官方签名使用的公钥 ID |
| `signed_at` | string? | 官方签名时间 |
| `owned` | bool? | 仅当请求携带客户端 token 时返回：当前账号是否已购买 |
| `balance` | int? | 仅当请求携带客户端 token 时返回：当前点数余额 |

`versions` 按版本号从新到旧排列。

### A2.1. 官方签名

官方插件包在根目录包含 `signature.json`：

```json
{
  "schema": 1,
  "algorithm": "ed25519",
  "key_id": "uiautodev-2026",
  "plugin_id": "com.example.foo",
  "plugin_version": "1.0.0",
  "signed_at": "2026-12-06T00:00:00Z",
  "files": {
    "plugin.json": "<sha256>",
    "index.html": "<sha256>"
  },
  "signature": "<base64>"
}
```

签名覆盖插件 id、版本、签名元数据以及除 `signature.json` 和系统垃圾文件外的所有普通文件。
客户端用内置公钥验签，并把签名里的 `plugin_id` / `plugin_version` 与安装目录、`plugin.json`
比对，全部一致才算官方；与插件是从市场安装、手动上传还是直接复制目录无关。
签名由 Registry 在发布时生成，`official` / `key_id` 字段只是展示用的元数据，客户端仍须本地验签。
因此市场列表不直接展示「官方」徽标，只显示中性的「市场标注」；安装后以本地验签结果为准。

### A3. 版本列表

```
GET {base}/api/v1/market/plugins/{id}/versions
```

响应 `data`：

```json
{ "total": 3, "items": [ PluginVersion ] }
```

`items` 按版本号从新到旧排列。

### A4. 版本详情

```
GET {base}/api/v1/market/plugins/{id}/versions/{version}
```

响应 `data` 为单个 `PluginVersion`；`{id}` 或 `{version}` 不存在时返回 `404`。

### A5. 下载插件包

```
GET {base}/api/v1/market/plugins/{id}/versions/{version}/download
```

- `{version}` 为 semver 或字面量 `latest`（返回最新版本）。
- 成功返回 `200`，`Content-Type: application/zip`，响应体为 zip 字节流。
- 免费插件保持匿名可下载；`price_points > 0` 的插件必须带
  `Authorization: Bearer {client_token}`：
  - 未带 token → `401`；
  - 未购买 → `402`，`data` 为 `{ "balance": 10, "price_points": 40 }`；
  - 已购买 → 正常返回。

客户端只在下载 URL 与市场源同源时携带 Bearer 凭证：跨域下载地址（CDN）不会收到 token。
因此付费插件必须由 Registry 自己的源提供下载，或改用带签名的临时 URL，不能依赖客户端转发凭证。

响应头：

| 头 | 说明 |
|---|---|
| `Content-Length` | zip 字节数，用于校验 |
| `X-Checksum-Sha256` | zip 的 SHA-256，客户端须与详情中的 `sha256` 比对 |
| `X-Points-Balance` | 当前账号剩余点数（仅在带 token 时返回） |
| `Content-Disposition` | 建议为 `attachment; filename="{id}-{version}.zip"` |

### A5.1. 购买插件（买断）

```
POST {base}/api/v1/market/plugins/{id}/purchases
Authorization: Bearer {client_token}
```

- 免费或已购买：`200`，`data` 为 `{ "plugin_id": "...", "owned": true, "price_points": 0, "balance": N }`。
- 首次购买成功：`201`，扣点并写入 entitlement，`data` 同上（含 `entitlement`）。
- 余额不足：`402`，`data` 为 `{ "balance": 10, "price_points": 40 }`。
- 未携带有效 token：`401`。
- 购买记录按 `(user, plugin)` 维度永久有效，之后该插件所有版本都不再扣点。

客户端安装付费插件时先调用该接口（见 B2），下载接口仍会独立校验所有权。

### A6. 标签列表（用于前端筛选）

```
GET {base}/api/v1/market/tags
```

响应 `data`：

```json
{ "tags": [ { "name": "automation", "count": 12 } ] }
```

### A7. 健康检查

```
GET {base}/healthz
```

返回 `200` 与 `{"status":"ok"}`（不套用业务信封）。

### A8. 发布版本（管理端）

```
POST {base}/api/v1/market/plugins
Authorization: Bearer {admin_token}
Content-Type: multipart/form-data
```

兼容旧发布脚本的别名 `POST {base}/api/v1/market/plugins/{id}/versions`（路径 `{id}` 必须与
`plugin.json` 的 `id` 一致）已标记为 deprecated。

| 表单字段 | 类型 | 说明 |
|---|---|---|
| `file` | file | 插件 zip，根目录须含 `plugin.json`（必填） |
| `changelog` | string? | 该版本更新日志 |
| `min_app_version` | string? | 所需最低 App 版本 |
| `author` | string? | 作者，缺省取 `plugin.json` 或发布者 GitHub 登录名 |
| `tags` | string? | 逗号分隔的标签 |
| `license` | string? | 许可证 |
| `repository` | string? | 源码仓库 |
| `homepage` | string? | 主页 |
| `overwrite` | bool? | 允许覆盖同版本，默认 `false`（冲突时 `409`） |
| `icon` | file? | 插件图标（≤1 MiB，png/jpg/svg/webp/gif） |
| `price_points` | int? | 插件买断价（点），`0` 表示免费；省略则保持当前价格 |

`price_points` 是**插件级**价格：发布新版本时传入会更新整个插件的价格，省略则沿用旧值。
首次发布不传时默认 0（免费）。改价只影响新买家，已购买的账号继续拥有该插件。

服务端职责：解析 `plugin.json`、校验其 `id` 与 `plugin_id`/路径一致、校验 `id` 合法性与
zip-slip、计算 `sha256`、写入存储。插件记录在首个版本发布时隐式创建。

- 成功返回 `201 Created`，`Location: {base}/api/v1/market/plugins/{id}/versions/{version}`。
- 已存在的 `id+version` 默认返回 `409 Conflict`，除非显式允许覆盖。

响应 `data`：`{ "id": "...", "version": "...", "sha256": "...", "official": false }`

### A9. 下架版本（管理端）

```
DELETE {base}/api/v1/market/plugins/{id}/versions/{version}
Authorization: Bearer {admin_token}
```

- 成功返回 `204 No Content`，无响应体。
- `{id}` 或 `{version}` 不存在时返回 `404`。

### A10. 错误响应示例

```json
{ "code": 404, "message": "plugin not found" }
```

`APIResponse.Data` 带 `omitempty`，失败时 `data` 字段会被省略（不是 `null`）。

---

## B. App Market API

基础路径：`/api/v1/market`

除标注外均需管理鉴权（`managementAuthMiddleware`）。

### B1. 市场列表

```
GET /api/v1/market/plugins?q=&tag=&platform=&page=&page_size=
```

- 透传 A1 的查询参数。
- 不缓存，每次请求都实时回源 Registry。
- 后端将 Registry 结果与本地已安装插件合并。

响应 `data`：

```json
{
  "source": "https://get.uiauto.dev",
  "total": 42,
  "page": 1,
  "page_size": 20,
  "balance": 100,
  "items": [ MarketItem ]
}
```

`balance` 仅在已登录市场账号时返回。`MarketItem` = `PluginSummary` 全部字段，外加：

| 字段 | 类型 | 说明 |
|---|---|---|
| `installed` | bool | 是否已安装 |
| `installed_version` | string? | 已安装版本，未安装时为空 |
| `update_available` | bool | 是否有可用更新 |
| `owned` | bool | 当前账号是否已购买（未登录时恒为 false） |

### B2. 一键安装

```
POST /api/v1/market/plugins/{plugin_id}/install
Authorization: Bearer {token}
Content-Type: application/json
```

请求体：

```json
{ "version": "1.2.0" }
```

`version` 省略时安装最新版本。后端职责：

1. 请求 A4 获取该版本 `download_url`、`sha256`、`price_points`、`owned` 与 `min_app_version`。
   若存储的凭证被 Registry 以 `401` 拒绝，客户端清除本地 `market_account` 并用匿名身份重试一次，
   免费插件因此不会被失效凭证挡住。
2. 若 `price_points > 0` 且 `owned == false`，先调用 A5.1 购买；余额不足把 `402`
   原样（带 `balance` / `required`）返回前端。未登录返回 `428`（`reason = login_required`），
   而不是 `401`：`401` 在 App 内表示管理会话过期。
3. 通过 `download_url` 下载 zip 到临时文件（仅同源时带 `Authorization: Bearer {client_token}`，
   跨域 CDN 不转发凭证）。
4. 校验大小（上限 100 MB）与 SHA-256。
5. 校验 `min_app_version` 不高于当前 App 版本，否则返回 `400`（不能只靠前端拦截）。
6. 复用 `extractPluginZip` 解压到临时目录，校验 `plugin.json` 合法（`id` 与路径 `{id}`
   一致、字符集符合 `[a-z0-9._-]`）后，再原子替换到 `<config-dir>/plugins/{id}`；
   解压或校验任一步失败都必须保留原有已安装版本，不得先删旧目录。
7. 若包内存在 `signature.json`，用客户端内置公钥验签，并校验签名里的 `plugin_id` /
   `plugin_version` 与安装 ID、`plugin.json` 一致；签名无效或身份不一致则拒绝安装，无签名或
   未知 `key_id` 允许安装但不显示官方。
8. 记录安装来源与版本到 `config.json` 的 `plugins[<id>]`（`PluginRecord`）。
9. `LoadAll` 重新加载插件。

- 成功返回 `201 Created`，`Location: /api/v1/plugins/{plugin_id}`（指向已安装的插件资源）。
- 目标版本已安装且无需变更时返回 `200`。

响应 `data`：`{ "name": "Foo", "id": "com.example.foo", "version": "1.2.0", "official": true }`

### B3. 读取市场源

```
GET /api/v1/settings/market
```

响应 `data`：

```json
{
  "url": "https://get.uiauto.dev",
  "default_url": "https://get.uiauto.dev",
  "is_custom": false
}
```

- `is_custom`：当前 `url` 是否与 `default_url` 不同。

### B4. 设置市场源

```
PUT /api/v1/settings/market
Authorization: Bearer {token}
Content-Type: application/json
```

请求体：`{ "url": "https://my-mirror.example.com" }`

校验规则（按顺序）：

| # | 条件 | 结果 |
|---|---|---|
| 1 | `url` 为空 | 恢复默认源，允许 |
| 2 | `url == default_url` | 允许 |
| 3 | 非回环且非 `https` | `400` `custom plugin source must use https` |
| 4 | 其余 | 允许并持久化 |

回环地址（`localhost` / `127.0.0.0/8` / `::1`）允许使用 `http`。

响应 `data`：同 B3。

App 设置界面不暴露这个入口：自定义源在 `config.json` 的 `plugin_market_source` 中修改，
界面只展示指向 `default_url` 的官方链接。

---

## C. App 账号与点数

客户端（desktop/server）需要自己的长期凭证才能购买和下载付费插件。浏览器 session
cookie 属于 `get.uiauto.dev` 域且是 HttpOnly，App 后端读不到，因此用设备授权流程发放
独立的客户端 token。

### C1. 设备登录（Registry 侧，裸 JSON 响应，不使用市场信封）

```
POST {base}/api/auth/device/code
```

请求：`{ "client_name": "UIAutoDev Desktop (macOS)", "audience": "desktop" }`

响应：

```json
{
  "device_code": "…",
  "user_code": "ABCD-1234",
  "client_name": "UIAutoDev Desktop (macOS)",
  "audience": "desktop",
  "verification_uri": "https://get.uiauto.dev/device",
  "verification_uri_complete": "https://get.uiauto.dev/device?user_code=ABCD1234",
  "expires_in": 600,
  "interval": 2
}
```

```
GET {base}/api/auth/device/info?user_code=ABCD-1234
```

返回 `{ user_code, client_name, audience, status, expires_at }`；未知或过期返回 `404`。
`status` 为 `pending` / `approved`。

```
POST {base}/api/auth/device/approve      # 仅网页 session（cookie）
{ "user_code": "ABCD-1234" }
```

- `200` `{ "ok": true, "status": "approved" }`；`404` 未知/过期；`409` 已被其他账号授权。

```
POST {base}/api/auth/device/token
{ "device_code": "…" }
```

- 未授权：`{ "status": "pending" }`
- 已授权：一次性返回
  `{ "status": "approved", "token": "uat_…", "token_id": "…", "user": {…}, "points": 100 }`
- 过期/已消费：`{ "status": "expired" }`

`user_code` 不区分大小写和分隔符；有效期 10 分钟，授权成功后 device code 立即失效。

### C2. 客户端凭证管理（Registry 侧）

| 方法 | 路径 | 鉴权 | 说明 |
|---|---|---|---|
| GET | `/api/auth/client-tokens` | 仅 session | 列出已授权设备 |
| DELETE | `/api/auth/client-tokens/{id}` | 仅 session | 吊销某个设备 |
| DELETE | `/api/auth/client-tokens/current` | Bearer | 客户端自己退出 |

- `GET` 返回 `{ "items": [ { "id", "name", "audience", "prefix", "created_at", "last_used_at" } ] }`。
- 服务端只保存 token 的 SHA-256；明文只在发放时返回一次。
- **网页退出（`POST /api/auth/logout`，吊销 session）不影响客户端 token，客户端退出也不影响
  网页 session**；两套凭证互相独立。
- 需要账号的接口（`/api/auth/me`、购买、下载、点数）同时接受 cookie 与
  `Authorization: Bearer uat_…`；管理端点（发布插件）只接受网页 session。

### C3. App 自身账号接口（客户端后端）

全部走客户端管理鉴权（与市场接口一致）。token 只写入客户端 `config.json` 的
`market_account`，任何响应都不包含明文 token。

| 方法 | 路径 | 说明 |
|---|---|---|
| POST | `/api/v1/account/login` | 向 Registry 申请设备码，返回 `user_code` / `verification_uri_complete` / `expires_at` / `interval` |
| GET | `/api/v1/account/login` | 轮询状态：`idle` / `pending` / `approved` / `expired` / `error`；`approved` 时落盘 token |
| DELETE | `/api/v1/account/login` | 取消登录 |
| GET | `/api/v1/account` | 当前账号与缓存的点数；`?refresh=1` 回源 Registry（被吊销时自动清空） |
| POST | `/api/v1/account/logout` | 吊销服务端 token 并清除本地账号 |

`account` 结构：`{ logged_in, user_id?, login?, name?, avatar_url?, points, updated_at? }`。

账号与签发它的市场源绑定（`config.json` 的 `market_account.source`）：当前
`plugin_market_source` 与签发源不一致时，客户端视为未登录，且不会把 token 发给新源；
切回原源可恢复账号。凭证被 Registry 以 `401` 拒绝时客户端会清除本地账号，列表和免费
插件安装退回匿名请求，避免失效凭证拖住公开功能。

### C4. 点数与充值

| 方法 | 路径 | 鉴权 | 说明 |
|---|---|---|---|
| GET | `/api/points/packages` | 公开 | 点数套餐 `{ packages: [{ id, points, price, label, paypal_price }] }` |
| GET | `/api/points/balance` | cookie/Bearer | `{ balance }` |
| GET | `/api/points/ledger` | cookie/Bearer | 收支流水 |
| GET | `/api/points/orders` | 仅 session | 最近的充值订单 |
| POST | `/api/points/orders` | 仅 session | 创建充值订单，返回 EasyPay `pay_data` |
| GET | `/api/points/orders/{trade_no}` | 仅 session | 轮询订单，未收到回调时回查 EasyPay |

充值入口固定在网站 `/points` 页面；客户端只显示余额并提供「去充值」外链。
支付回调按 `trade_no` 幂等加点，重复通知不会重复入账。

### C5. 计费语义

- 价格按插件维度（`price_points`），购买一次后该插件所有版本永久可装，重装不重复扣费。
- 免费插件保持匿名下载，旧版本客户端不受影响。
- 扣费以 Registry 为唯一权威；客户端 UI 的价格/余额提示只是体验优化。
- 客户端错误映射：未登录 → `428`（`reason = login_required`，避免与 `401` 管理会话过期混淆）；
  余额不足 → `402`（`data = { balance, required }`）。

---

## 安全要求

- Registry 读接口公开；发布接口只接受网页 session 且要求管理员账号；客户端凭证不能发布插件。
- App 侧配置的市场源必须 HTTPS（回环除外）；下载包强制校验 `sha256` 与大小上限。
- 客户端 token 只存哈希、可单独吊销，与网页 session 互不影响。
- 扣点以 Registry 为唯一权威：购买与下载都由服务端校验所有权，客户端只做提示。
- Registry 是信任根，索引/包被篡改等同于任意代码执行；官方身份由包内 `signature.json`
  决定，客户端必须本地验签，不能只相信 Registry 返回的 `official` 字段。
- 官方签名私钥只保存在 Registry 服务器；发布 CI 不持有私钥。
- `min_app_version` 高于当前 App 版本时，App 后端拒绝安装并返回 `400`；前端不额外拦截。
- 设备授权码 10 分钟过期且一次性消费；user_code 使用无歧义字符集，授权需登录网页账号。

## 版本与更新语义

- `latest_version` 为 Registry 中最高 semver 版本。
- `update_available` 在 `installed_version < latest_version` 时为 `true`。
- 安装目录名与运行时 ID 恒等于 `id`；更换 `id` 视为新插件，不覆盖旧插件。

## 实现要点

- `ServerConfig` 增加 `Audience` 字段（Wails 桌面端为 `desktop`，独立服务端默认
  `server`）。
- `config.go`：`appConfig` 增加 `PluginMarketSource string`，并以
  `Plugins map[string]PluginRecord` 统一保存每个插件的启用状态与安装信息
  （`enabled` / `version` / `source` / `sha256` / `installed_at`）。`PluginRecord`
  兼容旧配置里的 `plugins` bool 写法；市场安装与本地上传 zip 都写入该记录，卸载时整条删除。
- 新增 `webserver/plugin_market.go`：Registry 客户端（list / versions / download）+
  App 端 handler（list / install / source），并提供 `resolveMarketSource()` 解析市场源；App 在 `server.go` 以 `/api/v1/market` 为根注册
  `GET /plugins`、`POST /plugins/:plugin_id/install`、`GET|PUT /api/v1/settings/market`（均需管理鉴权）。
- 市场的展示元数据（`author` / `tags` / `license` 等）全部来自 Registry 的
  `PluginSummary`，不写入本地 `plugin.json`；`PluginManifest` 字段保持不变。
- 新增 `internal/pluginsign`：验证根目录 `signature.json` 的 Ed25519 签名并比对文件摘要。
  `VerifyDir` 会先把插件目录解析为真实路径，兼容以符号链接安装的插件。安装时签名无效或
  id/version 与清单不一致直接拒绝，列表时重新验证并按文件元数据缓存结果；`PluginInfo` 增加
  `signature` / `key_id` / `source` 字段，`source` 取值 `builtin` / `market` / `user`。
- Registry 在发布时用 `PLUGIN_SIGNING_KEY_PATH` 指向的 Ed25519 私钥签名，写入
  `signature.json` 并重新计算 zip 的 `sha256` / `size`；索引记录 `official` / `key_id` /
  `signed_at`。
- 前端 `api.ts` 增加市场函数（列表 / 安装 / 读取源）；`PluginMarketSettings.svelte` 市场
  区块只读取 `default_url` 展示可跳转的官方链接，不再提供源读写入口，自定义源在
  `config.json` 的 `plugin_market_source` 中修改；`PluginSettings.svelte` 按签名显示官方徽标、
  按安装记录显示来源；i18n 中英文件同步新增 key。
