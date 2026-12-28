# Configuration Reference

Language: [简体中文](configuration.zh-CN.md)

> [!TIP]
> - **For users**: You do not need to edit every field by hand. Give this page and your deployment setup to an AI assistant and let it read your existing `config.yaml` before proposing changes.
> - **For AI assistants**: Inspect and back up the current file before editing; change only what is needed and do not overwrite unrelated secrets or database settings. Never echo real keys, passwords or tokens into replies, logs, docs or commits. Explain how changes take effect, and ask the user before restarting the service.

This reference is based on version 3.7.0 (`internal/config/*.go`, `internal/app/config.go` and `config/config.yaml`). The **Default** column shows code values when a field is omitted; where the sample `config/config.yaml` explicitly sets a different value (for example `user.register-is-enable`, `log.production`, `ws-parallel-golimit`), your actual file wins. Paths are relative to the service working directory. Duration strings accept `90d`, `1h`, `30s`, etc.; plain integers are seconds. Size strings accept `512KB`, `128MB`, etc.

## Config file lookup, creation and reload

- The `run` command accepts `-c <path>`. Without it, the service looks for `config/config-dev.yaml`, then `config.yaml`, then `config/config.yaml`.
- If none exists, `config/config.yaml` is created from the default template with `security.auth-token-key` replaced by a random value.
- While running, the service polls the active config (about every 5 seconds) and tries to rebuild itself after a write. **Restart in a maintenance window for port, database or key changes**, then confirm through startup logs and `/api/health`; do not assume every setting hot-reloads reliably.
- `config/lastVersion` (the upgrade migration reference, always under `config/` in the working directory) and `.server_uuid` in the config directory are runtime state. Keep them together with the config when backing up or migrating.

## Security checks before deploying

- Generate `security.auth-token-key` with `openssl rand -base64 32`; do not leave the default or an empty value (startup logs warn but continue). Changing it invalidates existing user tokens.
- Set `security.share-token-key` to a separate random value as well; changing it invalidates old share links.
- Token and share-link signatures also mix in a machine identity from the host/container environment. Moving hosts, rebuilding the container environment or losing `.server_uuid` may invalidate existing tokens and share links (see [Troubleshooting](troubleshooting.en.md)).
- Public or multi-user deployments: after registering the first account, set `user.register-is-enable: false` and set `user.admin-uid` to the admin UID (for example `1`). `admin-uid: 0` means **unrestricted admin access** (any signed-in user can call admin APIs and, with local storage, use local-fs), and registration is only allowed while no user exists.
- `server.trusted-proxies` defaults to trusting loopback `127.0.0.1` / `::1` only. If the reverse proxy runs on another address or container network, list the proxy IPs/CIDRs the service actually sees; **never use `0.0.0.0/0`**. Invalid entries abort startup.
- WebGUI login tokens are always bound to the browser User-Agent (no switch); IP binding is on by default. Set `security.webgui-login-token-bind-ip: false` when a tunnel or proxy makes client IPs change often.
- `storage.local-fs.httpfs-is-enable` is off by default; enabling it serves the `save-path` directory without authentication on the main port. Keep it off unless you truly need it.
- `attachment-static` bypasses token auth by design, limited to whitelisted UIDs, vaults and extensions. Verify the exposure and network controls before enabling it.
- `server.mcp-disable-localhost-protection` defaults to `false`. Enable only when a trusted local reverse proxy or Cloudflare Tunnel connects over loopback while preserving the public Host, and the MCP port is not directly reachable by untrusted local clients.
- Keep `server.run-mode: release` in production. `debug` skips WebGUI client checks and registers debug/OpenAPI routes.

