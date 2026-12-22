# Troubleshooting and Common Issues

Language: [简体中文](troubleshooting.zh-CN.md)

> [!TIP]
> - **Collect facts first**: server version (`./fast-note-sync-service version` or `data.version` from `/api/health`), time of failure, request path/HTTP status, JSON `code`/`message`, `X-Trace-ID`, and `storage/logs/log.log` around the same time (container logs in Docker). You may temporarily raise `log.level` to `info`/`debug` during diagnosis and restore it afterwards.
> - **Know the response shape**: API business failures usually still return HTTP 200, so read the JSON envelope `{code, status, message, data, details?}`; `details` often explains validation failures. `/api/health` is always HTTP 200—use `code` and `data.status`/`data.database`. Login/WebSocket auth, rate limiting and Cloudflare errors may use real HTTP statuses or challenge headers.
> - **For AI assistants**: inspect config, logs and API responses read-only; never paste keys, tokens, cookies, passwords or full connection strings. If logs do not establish a cause, propose minimal verification steps instead of modifying data or deleting backups.

## Startup failures or unavailable ports

- Config file: confirm the working directory and `-c`; without `-c`, `run` checks `config/config-dev.yaml`, `config.yaml`, `config/config.yaml` in order and creates the default file if absent. The `upgrade` subcommand defaults strictly to `config/config.yaml`.
- Invalid IP/CIDR entries in `trusted-proxies` fail/panic while configuring proxy trust. Keep `[]` or list the exact proxy addresses the service sees; never `0.0.0.0/0`.
- Enabling `oauth` or `oidc` with missing required fields fails config loading/startup; compare with the [Configuration Reference](configuration.en.md) and the respective runbook.
- Database connection failures: check `database` (and `user-database` when its `type` is non-empty) host, port, database name, credentials, permissions and network. External multi-user databases also need permission to create databases/schemas (`user_<uid>` for MySQL, schema `user_<uid>` for PostgreSQL).
- Port conflicts or wrong bind address: inspect `http-port`, `webgui-port`, `share-port`, `private-http-listen`; for Docker check port mappings and volumes.

## 404 after a reverse proxy, sync failures or dropped WebSockets

- Page 404: ensure the proxy forwards `/webgui`, `/` and static assets, and check whether `webgui-port`/`share-port` moved pages off the main port. Separate listeners never serve `/api`.
- Sync/WebSocket failures: Nginx and peers must preserve `Upgrade`/`Connection: upgrade` and allow read/idle timeouts longer than the heartbeat and long operations. The server pings roughly every 25 seconds and closes after about 60 seconds without response; `app.ws-write-timeout` defaults to 10 seconds (explicit 0 disables the app-level write deadline).
- If logs show only the proxy IP or wrong scheme/Host, check `server.trusted-proxies`; `X-Forwarded-*` from untrusted peers is ignored.
- Long responses and MCP SSE hanging: set `proxy_buffering off` (Caddy `flush_interval -1`) and ensure `/api/mcp/sse` and `/api/mcp/message` are forwarded.

## 404 or CORS errors after splitting ports

- With `webgui-port` or `share-port`, set `server.ext-api-url` to the browser-reachable API address; otherwise pages call `/api` on their own origin and get 404 on the separate port.
- When page and API are cross-origin, add the page's full origin (scheme+host+port) to `server.cors-allowed-origins`. `ext-api-url` only infers the API origin for default CORS. Built-in allowances exist for `app://`, `capacitor://` and `/api/health`.
- Wrong share-link host: precedence is `share-base-url` (requires both `webgui-port` and `share-port`) → `ext-api-url` → request scheme and Host.

## Login, registration, tokens and admin

