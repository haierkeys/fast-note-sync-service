# 反向代理与内网访问

语言：[English](reverse-proxy.en.md)

> [!TIP]
> - **给用户**：只有一个公网域名时，让 Nginx/Caddy 终止 HTTPS 并转发到本机 `127.0.0.1:9000` 即可；先用 `/api/health` 和 WebSocket 同步验证，再对外开放。
> - **给 AI 助手**：修改代理配置前确认后端实际监听地址和端口、代理到服务的网络路径与代理 IP；保留 WebSocket 升级头并关闭响应缓冲。不要把真实域名证书、Tunnel Token、内网地址或个人部署信息写进文档或提交。

服务端主端口（默认 `:9000`）同时承载 API、WebSocket（`/api/user/sync`）、按开关提供的 WebGUI 与分享页。代理只需把该端口转发出去并保留原始 Host；TLS 在代理层终止。

## 代理必须满足的条件

- 转发 `/api`（含 WebSocket `/api/user/sync`）、`/webgui`、`/share`、`/attachments`（启用 `attachment-static` 时）、静态资源和 `/oauth/authorize`（启用 OAuth 时）。只代理 `/api` 时，网页和分享页需要另外可达。
- `/api/user/sync` 需要 HTTP/1.1 Upgrade 与 `Connection: upgrade`，并设置足够的读写/空闲超时。服务端固定约每 25 秒 Ping、约 60 秒无响应关闭连接；`app.ws-write-timeout` 默认 10 秒。
- `/api/mcp/sse`、`/api/mcp/message` 及同步长请求需要关闭代理响应缓冲（Nginx `proxy_buffering off`）。
- 默认只信任来自回环 `127.0.0.1` / `::1` 的代理头。代理在其它主机或 Docker 网桥时，把 `server.trusted-proxies` 设为服务实际看到的代理 IP/CIDR；格式错误会导致启动失败，**不要填 `0.0.0.0/0`**。
- 请求体上限不要低于附件分块（默认 `512KB`，客户端可能并发多块），示例配置给到 `50m`。SSE/同步长连接可按需设 `proxy_max_temp_file_size 0`。

## Nginx 示例

仓库自带 `scripts/https-nginx-example.conf`，其中上游容器名为 `fast-note-sync-service:9000`。若服务在本机，把上游改为 `127.0.0.1:9000`；下面是按该示例整理的完整结构，证书与域名换成你的实际值。

```nginx
server {
    listen 443 ssl;
    listen [::]:443 ssl;
    server_name notes.example.com;

    ssl_certificate     /etc/nginx/certs/fullchain.pem;
    ssl_certificate_key /etc/nginx/certs/privkey.pem;

    client_max_body_size 50m;
    proxy_max_temp_file_size 0;

    # 长连接与 SSE；单位可调，过短会在同步大附件或空闲时断开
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

    # 显式保留 WebSocket 升级头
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

说明：

- 示例里的 `proxy_read_timeout` / `proxy_send_timeout 3600s` 是针对大附件同步和 SSE 的建议，官方脚本本身未写这两行；按实际网络调整。
- `proxy_buffering off` 不只为了 SSE，也能减少长响应在代理层的临时文件和缓冲延迟。
- 若服务直接以容器名访问，Nginx 也必须位于同一容器网络；跨主机时改为可达地址，并同步配置 `trusted-proxies`。
- 只需要内网访问的部署可以在 `listen`/`allow`/`deny` 或防火墙上限制来源，不必暴露公网。

## Caddy 示例（未在仓库测试中验证）

Caddy 会自动申请并续期证书，可按同样条件转发。下面仅作为起点，请在测试环境确认 WebSocket、SSE 与附件上传正常后再上线：

```caddyfile
notes.example.com {
    reverse_proxy 127.0.0.1:9000 {
        flush_interval -1
    }
}
```

`flush_interval -1` 关闭响应缓冲；Caddy 默认会转发 Host 与 WebSocket 升级，但生产前仍应实测同步、分享和 MCP 长请求。

## 独立 WebGUI 端口与分享端口

`server.webgui-port` 与 `server.share-port` 用于把页面和 API 分到不同监听端口或域名；独立端口**只提供页面，不提供 `/api`**。

| 场景 | 需要设置的项 |
| --- | --- |
| 只开主端口（默认） | 无需额外设置；同一 origin 提供网页、API 和分享页。 |
| 开启 `webgui-port` 或 `share-port` | 设置 `server.ext-api-url` 为外部可访问的 API 基础地址（例如 `https://notes.example.com`）。否则前端默认使用页面自身 origin 请求 API，出现 404。 |
| 网页与 API 跨域 | 在 `server.cors-allowed-origins` 列出网页页面的完整 origin（含协议、主机、端口，例如 `https://web.example.com:9001`）；只设置 `ext-api-url` 只能允许 API 自身的 origin。 |
| 分享页独立且要固定分享域名 | 同时设置 `webgui-port`、`share-port` 和 `server.share-base-url`；否则分享链接回退到 `ext-api-url`，再回退到请求的协议+Host（可信代理时采用转发头）。 |