## server

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `run-mode` | string | `release` | Runtime mode; use `debug` only temporarily for diagnostics. |
| `http-port` | string | `:9000` | Main HTTP listener (API, WebSocket, plus WebGUI/share pages depending on switches); `:9000` or `IP:port`. |
| `read-timeout` | int | `60` | HTTP read timeout in seconds. |
| `write-timeout` | int | `60` | HTTP write timeout in seconds. |
| `private-http-listen` | string | `""` | Private monitoring listener; exposes `/debug/vars`, `metrics` and, in debug mode, pprof. Keep on loopback/private networks. |
| `mcp-sse-ping-interval` | int | `30` | MCP SSE heartbeat interval in seconds. |
| `mcp-disable-localhost-protection` | bool | `false` | Disable MCP localhost DNS-rebinding protection; only for trusted local proxy/tunnel setups. |
| `webgui-port` | string | `""` | Separate WebGUI listener (for example `:9001`). When set, the main port no longer serves `/webgui/` or `/`; the separate port serves pages and OAuth authorize only, no `/api`. |
| `share-port` | string | `""` | Separate share-page listener. When set, the main port no longer serves `/share/:side/:token`; the separate port serves no `/api`. |
| `share-base-url` | string | `""` | Base URL for share links; takes priority only when `webgui-port`, `share-port` and this value are all set. |
| `ext-api-url` | string | `""` | External API base URL; injected as the web page's `API_URL`, used to infer the same-origin CORS origin when `cors-allowed-origins` is empty, and the second fallback for share links. Set it explicitly for split-port or cross-origin deployments. |
| `cors-allowed-origins` | []string | `[]` | Allowed CORS origins. When empty, only the origin inferred from `ext-api-url` is allowed; list the page origin explicitly for cross-origin frontend/API setups. |
| `trusted-proxies` | []string | `[]` | Trusted proxy IPs/CIDRs; empty trusts only `127.0.0.1` and `::1`. `X-Forwarded-*` is honoured only from these peers; invalid entries abort startup. |
| `custom-response-headers` | map | `{}` | Extra headers on normal responses and WebSocket handshakes, e.g. `X-Frame-Options: DENY`. |

## app

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `default-page-size` | int | `10` | Default list page size. |
| `max-page-size` | int | `100` | Maximum list page size. |
| `default-context-timeout` | int | `60` | API request context timeout in seconds. |
| `temp-path` | string | `storage/temp` | Temporary directory. |
| `is-return-sussess` | bool | `false` | Include success details in responses (key spelling kept for compatibility). |
| `soft-delete-retention-time` | string | `90d` | Soft-deleted data retention; `0` or empty keeps recycle-bin data forever. |
| `sync-log-retention-time` | string | `30d` | Sync log retention. |
| `history-keep-versions` | int | `100` | Version count kept per note when saving history. Explicit `0` disables count-based pruning; WebGUI saves accept only `0` or `≥100`. |
| `history-save-delay` | string | `10s` | History save delay. |
| `upload-session-timeout` | string | `1d` | Attachment upload session lifetime. |
| `file-chunk-size` | string | `512KB` | Attachment chunk size. |
| `download-session-timeout` | string | `1h` | Download session lifetime. |
| `sync-down-chunk-num` | int | `200` | Chunks per down-sync batch. |
| `sync-up-chunk-num` | int | `100` | Chunks per up-sync batch. |
| `pipeline-window-up` | int | `8` | Upload pipeline window (clamped 0–32); `0` falls back to per-batch stop-and-wait. |
| `pipeline-window-down` | int | `4` | Download pipeline window (clamped 0–16); `0` falls back to page-by-page. |
| `worker-pool-max-workers` | int | `100` | Worker pool size. |
| `worker-pool-queue-size` | int | `1000` | Worker pool queue length. |
| `write-queue-capacity` | int | `1000` | Write queue capacity. |
| `write-queue-timeout` | string | `30s` | Write queue wait timeout. |
| `write-queue-idle-time` | string | `10m` | Write queue idle recycle time. |
| `ws-read-max-payload-size` | string | `128MB` | Max WebSocket message read size. |
| `ws-write-max-payload-size` | string | `128MB` | Max WebSocket message write size. |
| `ws-parallel-enabled` | bool | `true` | Enable parallel WebSocket handling. |
| `ws-parallel-golimit` | int | `3` | Parallel worker limit (the sample file sets `5`). |
| `ws-check-utf8-enabled` | bool | `true` | Validate UTF-8 in WebSocket text frames. |
| `ws-compression-enabled` | bool | `true` | Enable WebSocket compression. |
| `ws-compression-level` | int | `1` | Compression level (1–9). |
| `ws-compression-threshold` | int | `512` | Minimum bytes before compressing. |
| `ws-write-timeout` | int | `10` | Application write timeout in seconds; explicit `0` disables it and relies on proxy/connection timeouts. |
| `pull-source` | string | `auto` | Update check / built-in upgrade source: `auto`, `github` or `cnb`. |
| `pull-release-channel` | string | `stable` | Release channel: `stable` or `beta` (code default; not listed in the sample). |
| `fts-bleve-enabled` | bool | `true` | Enable Bleve full-text index. |
| `fts-bleve-store-raw` | bool | `false` | Store raw text in the index (sample also sets `false`; enabling uses more space). |