- `307` not signed in, `308` session invalid: missing/invalid/revoked token—sign in again. `310` token expired—sign in again.
- `309` missing user token, `306` token verification failed, `311` token generation failed: check `Authorization: Bearer <token>`, the `Token`/`token` header or `token` query parameter, and that `security.auth-token-key` is stable.
- `312` IP restricted: WebGUI login tokens bind to the issuing IP. Tunnels or changing egress IPs cause failures; after understanding the risk, set `security.webgui-login-token-bind-ip: false`. UA binding remains active.
- `313` UA restricted: WebGUI tokens always bind to the browser User-Agent with no switch. Do not reuse them from another browser/client; sign in again after changing UA.
- `314` client restricted: usually a non-WebGUI client header or manual token hitting `/api/webgui/*`, login/password-change/config APIs guarded by `RequireWebGUI`. Send `X-Client: webgui` (or equivalent query parameter) and use a token obtained through normal WebGUI login.
- `315` scope/permission restricted: token scope, client type or user permissions disallow the action (e.g., insufficient MCP OAuth scope or Git/storage permission).
- `403` user missing, `402` wrong username/password, `404` user exists, `405` email exists: follow the message or use the appropriate login flow.
- `406`/`407` format rules: username normally 3–15 letters/digits/underscores; password follows its own rule. `408`/`409` mean current-password mismatch or password confirmation mismatch.
- `410` registration closed: check `user.register-is-enable` and `user.password-login-is-enable`; also with `user.admin-uid: 0` registration is only allowed while no user exists, so enabling registration alone will not help afterwards. Set an explicit admin UID, then let the admin create users or reopen registration in WebGUI.
- `411` admin required: inspect `user.admin-uid`. `0` treats every signed-in user as an admin; set the real admin UID on public deployments. `412` means local filesystem is disabled or the current user is not an admin.
- `415` password login disabled: `user.password-login-is-enable: false` rejects login, registration and password change APIs; use an enabled OIDC provider or API token. See the [WebGUI OIDC Login Runbook](OIDC.en.md).

## Config changes not taking effect

- The service polls the config about every 5 seconds and tries to rebuild after writes, but not every case reloads reliably. Change ports, database, keys, `webgui-port`/`ext-api-url`, etc. during a maintenance window with a restart, then confirm via startup logs and `/api/health`.
- Verify you edited the file the process actually reads (`-c`, or the first match in lookup order), not another copy; check YAML indentation and duration/size quoting.
- `/api/health` says `unhealthy` while the process is alive: read database errors in logs; check `database` and `user-database`, and that the service user can read/write config, `storage/` and database files.

## Attachments, storage and backups

- `412` local filesystem disabled/non-admin: check `storage.local-fs.is-enable` and `user.admin-uid`.
- `501` storage type disabled: check the matching `is-enable` (`local-fs` or cloud type); `500` config missing, `502` connection test failed—verify WebGUI storage settings and external reachability.
- `461`–`467` attachment upload errors: check chunk size and proxy body limit, `upload-session-timeout`, save directory permissions/space, duplicate names (`467`) and read/move failures.
- `441`–`444` cover existing target note, empty match, invalid regex and invalid path (`..` forbidden); `420`–`423` cover vault missing/existing/invalid type.
- Enabling `storage.local-fs.httpfs-is-enable` exposes `save-path` unauthenticated on the main port; disable it unless intended and review proxy/firewall rules.
- `attachment-static` returns HTTP 404 for every miss (disabled, non-whitelisted uid/vault/extension, missing file). Check exact `allowed-vaults` and lowercase dotted `allowed-types` such as `.png`.
- Backup/sync task codes `491`–`502`: check task existence/enabled state, vault ID, storage ID list and storage configuration.

## Git sync, Cloudflare and MCP/OIDC

- Git codes: `510` missing config, `511` task running, `512` validation/verification failed. For private-network `512`, only `http/https` is resolved and blocked (message `private network access not allowed for repository URL`); `ssh`, `git` and scp-like remotes skip this check, and there is no allowlist option. `100.64.0.0/10` is not blocked.
- Cloudflare: `520` means Cloudflared download failed (check outbound access to GitHub and permissions on `storage/cloudflared_tunnel/`); `521` means binary missing. Before enabling `cloudflare.enabled` or updating via the admin API, trigger the download and confirm `storage/cloudflared_tunnel/cloudflared` is executable; if corrupt, disable, remove it and download again. With `cloudflare.log-enabled: true`, output goes to `storage/logs/cloudflared_tunnel.log`. Never put the Tunnel Token in logs or tickets.
- MCP failures or 401/403: verify `/api/mcp` paths, whether OAuth is enabled, bearer/static token type, CORS origins and localhost protection. See the [MCP OAuth and Stytch Runbook](mcp-oauth-stytch.md). If localhost protection blocks a trusted local proxy/tunnel that preserves a public Host, set `server.mcp-disable-localhost-protection: true` only after confirming the MCP port is not directly reachable by untrusted local clients.
- OIDC login failures or missing buttons: ensure config validation passes, `/api/user/auth/oidc/config` lists providers, and callback URLs match the identity provider. With password login disabled, use an enabled identity provider (related APIs return 415). See the [WebGUI OIDC Login Runbook](OIDC.en.md).

## Too Many Requests (303)

- Rate limits are per route group: `/auth` around 10 req/s (burst 10), `/api/user/login` per client around 1 req/s (burst 5), and `/api/share/verify` plus `/api/share/note` around 1 req/s (burst 10). On `303`, wait and retry, and make sure the proxy forwards real client addresses so all users do not look like one source.
- Sync conflict/stale upload notices are `530` (conflict copy created) and `531` (server already deleted resource; stale upload ignored), not transport errors.

