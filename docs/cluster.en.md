# Cluster mode (Master / Slave)

> Full deployment and operations reference.

Every node (`uiautodev-server` and the desktop app) is a master by default. It aggregates the devices of all online slaves and exposes them through its own UI, API, MCP and `adb connect`. A node can also join another master as a slave, so masters can be chained.

Two connection modes are supported:

- **Classic mode**: the slave connects out to the master. Best when the slave is on a private network and the master has a public address.
- **Direct mode**: the master connects to a public slave over HTTP(S) using either the slave's existing API token or Basic Auth. Best when the slave has a public address and the master is on a private network. Direct mode needs no extra startup flags on the slave; the API token takes precedence when both are configured.

## Master

Cluster support is enabled by default on every node, no extra flags needed:

```sh
uiautodev-server -addr :33299 -auth admin:pass
```

The desktop app also embeds a master, but it only listens on `localhost`, so it can only accept slaves on the same machine or reached through a tunnel / port mapping.

Add slaves in the "Remote nodes" section of the Web settings page. Classic mode generates a one-time token (shown only once; the master stores just its hash); direct mode asks for the slave URL and an existing API token from the slave (create it on the slave's Tokens page; the list only reports whether a token is configured, never the plaintext). "Edit" in the node list updates the node name; for direct nodes it also updates the slave URL, API token or Basic Auth credentials. Each node shows its version, device count, and how long ago it was last seen; classic-mode nodes also show the source IP observed by the master (direct-mode URLs already include the address, so it is not repeated).

"Upgrade" in the node list asks the slave to quit so an external supervisor (for example pm2 / supervisor running `npx uiautodev run`) restarts it on the latest release; the node goes offline briefly during the upgrade and reports its new version after reconnecting. Direct-mode upgrades require an admin-role named API token configured on the slave; login sessions (JWT/Basic Auth), persisted user tokens and user/observer API tokens cannot upgrade a node.

By default the master only shows the devices of the slave itself; devices of nodes connected below that slave are not aggregated upwards (to avoid duplicates and loops). To cascade, enable "Include downstream devices" on the slave entry and the master will also show the devices that slave aggregates. Cascading works over multiple levels, but every hop needs it enabled on that node; chains are built from node identities (`cluster.node_id` in `config.json`) for loop detection, so masters connected to each other or forming a cycle never produce duplicate devices.

ADB relay defaults:

- Listens on `0.0.0.0`
- Public host is taken from the request's Host header
- Port range `20000-20100`
- TTL 1 hour (sliding: renewed on each refresh every 5 minutes while active), idle 30 minutes (only applies when there is no active adb connection at all)

Override them in `config.json` only; there are no command line flags:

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

Open the TCP ports in `port_range` in your firewall / security group when deploying, otherwise remote `adb connect` cannot reach the relay.

## Slave (classic mode)

```sh
# Tunnel only (recommended for production, no local HTTP port exposed)
npx uiautodev run -master-url https://master.example.com -token u-xxxxxx-xxxxxxxxxxxxxxxxxxxx -addr ""

# Also keep the local UI for debugging
npx uiautodev run -master-url https://master.example.com -token u-xxxxxx-xxxxxxxxxxxxxxxxxxxx -addr 127.0.0.1:33299
```

- Passing `-master-url` joins the current node to a master as a slave; no separate `-slave` switch is needed.
- After joining, the node is still a master itself, so you can keep adding your own slaves under "Remote nodes" (cascading).
- `-master-url` only accepts an `http://` or `https://` origin; the app appends `/api/v1/cluster/connect` and converts it to `ws/wss`.
- `-name` is optional and defaults to the machine hostname; the node name saved when creating or editing the node under "Remote nodes" on the master takes precedence.
- `-addr ""` means no local HTTP listener at all, tunnel only.
- Prefer the `UIAUTODEV_CLUSTER_TOKEN` environment variable for the token so it does not show up in `ps`.
- Do not use `-auth` when joining an upstream (requests inside the tunnel are authenticated by the master). If the local listener needs auth, run a separate instance or drop `-master-url`.
- Add `-master-insecure` on the slave when the master uses a self-signed certificate.

## Direct mode (master connects to a public slave)

Start the slave as an ordinary service, exposing the default `33299` port, and create an API token on the slave's Tokens page or enable Basic Auth with `-auth` for the master:

```sh
uiautodev-server -addr 0.0.0.0:33299
```

On the master, choose "Master direct" under "Remote nodes" in the Web settings page and fill in:

- The slave address, e.g. `https://slave.example.com:33299`
- Use the form switch to choose API token or Basic Auth: for a token, enter an existing API token on the slave (leave empty when editing a node that already has one to keep it); for Basic Auth, fill in the username and password. When both are provided through the API, the API token takes precedence.
- "Skip TLS certificate verification" when using a self-signed certificate

Notes:

- A slave in direct mode just runs as an ordinary service; no `-master-url` or any cluster flag is needed. When an API token is configured the master calls it with `Authorization: Bearer <token>`; otherwise it uses the configured Basic Auth username / password. The API token takes precedence when both are set.
- The master strips client-supplied `Authorization`, `Cookie` and occupancy mode headers, and sends `X-Uiautodev-Presence-Mode: control|readonly` with token-authenticated forwarded requests and its own internal device calls (`/connect`, MCP, clipboard, location; internal calls default to `control`, read-only contexts use `readonly`). The slave only skips its own presence check for named API tokens created in the management UI (admin / user role) carrying a valid mode header; persisted user tokens (readable via `/api/v1/me`), observer tokens, anonymous and login callers cannot spoof it. In `readonly` mode non-streaming control requests are rejected with 403 and read-only stream input stays blocked.
- The master must be able to reach the slave's `33299` port; the slave firewall only needs to allow the master IP.
- In direct mode all device traffic (device list, operations, screenshots, screen streams, terminal, `/proxy/devices/...`, `adb connect`) is proxied by the master. Remote terminals are available for Android, HarmonyOS and MYT devices; the master rewrites the global device ID to the slave-local ID before forwarding.
- For direct ADB, the master connects to the host from the slave URL on the adbkit port, so the slave firewall must allow the master IP on the adbkit port range (adbkit listens on `:<port>`). If the slave URL goes through a reverse proxy, make sure the adbkit ports of that host are reachable too, or use an address that reaches the slave directly.
- `HTTP` transmits the API token or Basic Auth credentials in plain text; use HTTPS in production (`-tls-addr` / `-tls-cert` / `-tls-key`) or a TLS reverse proxy.
- The slave cannot use `-disable-device-listing`, otherwise the master cannot aggregate its devices.
- A slave can restrict access with `-whitelist-file` / `-blacklist-file` by device ID; the master then only aggregates the permitted devices. On a master, filter remote devices with their global ID `r-<slave>-<local>`.

## Remote adb connect

Calling `GET /api/v1/devices/<remote-id>/connect` on the master returns:

```json
{
  "type": "tcp",
  "transport": "adb",
  "endpoint": "master.example.com:20000"
}
```

`transport` follows the value returned by the slave: `adb` for Android devices, `wda` for physical iOS devices and `devicekit` for simulators; it falls back to `adb` when the slave omits it.

Just connect to the address returned by the master:

```sh
adb connect master.example.com:20000
adb devices
```

Notes:

- ADB over TCP is a plain text protocol; limit exposure with firewalls, `allowed_cidrs` and short TTLs.
- By default `allow_same_ip_only` only allows the source IP that issued the `/connect` request to connect to the relay. Loopback addresses count as the same machine: a request that arrived over `localhost` (`::1`) still passes when adb dials the relay on `127.0.0.1`; non-loopback leases still require an exact IP match. `X-Forwarded-For` / `X-Real-IP` are honored only when the direct peer belongs to `access.auth.trusted_proxies` (loopback by default); for chained trusted proxies the list is walked from the right, skipping trusted hops, and the first untrusted address becomes the client IP. If the reverse proxy is not on the same host (Docker bridge, a separate host, a CDN, ...), have it forward the real client IP and also add its IP/CIDR to `access.auth.trusted_proxies`; otherwise the forwarded headers are ignored and the relay records the proxy's address. Configuration changes apply immediately.
- If the browser and the adb client use different egress IPs, configure `allowed_cidrs` or turn the restriction off.
- If the master sits behind Nginx/Caddy, the reverse proxy only handles HTTPS/WSS; the raw TCP ports of the ADB relay must be opened separately, port 443 alone is not enough.
- When proxying the tunnel with Nginx, support the WebSocket Upgrade header, a long `proxy_read_timeout`, and disable buffering.

## Notes

- The desktop app has a built-in master, but it only listens on `localhost`, so it can reach slaves in direct mode and cannot act as a slave; joining an upstream master requires `uiautodev-server -master-url`.
- Rotating a token or deleting a slave on the master closes the old connection immediately; the slave reconnects automatically (update its config when a new token is issued).
- When a slave goes offline its devices are marked unavailable on the master and refreshed automatically once it reconnects; while offline their cached entries cannot accept new presence sessions, and existing sessions are released immediately so they cannot keep the devices occupied after recovery.