WebSocket application heartbeats are fixed: a Ping about every 25 seconds and an idle timeout of about 60 seconds without response. There is no separate Ping-interval setting; tune `ws-write-timeout` and reverse-proxy idle/read timeouts instead.

## security

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `auth-token-key` | string | `fast-note-sync-Auth-Token` | User token signing key; replace with `openssl rand -base64 32` in production. Changing it invalidates old tokens. |
| `token-expiry` | string | `365d` | User token lifetime. |
| `share-token-key` | string | `fns` | Share link signing key; set a separate random value. Changing it invalidates old share links. |
| `share-token-expiry` | string | `30d` | Share link lifetime. |
| `webgui-login-token-expiry` | string | `7d` | WebGUI login token lifetime. |
| `webgui-login-token-bind-ip` | bool | `true` | Bind WebGUI login tokens to the issuing client IP; set `false` if a proxy/tunnel changes IPs frequently. UA binding is always on with no switch. |

Runtime note: signatures also mix in a machine identity resolved from the system machine-id, then motherboard serial, then a random UUID in `.server_uuid` under the config directory. Preserve `config/` (including `.server_uuid`) and a similar runtime environment to reduce token invalidation during migration. There is no separate fixed-signing-key option.

## database and user-database

`database` is the main database (users, login state, global/admin settings). `user-database` controls per-user data (vaults, notes, attachments, settings, history).

- If `user-database.type` is **empty, it inherits the `database` connection and type**. A non-empty type switches to the separate `user-database` connection.
- SQLite (inherited or separate) appends `_<key>` to the file path per user, producing files such as `db_user_1.sqlite3`.
- MySQL user isolation creates database `user_<uid>` (`CREATE DATABASE IF NOT EXISTS`, needs create privileges) and ignores `table-prefix`.
- PostgreSQL user isolation creates schema `user_<uid>` (`CREATE SCHEMA IF NOT EXISTS`, needs schema privileges), ignores `table-prefix` and overrides `user-database.schema`.
- The fields below apply to both `database` and `user-database`. When migrating an external database, back up the main database plus every `user_<uid>` database/schema.

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `type` | string | `sqlite` | `sqlite`, `mysql` or `postgres` (alias `postgresql` accepted). |
| `path` | string | `storage/database/db.sqlite3` | SQLite file path. |
| `host` | string | `""` | MySQL/PostgreSQL host. |
| `port` | int | unset (`0`) | MySQL/PostgreSQL port; driver default. |
| `username` | string | `""` | Database user. |
| `password` | string | `""` | Database password. |
| `name` | string | `""` | MySQL/PostgreSQL database name. |
| `ssl-mode` | string | `""` | PostgreSQL SSL mode. |
| `table-prefix` | string | `""` | Table prefix; cleared for isolated user databases. |
| `schema` | string | `""` | PostgreSQL schema (sample `user-database` sets `public`; user isolation always uses `user_<uid>`). |
| `auto-migrate` | bool | `true` | Automatically create tables/add columns on startup. |
| `charset` | string | `""` | MySQL charset (sample comment suggests `utf8mb4`). |
| `parse-time` | bool | `false` | MySQL `parseTime` flag (sample explicitly sets `true`). |
| `max-open-conns` | int | `100` | Max open connections; explicit `0` means unlimited. |
| `max-idle-conns` | int | `10` | Max idle connections; explicit `0` keeps none idle. |
| `conn-max-lifetime` | string | `30m` | Max connection lifetime. |
| `conn-max-idle-time` | string | `10m` | Max connection idle time. |
| `enable-write-queue` | bool | `true` | Enable the async write queue (important for SQLite write concurrency). |
| `max-write-concurrency` | int | `0` | Write concurrency limit; `0` or negative is unlimited and only applies when the write queue is off. |

