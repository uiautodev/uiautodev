# 集群模式（Master / Slave）

> 面向部署与运维的完整说明。

每个节点（`uiautodev-server` 和桌面版）默认都是 Master，会聚合所有在线 Slave 的设备，并在自己的界面、API、MCP 和 `adb connect` 中统一暴露。节点同时也可以作为 Slave 接入另一个 Master，因此可以级联组网。

支持两种连接方式：

- **传统模式**：Slave 主动出站连接 Master，适合 Slave 在内网、Master 有公网地址的场景。
- **直连模式**：Master 主动通过 HTTP(S) 连接公网 Slave，适合 Slave 有公网地址、Master 在内网的场景。直连模式支持 Slave 已有的 API Token 或 Basic Auth 二选一，不需要给 Slave 增加任何启动参数；Token 优先。

## Master

所有节点默认开启集群功能，不需要额外参数：

```sh
uiautodev-server -addr :33299 -auth admin:pass
```

桌面版同样内置 Master，但只监听 `localhost`，因此只能接收同机 Slave 或通过隧道/端口映射接入的 Slave。

在 Web 设置页「远程节点」中添加 Slave。传统模式会生成一次性 Token（只显示一次，Master 只保存哈希）；直连模式填写 Slave URL 和 Slave 已有的 API Token（在 Slave 设置页的 Token 页创建，列表只显示是否已配置 Token，不返回明文）。节点列表中的「编辑」可以修改节点名称，直连节点还可以修改 Slave 地址、API Token 或 Basic Auth 凭据；列表会显示节点版本、设备数和相对当前时间多久之前在线，传统模式节点还会显示 Master 观察到的连接来源 IP（直连模式的 URL 已包含地址，不重复显示）。

节点列表的「升级」会让子节点退出，由外部守护进程（例如 pm2 / supervisor 运行的 `npx uiautodev run`）重新拉起并拉取最新版本；升级期间该节点会短暂离线，重启回来后会显示新版本。直连模式的升级请求必须使用配置的 admin 角色具名 API Token；登录会话（JWT/Basic Auth）、用户持久化 Token 以及 user/observer 角色 API Token 都不能升级节点。

默认情况下，Master 只展示 Slave 本机的设备；Slave 自己接的下级节点的设备不会向上聚合（避免重复和环路）。需要级联展示时，在从节点条目上打开「包含下级设备」，Master 就会把该 Slave 聚合到的设备一并展示。级联可以多层，但每一跳都需要在对应从节点上开启；聚合时用节点身份（`config.json` 的 `cluster.node_id`）组成链路做环路检测，互相连接或成环的 Master 不会产生重复设备。

ADB relay 默认使用：

- 监听 `0.0.0.0`
- public host 自动取请求的 Host
- 端口范围 `20000-20100`
- TTL 1 小时（滑动续期，活跃期间每 5 分钟刷新时自动续期），空闲 30 分钟（仅在没有任何活跃 adb 连接时生效）

需要覆盖时只修改 `config.json`，没有对应的命令行参数：

```json
{
  "cluster": {
    "adb_relay": {
      "bind": "0.0.0.0",
      "public_host": "",
      "port_range": [20000, 20100],
      "ttl": "1h",
      "idle_timeout": "30m",
      "allow_same_ip_only": true,
      "allowed_cidrs": []
    }
  }
}
```

部署时需要在防火墙/安全组放行 `port_range` 对应的 TCP 端口，否则远程 `adb connect` 无法连接。

## Slave（传统模式）

```sh
# 仅隧道（推荐生产使用，不开放本地 HTTP 端口）
npx uiautodev run -master-url https://master.example.com -token u-xxxxxx-xxxxxxxxxxxxxxxxxxxx -addr ""

# 同时保留本地 UI，便于调试
npx uiautodev run -master-url https://master.example.com -token u-xxxxxx-xxxxxxxxxxxxxxxxxxxx -addr 127.0.0.1:33299
```

- 指定 `-master-url` 即把当前节点接入为某个 Master 的 Slave，不需要额外的 `-slave` 开关。
- 接入上游之后，当前节点仍然是 Master，可以在本地「远程节点」里继续添加自己的 Slave（级联）。
- `-master-url` 只接受 `http://` 或 `https://` 的 origin；程序自动拼接 `/api/v1/cluster/connect`，并转换成 `ws/wss`。
- `-name` 可省略，默认使用机器 hostname；Master 端「远程节点」中创建或编辑时保存的节点名称优先显示。
- `-addr ""` 表示不启动本地 HTTP listener，只通过隧道服务。
- Token 建议使用 `UIAUTODEV_CLUSTER_TOKEN` 环境变量，避免出现在 `ps` 中。
- 接入上游时不启用 `-auth`（隧道里的请求由 Master 端认证），本地监听如需鉴权请另起实例或去掉 `-master-url`。
- Master 使用自签名证书时，Slave 需要加 `-master-insecure`。

## 直连模式（Master 主动连接公网 Slave）

Slave 按普通服务方式启动，暴露默认 `33299` 端口，并在 Slave 的设置页「Token」中创建 API Token，或使用 `-auth` 开启 Basic Auth 供 Master 使用：

```sh
uiautodev-server -addr 0.0.0.0:33299
```