## Error code quick reference

Business `code` values in the JSON envelope (success codes are 1–6; unlisted codes are not defined by this server). HTTP status may still be 200—trust `code` and `message`.

| code | Meaning |
| --- | --- |
| 0 | Failed (generic) |
| 1 | Success |
| 2 | Created |
| 3 | Updated |
| 4 | Deleted |
| 5 | Password changed |
| 6 | No update |
| 300 | Internal server error |
| 301 | Database query failed |
| 302 | Server busy, try again later |
| 303 | Too many requests |
| 304 | API not found |
| 305 | Parameter validation failed |
| 306 | Auth token verification failed |
| 307 | Not signed in |
| 308 | Login session invalid, sign in again |
| 309 | Missing user token |
| 310 | Token expired |
| 311 | Token generation failed |
| 312 | Token IP restriction |
| 313 | Token browser (UA) restriction |
| 314 | Token client restriction |
| 315 | Token scope/permission restriction |
| 400 | User registration failed |
| 401 | User login failed |
| 402 | Wrong username or password |
| 403 | User does not exist |
| 404 | User already exists |
| 405 | Email already exists |
| 406 | Username rule violation (3–15 letters/digits/underscores) |
| 407 | Password rule violation |
| 408 | Current password incorrect |
| 409 | Password confirmation mismatch |
| 410 | Registration closed; configure `config.user.register-is-enable` |
| 411 | Administrator permission required |
| 412 | User local filesystem disabled |
| 413 | User update failed |
| 414 | Cannot block administrator |
| 415 | Password login disabled; use an enabled identity provider |
| 420 | Vault does not exist |
| 421 | Vault already exists |
| 422 | Invalid storage type |
| 423 | Invalid cloud storage type |
| 430 | Note does not exist |
| 431 | Note already exists |
| 432 | Failed to get note |
| 433 | Failed to create/update note |
| 434 | Failed to update note content |
| 435 | Failed to delete note |
| 436 | Failed to list notes |
| 437 | Failed to rename note |
| 438 | Rename target already exists |
| 439 | Failed to sync note |
| 440 | Update check failed |
| 441 | Target note already exists |
| 442 | No matching content |
| 443 | Invalid regular expression |
| 444 | Invalid path (must not contain `..`) |
| 445 | Folder does not exist |
| 446 | Folder already exists |
| 447 | Failed to get folder |
| 448 | Failed to create/update folder |
| 449 | Failed to delete folder |
| 450 | Failed to list folders |
| 451 | Failed to rename folder |
| 455 | Attachment does not exist |
| 456 | Failed to get attachment |
| 457 | Failed to create/update attachment |
| 458 | Failed to update attachment content |
| 459 | Failed to delete attachment |
| 460 | Failed to list attachments |
| 461 | Attachment upload failed |
| 462 | Attachment upload check failed |
| 463 | Upload session not found |
| 464 | File save failed |
| 465 | File move failed |
| 466 | File read failed |
| 467 | File already exists |
| 470 | Config does not exist |
| 471 | Config already exists |
| 472 | Failed to get config |
| 473 | Failed to create/update config |
| 474 | Failed to update config content |
| 475 | Failed to delete config |
| 476 | Failed to list configs |
| 477 | Failed to sync config |
| 478 | Update check failed |
| 479 | Failed to save config |
| 480 | Share link does not exist |
| 481 | Share link expired |
| 482 | Share link revoked |
| 483 | Password required to view |
| 484 | Wrong share password |
| 491 | History record not found |
| 492 | Failed to restore history |
| 493 | Sync/backup task not found |
| 494 | Sync/backup task failed |
| 495 | Unknown sync/backup type |
| 496 | Task ID required |
| 497 | Vault ID required |
| 498 | Invalid storage ID list |
| 499 | Sync/backup task disabled |
| 500 | Storage config not found |
| 501 | Storage type disabled |
| 502 | Storage connection test failed |
| 510 | Git sync config not found |
| 511 | Git sync task already running |
| 512 | Git verification failed |
| 520 | Cloudflared download failed |
| 521 | Cloudflared binary not found; download it first |
| 530 | Sync conflict detected; conflict copy created |
| 531 | Resource already deleted on server; stale upload ignored |

## Related docs

- [Configuration Reference](configuration.en.md)
- [Reverse Proxy and Private-Network Access](reverse-proxy.en.md)
- [Upgrade Guide](upgrade.en.md)
- [WebGUI OIDC Login Runbook](OIDC.en.md) · [MCP OAuth and Stytch Runbook](mcp-oauth-stytch.md)