## log, user and tracer

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `log.level` | string | `warn` | `debug`, `info`, `warn` or `error`; temporarily use `info`/`debug` for diagnostics. |
| `log.file` | string | `storage/logs/log.log` | Service log file. |
| `log.production` | bool | `false` | Emit JSON logs (sample explicitly sets `true`). |
| `user.password-login-is-enable` | bool | `true` | Username/password login, registration and password change; `false` makes those APIs return 415 without affecting OIDC, API tokens or existing tokens. |
| `user.register-is-enable` | bool | `false` | Allow local password registration (sample sets `true`); also requires password login, and with `admin-uid: 0` registration is only possible while no user exists. |
| `user.admin-uid` | int | `0` | Admin UID; `0` means unrestricted admin access (any signed-in user can reach admin APIs, and the admin-only local-fs restriction is relaxed). Non-zero limits admin access to that UID. Set this explicitly on public deployments. |
| `tracer.enabled` | bool | `true` | Enable trace headers. |
| `tracer.header` | string | `X-Trace-ID` | Trace header name used to correlate logs. |

## short-link, storage, git and webgui

`short-link` creates third-party short URLs for WebGUI shares; keep defaults if unused. If used, point it at your own service and key.

| Key | Default | Description |
| --- | --- | --- |
| `short-link.base-url` | `https://sink.cool` | Short-link service URL. |
| `short-link.api-key` | `SinkCool` | Short-link API key. |
| `short-link.password` | `""` | Short-link service password. |
| `short-link.cloaking` | `false` | Hide the destination behind the short link. |
| `storage.local-fs.is-enable` | `false` | Use local filesystem storage for attachments. |
| `storage.local-fs.httpfs-is-enable` | `false` | Serve `save-path` unauthenticated on the main port; enable only for debugging or when exposure is safe. |
| `storage.local-fs.save-path` | `storage/uploads` | Local attachment directory. |
| `storage.aliyun-oss.is-enable` / `aws-s3` / `cloudflare-r2` / `minio` / `webdav` | all `true` | Allow the respective cloud storage type; buckets, endpoints and credentials are configured in WebGUI Storage. |
| `git.name` | `FNS Service` | Commit author name for Git sync. |
| `git.email` | sample address (see `config.yaml`) | Commit author email; replace with a real address for your repository. |
| `webgui.font-set` | `""` | WebGUI font: empty for default, `local` for local fonts, or a font URL. |

Git sync remotes accept only `http`, `https`, `ssh`, `git` (plus common `git@host:repo` syntax). `http/https` remotes that resolve to private networks are rejected; there is no allowlist option. See [Reverse Proxy and Private-Network Access](reverse-proxy.en.md).

## cloudflare

| Key | Type | Default | Description |
| --- | --- | --- | --- |
| `enabled` | bool | `false` | Enable the built-in Cloudflare Tunnel. |
| `token` | string | `""` | Tunnel token; required when enabled. Never put it in docs or logs. |
| `log-enabled` | bool | `false` | Also write tunnel process output to `storage/logs/cloudflared_tunnel.log`. |

The binary lives at `storage/cloudflared_tunnel/cloudflared` and is downloaded from GitHub Releases if missing. Download it before enabling or updating the config; download failures return 520/521. See [Reverse Proxy and Private-Network Access](reverse-proxy.en.md).

## oauth (MCP OAuth)

Protects `/api/mcp`, `/api/mcp/sse` and `/api/mcp/message` as an OAuth resource server. It does not handle WebGUI login. For full setup see [MCP OAuth and Stytch Runbook](mcp-oauth-stytch.md).