Master 在 Web 设置页「远程节点」中选择「Master 直连」，填写：

- Slave 地址，例如 `https://slave.example.com:33299`
- 通过表单开关选择 API Token 或 Basic Auth：使用 API Token 时填写 Slave 上已有的 Token（编辑已有带 Token 的节点时留空表示保留原 Token）；使用 Basic Auth 时填写用户名和密码；接口同时提供两者时优先使用 API Token
- 自签名证书时可勾选「跳过 TLS 证书校验」

注意事项：

- 直连模式的 Slave 按普通服务启动即可，不需要 `-master-url` 或任何集群参数。Master 配置了 API Token 时使用 `Authorization: Bearer <token>` 调用 Slave，否则使用配置的 Basic Auth 用户名 / 密码；两者都配置时 Token 优先。
- Master 会清理客户端伪造的 `Authorization`、`Cookie` 和占用模式头，并为带 Token 的直连转发请求以及自身的 `/connect`、MCP、剪贴板、定位等内部设备请求附带 `X-Uiautodev-Presence-Mode: control|readonly`（内部请求默认 `control`，只读上下文为 `readonly`）。Slave 只对管理端创建的具名 API Token（admin / user 角色）且带合法标记的请求跳过本地占用检查；登录用户的 user Token、observer token、匿名或登录请求伪造该头不生效。`readonly` 模式对非流式控制请求同样返回 403，并继续屏蔽只读流的输入。
- Master 需要能访问 Slave 的 `33299` 端口；Slave 防火墙只需放行 Master IP。
- 直连模式下所有设备流量（设备列表、操作、截图、屏幕流、终端、`/proxy/devices/...`、`adb connect`）都由 Master 转发；远端设备的交互式终端对 Android、HarmonyOS 和 MYT 开放，Master 转发前会把全局设备 ID 改写为 Slave 的本地设备 ID。
- 直连 ADB 时，Master 会用 Slave URL 的 host 加上 adbkit 端口去连接，因此 Slave 防火墙需要对 Master IP 放行 adbkit 端口范围（adbkit 监听 `:<port>`）。如果 Slave URL 经过反向代理，请确保该 host 的 adbkit 端口同样可达，或改用能直达 Slave 的地址。
- `HTTP` 会以明文传输 API Token 或 Basic Auth 凭据；生产环境建议使用 HTTPS（`-tls-addr` / `-tls-cert` / `-tls-key`）或 TLS 反向代理。
- Slave 不能使用 `-disable-device-listing`，否则 Master 无法聚合设备。
- Slave 可以用 `-whitelist-file` / `-blacklist-file` 按设备 ID 限制访问，Master 只会聚合到通过名单的设备；Master 端要过滤远端设备时使用全局 ID `r-<slave>-<local>`。

## 远程 adb connect

Master 上调用 `GET /api/v1/devices/<remote-id>/connect` 会返回：

```json
{
  "type": "tcp",
  "transport": "adb",
  "endpoint": "master.example.com:20000"
}
```

`transport` 沿用 Slave 返回的值：Android 设备为 `adb`，iOS 真机为 `wda`、模拟器为 `devicekit`；Slave 未返回时回退为 `adb`。

直接连接 Master 返回的地址即可：

```sh
adb connect master.example.com:20000
adb devices
```

注意：

- ADB over TCP 是明文协议；请通过防火墙、`allowed_cidrs`、短 TTL 控制暴露面。
- 默认 `allow_same_ip_only` 只允许发起 `/connect` 请求的同一来源 IP 连接 relay。回环地址按同一台机器处理：请求经 `localhost`（`::1`）进来、adb 走 `127.0.0.1` 连 relay 也能通过；非回环地址仍然要求精确同 IP。`X-Forwarded-For` / `X-Real-IP` 只有在直连对端属于 `access.auth.trusted_proxies`（默认仅回环）时才会被采信；多级可信反代时从右向左跳过可信代理，取第一个非可信地址作为客户端 IP。反代不在本机时（Docker 网桥、独立主机、CDN 等），除了让反代透传 `X-Forwarded-For` / `X-Real-IP`，还需要把反代的 IP/CIDR 加入 `access.auth.trusted_proxies`，否则转发头会被忽略，relay 会把来源记成反代地址；该配置修改后即时生效。
- 如果浏览器与 adb 客户端出口 IP 不同，请配置 `allowed_cidrs` 或关闭该限制。
- Master 如果部署在 Nginx/Caddy 后面，反向代理只负责 HTTPS/WSS；ADB relay 的原始 TCP 端口需要单独放行，不能只开 443。
- Nginx 代理隧道时需支持 WebSocket Upgrade、较长的 `proxy_read_timeout`，并关闭 buffering。

## 说明

- 桌面端内置 Master，但只监听 `localhost`，因此只能通过直连模式接入 Slave，不能作为 Slave；要让某个节点接入上游 Master，需要使用 `uiautodev-server -master-url`。
- Master 轮换 Token 或删除 Slave 会立即断开旧连接；Slave 会自动重连（使用新 Token 时需要更新配置）。
- Slave 掉线后，其设备会在 Master 上标记为不可用，恢复连接后自动刷新；离线期间不能再为这些缓存设备建立新的占用会话，已有会话也会在掉线时立即释放，避免恢复后仍被旧会话占用。