示例（只拆 WebGUI 端口，API 仍在 9000 并通过主域名访问）：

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

本地浏览器访问 `http://127.0.0.1:9001` 时页面 origin 是 `http://127.0.0.1:9001`，API 请求发往 `ext-api-url` 指向的主端口；若反代给两个端口分配了不同域名，记得把页面域名加入 `cors-allowed-origins`。修改端口后确认防火墙放行，并保持 `webgui-port` 的静态资源可访问。

## 内置 Cloudflare Tunnel

配置在 `cloudflare.enabled`、`cloudflare.token`、`cloudflare.log-enabled`：

1. 先在 WebGUI 更新页或管理接口触发 Cloudflared 下载，确认 `storage/cloudflared_tunnel/cloudflared` 存在且可执行；下载失败会返回业务码 520，未找到二进制为 521，配置启用但二进制不存在时更新接口会直接返回 521。
2. 填入 Tunnel Token 并启用；进程以 `cloudflared tunnel --no-autoupdate run --token <token>` 运行。Token 只写在配置里，不要提交到仓库或写入日志。
3. `log-enabled: true` 时额外输出到 `storage/logs/cloudflared_tunnel.log`。二进制或下载文件损坏时停用隧道、删除 `storage/cloudflared_tunnel/` 下对应文件后重新下载。

使用 Tunnel 时注意：

- 流量从本机回环进入服务，通常符合默认 `trusted-proxies`；在 Cloudflare 端配置的 Public Hostname 应指向正确的本地端口（默认 `http://127.0.0.1:9000`）。
- 通过 Tunnel 访问 MCP 且保留公网 Host 时，可能触发 MCP localhost 保护；仅在确认 MCP 端口不直接暴露给不可信本地客户端后，才可设 `server.mcp-disable-localhost-protection: true`。
- 若客户端出口 IP 经常变化导致登录态报 IP 受限，可设 `security.webgui-login-token-bind-ip: false`；浏览器 UA 绑定始终生效。
- 公网访问建议设置 `server.ext-api-url` 为 Public Hostname，并使用 HTTPS。

## Tailscale、内网与 Git 同步出站

- 只在 Tailscale/内网开放时，优先让服务监听回环或内网/Tailscale 地址，由 Tailscale ACL 和本机防火墙控制来源，不要把 9000/9001 直接暴露公网；若经本机反向代理，仍需转发 WebSocket 头并关闭缓冲。
- 需要 HTTPS 时可让客户端通过 Tailscale MagicDNS/HTTPS 访问，或在本机反代终止 TLS。配置 `ext-api-url` 与分享链接基础地址时使用客户端实际访问的地址。

Git 同步的远端地址校验是应用层限制，不是通用的出网防火墙：

- 只接受 `http`、`https`、`ssh`、`git` 协议及 `git@host:path` 这类 scp-like 地址；其他协议（含 `file`）返回业务码 512。
- `http/https` 会检查主机名并拒绝 `localhost`，以及 IP 字面量或解析结果属于私网/回环/链路本地的目标（公网 IP 字面量允许访问），错误信息为 `private network access not allowed for repository URL`。没有白名单配置项。
- 私网判定覆盖回环、链路本地、`10/8`、`172.16/12`、`192.168/16`、`fc00::/7`；不拦截 `100.64.0.0/10`（Tailscale 常用网段）。`ssh`、`git` 和 scp-like 地址不做本次解析检查；如要禁止访问内网仓库，请在出网策略或 `known_hosts`/SSH 侧另行限制。
- Git 同步失败可先按业务码 510–512 结合日志定位：510 配置不存在，511 任务运行中，512 URL 校验/验证失败。

## 相关文档

- [配置项参考](configuration.zh-CN.md)
- [排错与常见问题](troubleshooting.zh-CN.md)
- [升级指南](upgrade.zh-CN.md)
- [MCP OAuth 与 Stytch 运行手册](mcp-oauth-stytch.zh-CN.md)
