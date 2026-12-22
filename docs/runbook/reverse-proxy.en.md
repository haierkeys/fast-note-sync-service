# Reverse Proxy and Private-Network Access

Language: [简体中文](reverse-proxy.zh-CN.md)

> [!TIP]
> - **For users**: With one public domain, terminate HTTPS in Nginx/Caddy and forward to `127.0.0.1:9000`. Verify `/api/health` and a WebSocket sync before exposing it.
> - **For AI assistants**: Before editing proxy config, confirm the service's actual listen address/port, the network path and proxy IP; preserve WebSocket upgrade headers and disable response buffering. Never write real domains, certificates, Tunnel Tokens, internal addresses or personal deployment details into docs or commits.

The main port (default `:9000`) hosts APIs, WebSocket sync (`/api/user/sync`), and WebGUI/share pages when enabled. Your proxy only needs to forward that port while preserving the original Host; TLS can terminate at the proxy.

## Requirements for the proxy

- Forward `/api` (including WebSocket `/api/user/sync`), `/webgui`, `/share`, `/attachments` (when `attachment-static` is on), static assets and `/oauth/authorize` (when OAuth is on). If you proxy only `/api`, pages need another route.
- `/api/user/sync` needs HTTP/1.1 Upgrade and `Connection: upgrade` plus generous read/write/idle timeouts. The server pings about every 25 seconds and closes after roughly 60 seconds without response; `app.ws-write-timeout` defaults to 10 seconds.
- `/api/mcp/sse`, `/api/mcp/message` and long sync requests need response buffering disabled (Nginx `proxy_buffering off`).
- By default only proxy headers from loopback `127.0.0.1` / `::1` are trusted. If the proxy runs on another host or Docker bridge, set `server.trusted-proxies` to the proxy IP/CIDR the service actually sees; invalid entries abort startup, and **never use `0.0.0.0/0`**.
- Keep the request body limit above the attachment chunk size (default `512KB`, clients may send multiple chunks); the shipped example script uses `50m`. Consider `proxy_max_temp_file_size 0` for SSE and long sync responses.

## Nginx example

The repository ships `scripts/https-nginx-example.conf`, which forwards to the example container name `fast-note-sync-service:9000`. For a local service, change it to `127.0.0.1:9000`. The block below follows that example with your certificate and domain:

```nginx
server {
    listen 443 ssl;
    listen [::]:443 ssl;
    server_name notes.example.com;

    ssl_certificate     /etc/nginx/certs/fullchain.pem;
    ssl_certificate_key /etc/nginx/certs/privkey.pem;

    client_max_body_size 50m;
    proxy_max_temp_file_size 0;

    # Long-lived connections and SSE; shorten only if your network allows it
    proxy_http_version 1.1;
    proxy_read_timeout 3600s;
    proxy_send_timeout 3600s;

    location / {
        proxy_pass http://127.0.0.1:9000;
        proxy_buffering off;
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }

    # Preserve WebSocket upgrade explicitly
    location = /api/user/sync {
        proxy_pass http://127.0.0.1:9000;
        proxy_http_version 1.1;
        proxy_set_header Upgrade $http_upgrade;
        proxy_set_header Connection "upgrade";
        proxy_set_header Host $host;
        proxy_set_header X-Real-IP $remote_addr;
        proxy_set_header X-Forwarded-For $proxy_add_x_forwarded_for;
        proxy_set_header X-Forwarded-Proto $scheme;
    }
}
```

Notes:

- The `proxy_read_timeout` / `proxy_send_timeout 3600s` lines are recommendations for large attachment sync and SSE; the shipped script does not set them. Tune to your network.
- `proxy_buffering off` helps both SSE and long responses and avoids proxy temp-file buffering.
- If the proxy reaches the service by container name, it must share that container network. Across hosts, use a reachable address and update `trusted-proxies`.
- For private-only access, restrict sources with `listen`/`allow`/`deny` or firewall rules instead of exposing to the internet.

## Caddy example (not verified by repository tests)

Caddy obtains/renews certificates automatically and can forward under the same conditions. Treat this as a starting point and test WebSocket, SSE and attachment upload before using it:

```caddyfile
notes.example.com {
    reverse_proxy 127.0.0.1:9000 {
        flush_interval -1
    }
}
```

`flush_interval -1` disables response buffering. Caddy normally forwards Host and WebSocket upgrades, but verify sync, share pages and long MCP requests yourself.