| Key | Default | Description |
| --- | --- | --- |
| `oauth.enabled` | `false` | Enable OAuth verification. |
| `oauth.resource` / `jwks-url` / `issuer` | `""` | Required when enabled. |
| `oauth.authorization-servers` | `[]` | At least one entry required when enabled. |
| `oauth.audience` | `[]` | Expected audiences; optional. |
| `oauth.resource-name` | `""` | Resource display name. |
| `oauth.scopes-supported` | 5 default scopes | Empty defaults to `notes:read`, `notes:write`, `files:read`, `files:write`, `vaults:read`. |
| `oauth.required-scopes` | 3 default scopes | Empty defaults to `notes:read`, `files:read`, `vaults:read`. |
| `oauth.allow-static-fns-token` | `true` | With OAuth enabled, still accept static FNS tokens; explicitly `false` accepts only OAuth bearer tokens. |
| `oauth.default-client` / `default-client-name` | `ChatGPT` | Client id/name filled in when the token omits them. |
| `oauth.default-client-version` | `""` | Default client version. |
| `oauth.default-vault-name` | `""` | Default vault when a tool call omits the vault. |
| `oauth.default-fns-scope` | `""` | Preset FNS scope; when non-empty, OAuth metadata returns an empty `scopes_supported`. See the MCP docs when needed. |
| `oauth.subject-mapping.mode` | `email_or_fixed_uid` | `email`, `fixed_uid` or `email_or_fixed_uid`. |
| `oauth.subject-mapping.claim` | `email` | Claim holding the email. |
| `oauth.subject-mapping.fixed-uid` | `0` | FNS UID bound in `fixed_uid` mode. |
| `oauth.stytch.enabled` | `false` | Enable the built-in Stytch authorization page. |
| `oauth.stytch.kind` | `consumer` | `consumer` or `b2b`; `b2b` also needs `organization-id` and `member-id`. |
| `oauth.stytch.domain` / `project-id` / `secret` | `""` | Required when Stytch is enabled. |
| `oauth.stytch.user-id` / `user-id-prefix` | `""` / `fns:` | Optional fixed user id and prefix for generated user ids. |

OAuth-to-FNS scope mapping is fixed: `notes:read` and `vaults:read` → note read (`note_r`), `notes:write` → note write, `files:read` → file read, `files:write` → file write. Unknown scopes are ignored; if none are usable the request fails with insufficient scope. Invalid required fields abort config loading/startup.

## oidc

The sample `config/config.yaml` has no `oidc` section, but the server supports it. Prefer `oidc.providers[]`; legacy top-level single-provider fields are still accepted.

| Key | Default | Description |
| --- | --- | --- |
| `oidc.enabled` | `false` | Enable OIDC login. |
| `oidc.display-name` | `Login with OIDC` | Login button/page label. |
| `oidc.issuer` / `client-id` / `client-secret` / `redirect-url` | `""` | Required when enabled. |
| `oidc.callback-path` | `/api/user/auth/oidc/callback` | Callback path for the default provider. |
| `oidc.scopes` | `openid`, `profile`, `email` | Requested scopes. |
| `oidc.auto-register` | `false` | Auto-create users on first OIDC login. |
| `oidc.user-mapping.subject-claim` / `email-claim` / `username-claim` / `display-name-claim` | `sub` / `email` / `preferred_username` / `name` | Claim mappings. |
| `oidc.providers[].id` | `default` | Provider id matching `^[a-zA-Z0-9_-]+$`, unique. |
| other `oidc.providers[]` fields | as above | Per-provider settings; non-`default` providers default to callback `/api/user/auth/oidc/callback/<id>`. |

For OIDC-only login with password login disabled (`password-login-is-enable: false`), see the [WebGUI OIDC Login Runbook](OIDC.en.md).

## attachment-static

| Key | Default | Description |
| --- | --- | --- |
| `attachment-static.is-enable` | `false` | Enable unauthenticated static attachment access. |
| `attachment-static.allowed-vaults` | `{}` | Allowed `user UID → vault names`, e.g. `"1": ["notes"]`; must be non-empty when enabled. |
| `attachment-static.allowed-types` | `[]` | Allowed extensions, compared lowercase (e.g. `.png`, `.pdf`); must be non-empty when enabled. |

The route is `GET /attachments/:uid/:vault/*filepath`. Disabled, non-whitelisted uid/vault/extension or missing files all return 404; allowed requests skip token auth and serve the file directly. It fits controlled Nginx/Caddy internal access, not direct public exposure.

## Related docs

- [Reverse Proxy and Private-Network Access](reverse-proxy.en.md)
- [Upgrade Guide](upgrade.en.md)
- [Troubleshooting](troubleshooting.en.md)
- [WebGUI OIDC Login Runbook](OIDC.en.md) · [MCP OAuth and Stytch Runbook](mcp-oauth-stytch.md)