## Separate WebGUI and share ports

`server.webgui-port` and `server.share-port` split pages from the API onto other ports or domains. Separate listeners **serve pages only, not `/api`**.

| Scenario | Settings needed |
| --- | --- |
| Main port only (default) | Nothing extra; pages, API and share links share one origin. |
| Enabling `webgui-port` or `share-port` | Set `server.ext-api-url` to the externally reachable API base URL (for example `https://notes.example.com`). Otherwise the frontend calls its own origin for `/api` and gets 404. |
| Web page and API are cross-origin | List the page's full origin (scheme, host and port, e.g. `https://web.example.com:9001`) in `server.cors-allowed-origins`; `ext-api-url` alone only allows the API origin. |
| Separate share page needing a fixed domain | Set `webgui-port`, `share-port` and `server.share-base-url`; otherwise share links fall back to `ext-api-url`, then to the request scheme+Host (forwarded headers are used only when the proxy is trusted). |

Example (separate WebGUI listener, API remains on port 9000 via the main domain):

```yaml
server:
  http-port: ":9000"
  webgui-port: ":9001"
  ext-api-url: "https://notes.example.com"
  trusted-proxies:
    - "127.0.0.1"
  cors-allowed-origins:
    - "http://127.0.0.1:9001"
```

Visiting `http://127.0.0.1:9001` makes that origin the page origin, while API calls go to `http://127.0.0.1:9000`-equivalent through `ext-api-url`. If you proxy each port under different domains, add the page domain to `cors-allowed-origins`. Ensure both ports are reachable and static assets on the WebGUI port load.

## Built-in Cloudflare Tunnel

Configured by `cloudflare.enabled`, `cloudflare.token` and `cloudflare.log-enabled`:

1. Trigger the Cloudflared download first (WebGUI update page or admin API) and confirm `storage/cloudflared_tunnel/cloudflared` exists and is executable. Download failure returns code 520; a missing binary returns 521 when enabling/updating config.
2. Enter the Tunnel Token and enable it. The process runs `cloudflared tunnel --no-autoupdate run --token <token>`. Keep the token in config only and never commit or log it.
3. With `log-enabled: true`, process output is additionally written to `storage/logs/cloudflared_tunnel.log`. If the binary is corrupt, disable the tunnel, delete the file under `storage/cloudflared_tunnel/` and download again.

Tunnel notes:

- Traffic reaches the service from loopback, which normally matches default `trusted-proxies`. Point the Cloudflare Public Hostname at the correct local port (typically `http://127.0.0.1:9000`).
- Reaching MCP through the tunnel while preserving the public Host may trigger localhost protection. Only set `server.mcp-disable-localhost-protection: true` if the MCP port is not directly reachable by untrusted local clients.
- If frequently changing egress IPs cause IP-restriction failures, set `security.webgui-login-token-bind-ip: false`. Browser UA binding stays active.
- For public use, set `server.ext-api-url` to the public HTTPS hostname.

## Tailscale, private networks and outbound Git sync

- For Tailscale/private-only access, bind the service to loopback or a private/Tailscale address and control access with Tailscale ACLs and host firewalls; do not expose 9000/9001 publicly. If using a local proxy, still forward WebSocket headers and disable buffering.
- When clients use Tailscale HTTPS/MagicDNS or local TLS termination, put the exact client-facing URL into `ext-api-url` and the share base URL.

Git sync URL validation is an application-level guard, not an egress firewall:

- Only `http`, `https`, `ssh`, `git` and scp-like `git@host:path` remotes are accepted; other schemes (including `file`) return business code 512.
- `http/https` checks the hostname and rejects `localhost` as well as IP literals or targets resolving to private/loopback/link-local networks (public IP literals are allowed), with `private network access not allowed for repository URL`. There is no allowlist option.
- Private checks cover loopback, link-local, `10/8`, `172.16/12`, `192.168/16` and `fc00::/7`; `100.64.0.0/10` (common Tailscale range) is not blocked. `ssh`, `git` and scp-like remotes skip this resolution check; enforce egress policy or SSH restrictions if you must forbid internal Git hosts.
- For Git sync failures, codes 510–512 mean missing config, task already running, and URL validation/verification failure.

## Related docs

- [Configuration Reference](configuration.en.md)
- [Troubleshooting](troubleshooting.en.md)
- [Upgrade Guide](upgrade.en.md)
- [MCP OAuth and Stytch Runbook](mcp-oauth-stytch.md)
