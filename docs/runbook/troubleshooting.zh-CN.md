# 排错与常见问题

语言：[English](troubleshooting.en.md)

> [!TIP]
> - **先收集信息**：服务版本（`./fast-note-sync-service version` 或 `/api/health` 的 `data.version`）、出错时间、请求路径与 HTTP 状态、JSON 中的 `code`/`message`、`X-Trace-ID`，以及同时间的 `storage/logs/log.log`（Docker 中为容器日志）。排障时可临时把 `log.level` 调到 `info` 或 `debug`，完成后改回。
> - **注意响应格式**：API 业务失败通常仍返回 HTTP 200，必须看 JSON 信封 `{code, status, message, data, details?}`；`details` 可能含具体校验原因。`/api/health` 永远 HTTP 200，以 `code` 和 `data.status`/`data.database` 判断健康。登录/WebSocket 鉴权、限流和 Cloudflare 等部分错误可能返回真实 HTTP 状态或挑战头。
> - **给 AI 助手**：只读检查配置、日志与接口响应；不要把密钥、Token、Cookie、密码或完整连接串贴出来。无法从日志明确原因时，先提出最小验证步骤，不要直接修改数据或删除备份。

## 启动失败或端口不可用

- 配置文件名：确认启动目录和 `-c` 指向正确；`run` 未指定时按 `config/config-dev.yaml` → `config.yaml` → `config/config.yaml` 查找，找不到会新建默认配置。`upgrade` 子命令默认只读 `config/config.yaml`。
- `trusted-proxies` 含非法 IP/CIDR 时会在设置代理信任时直接失败/panic；保持默认 `[]` 或填应用实际看到的代理地址，勿填 `0.0.0.0/0`。
- 启用 `oauth` 或 `oidc` 后必填字段缺失会令配置加载/启动失败；对照[配置项参考](configuration.zh-CN.md)和对应运行手册。
- 数据库连接失败先检查 `database`（以及非空 `user-database.type` 时的 `user-database`）主机、端口、库名、账号权限与网络；外部库多租户还要求建库/schema 权限（MySQL `user_<uid>`、PostgreSQL schema `user_<uid>`）。
- 端口被占用或监听地址不对时检查 `http-port`、`webgui-port`、`share-port`、`private-http-listen`；Docker 需确认端口映射和容器卷。

## 反向代理后网页 404、同步不上或 WebSocket 断开

- 网页 404：确认代理转发了 `/webgui`、`/` 和静态资源，或是否设置了 `webgui-port`/`share-port` 而只转发了主端口。独立端口只提供页面，不提供 `/api`。
- 同步/WebSocket 不工作：Nginx 等需保留 `Upgrade`/`Connection: upgrade`，代理读超时与空闲超时至少要覆盖心跳周期与长任务。服务端固定约每 25 秒发送 Ping，约 60 秒无响应会断开；`app.ws-write-timeout` 默认 10 秒，显式 0 才禁用应用层写超时。
- 代理在其它主机/容器时，访问日志里客户端 IP 全是代理 IP 或协议/Host 不对：检查 `server.trusted-proxies`；非可信来源的 `X-Forwarded-*` 不会被采用。
- 长响应与 MCP SSE 卡住：设置 `proxy_buffering off`（Caddy `flush_interval -1`），并核实转发路径含 `/api/mcp/sse` 与 `/api/mcp/message`。
- 更多配置见[反向代理与内网访问](reverse-proxy.zh-CN.md)。

## 拆分端口后前端请求 404 或 CORS 被拒

- 设置 `webgui-port` 或 `share-port` 后必须设 `server.ext-api-url` 为浏览器的 API 可达地址；否则前端以页面自身 origin 请求 `/api`，在独立端口上会 404。
- API 与页面不同源时，把页面的完整 origin（协议+域名+端口）加入 `server.cors-allowed-origins`；`ext-api-url` 只用于推断 API 自身 origin 的默认 CORS。内置 `app://`、`capacitor://` 和 `/api/health` 有各自的放行规则。
- 分享链接域名不对：记得三者的优先级是 `share-base-url`（需同时设置 `webgui-port`、`share-port`）→ `ext-api-url` → 请求协议和 Host。

## 登录、注册、令牌与管理员

- `307` 尚未登录，`308` 登录失效：请求没带令牌或令牌无效/已注销，重新登录；`310` 令牌过期，按需重新登录。
- `309` 缺少用户令牌；`306` 访问令牌校验失败；`311` 生成失败：检查 `Authorization: Bearer <token>`、`Token`/`token` 头或 `token` 查询参数以及 `security.auth-token-key` 是否稳定。
- `312` IP 受限：WebGUI 登录令牌绑定了签发时 IP；客户端经 Tunnel/多出口时 IP 会变，可在确认风险后设 `security.webgui-login-token-bind-ip: false`。注意关闭后仍保留 UA 绑定。
- `313` UA 受限：WebGUI 登录令牌始终绑定浏览器 User-Agent，无法关闭；不要用其它浏览器/客户端复用该令牌，升级浏览器 UA 后重新登录。
- `314` 客户端受限：常见于用非 WebGUI 客户端头或手动 Token 访问 `/api/webgui/*`、登录/改密/配置等 `RequireWebGUI` 接口，或 UA/客户端不匹配。需要在请求中带 `X-Client: webgui`（或等价 query 参数），并使用 WebGUI 正常登录拿到的令牌。
- `315` 权限/Scope 受限：令牌的 scope、客户端类型或用户权限不允许该操作（例如 MCP OAuth scope 不足、Git/存储操作无权限）。
- `403` 用户不存在、`402` 账号或密码错误、`404` 用户已存在、`405` 邮箱已存在：按提示检查输入或改用登录/找回流程。
- `406`/`407` 格式规则：用户名通常 3–15 位字母/数字/下划线，密码按其规则校验；`408`/`409` 为当前密码或两次密码不一致。
- `410` 注册已关闭：检查 `user.register-is-enable` 和 `user.password-login-is-enable`；并且 `user.admin-uid: 0` 时只有系统尚无任何用户才允许注册，已有用户后即使开启注册也会被拒。需要新用户时，先明确设置管理员 UID，再由管理员在 WebGUI 用户页创建或重新允许注册。
- `411` 需要管理员权限：检查 `user.admin-uid`。设为 `0` 时任何已登录用户都被视为可访问管理接口；公网部署务必设成实际管理员 UID。`412` 表示本地文件系统未启用或当前用户不是管理员。
- `415` 用户名/密码登录已关闭：检查 `user.password-login-is-enable: false`；此时登录、注册和改密接口都会被拒，应使用启用的 OIDC 或 API Token。见 [WebGUI OIDC 登录手册](OIDC.zh-CN.md)。

## 配置改了不生效

- 服务约每 5 秒轮询配置文件并在检测到写入后重建实例，但不是所有场景都可靠。端口、数据库、密钥、`webgui-port`/`ext-api-url` 等修改建议停服后改并在维护窗口重启，再用启动日志和 `/api/health` 确认。
- 确认改的是进程实际读取的文件（`-c` 路径，或默认查找顺序中的第一个），不是另一份副本；改完检查 YAML 缩进和类型（时长/大小值加引号或按示例写）。
- 健康接口返回 `unhealthy` 但进程还在：查看日志中的数据库错误；确认 `database` 与 `user-database` 连接参数，以及启动用户对配置、`storage/`、数据库文件的读写权限。

## 附件、存储与备份

- `412` 本地文件系统禁用 / 非管理员：检查 `storage.local-fs.is-enable` 与 `user.admin-uid`。
- `501` 存储类型已被禁用：检查对应存储类型的 `is-enable`（`local-fs` 或对应云存储）；`500` 配置不存在，`502` 连接测试失败：核对 WebGUI 中的存储配置与外部服务可达性。
- `461`–`467` 附件上传相关失败：依次核对分块大小与代理请求体上限、会话超时 `upload-session-timeout`、保存目录权限/容量、文件名冲突（`467` 已存在）、读取/移动失败。
- `441`–`444` 为笔记目标已存在、匹配内容为空、正则无效或非法路径（路径不能含 `..`）；`420`–`423` 为笔记库不存在/已存在/类型无效。
- 启用了 `storage.local-fs.httpfs-is-enable` 时，主端口会无鉴权暴露 `save-path` 目录；如果不是刻意如此，关闭它并检查反代/防火墙。
- `attachment-static` 任何未命中（未启用、uid/笔记库/后缀不在白名单、文件不存在）都返回 HTTP 404，检查 `allowed-vaults` 和 `allowed-types` 的精确值（后缀需小写带点，如 `.png`）。
- 备份/同步任务错误码 `491`–`502`：核对任务是否存在/启用、vault ID、存储 ID 列表及存储配置。

## Git 同步、Cloudflare 与 MCP/OIDC

- Git 错误码 `510` 配置不存在、`511` 任务运行中、`512` 验证失败。`512` 若是私网限制，注意仅 `http/https` 会解析并拦截私网地址（报错 `private network access not allowed for repository URL`），`ssh`/`git`/scp-like 不受此解析检查；没有白名单配置项。`100.64.0.0/10` 不拦截。
- Cloudflare：`520` 表示 Cloudflared 下载失败（检查服务器到 GitHub 的出网与 `storage/cloudflared_tunnel/` 权限），`521` 表示二进制未找到。启用 `cloudflare.enabled` 或通过管理接口更新配置前，先触发下载并确认 `storage/cloudflared_tunnel/cloudflared` 可执行；损坏时停用、删除该文件后重下。`cloudflare.log-enabled: true` 的输出在 `storage/logs/cloudflared_tunnel.log`。不要把 Tunnel Token 写进日志或工单。
- MCP 连接失败或返回 401/403：确认 `/api/mcp` 路径、OAuth 是否启用、Bearer/静态 Token 类型，以及 `allowed-origins`/localhost 保护。完整说明见 [MCP OAuth 与 Stytch 运行手册](mcp-oauth-stytch.zh-CN.md)。通过本机反代/Tunnel 且保留公网 Host 时若被 localhost 保护拦截，确认端口未直接暴露给不可信本地客户端后才设 `server.mcp-disable-localhost-protection: true`。
- OIDC 登录失败或没有按钮：确认配置校验通过、`/api/user/auth/oidc/config` 可见提供商、回调地址与身份提供商中登记的一致；关闭密码登录后只应走已启用的身份提供商（相关接口会返回 415）。详见 [WebGUI OIDC 登录手册](OIDC.zh-CN.md)。

## 请求过多（303）

- 限流按路由分组：`/auth` 相关接口约每秒 10 次（突发 10），`/api/user/login` 按客户端约每秒 1 次（突发 5），`/api/share/verify` 与 `/api/share/note` 约每秒 1 次（突发 10）。返回业务码 `303 请求过多` 时等待后重试，并检查反代是否正确传递客户端地址，避免所有请求被看成同一来源。
- 同步冲突/陈旧上传提示为 `530`（已生成冲突副本）与 `531`（服务端已删除资源，陈旧上传已忽略），不是网络错误。

## 错误码速查

响应信封中的 `code` 对应如下（成功码 1–6，未列出的码未在当前服务端定义）。HTTP 状态仍可能为 200，请以 `code` 与 `message` 为准。

| code | 含义 |
| --- | --- |
| 0 | 失败（通用） |
| 1 | 成功 |
| 2 | 创建成功 |
| 3 | 更新成功 |
| 4 | 删除成功 |
| 5 | 密码修改成功 |
| 6 | 无更新 |
| 300 | 服务器内部错误 |
| 301 | 数据库查询失败 |
| 302 | 服务器繁忙，请稍后重试 |
| 303 | 请求过多 |
| 304 | 找不到 API |
| 305 | 参数验证失败 |
| 306 | 访问令牌效验失败 |
| 307 | 尚未登录，请先登录 |
| 308 | 登录状态失效，请重新登录 |
| 309 | 您的访问缺少用户令牌 |
| 310 | 安全令牌已过期 |
| 311 | 安全令牌生成失败 |
| 312 | 安全令牌 IP 访问受限 |
| 313 | 安全令牌浏览器 (UA) 访问受限 |
| 314 | 安全令牌客户端 (Client) 访问受限 |
| 315 | 安全令牌内容权限 (Scope) 访问受限 |
| 400 | 用户注册失败 |
| 401 | 用户登录失败 |
| 402 | 用户名或密码错误 |
| 403 | 用户不存在 |
| 404 | 用户已经存在 |
| 405 | 用户邮箱已存在 |
| 406 | 用户名不符合规则（3–15 位字母/数字/下划线） |
| 407 | 密码不符合规则 |
| 408 | 当前密码验证错误 |
| 409 | 两次输入的密码不一致 |
| 410 | 用户注册已关闭，请配置 `config.user.register-is-enable` |
| 411 | 此操作需要管理员权限 |
| 412 | 用户本地文件系统已禁用 |
| 413 | 用户更新失败 |
| 414 | 无法拉黑管理员 |
| 415 | 用户名/密码登录已关闭，请使用已启用的身份提供商登录 |
| 420 | 笔记仓库不存在 |
| 421 | 笔记仓库已存在 |
| 422 | 存储类型无效 |
| 423 | 云存储类型无效 |
| 430 | 笔记不存在 |
| 431 | 笔记已存在 |
| 432 | 获取笔记失败 |
| 433 | 修改或创建笔记失败 |
| 434 | 修改笔记内容失败 |
| 435 | 删除笔记失败 |
| 436 | 笔记列表获取失败 |
| 437 | 笔记重命名失败 |
| 438 | 重命名目标已存在 |
| 439 | 同步笔记失败 |
| 440 | 笔记更新检查失败 |
| 441 | 目标笔记已存在 |
| 442 | 未找到匹配内容 |
| 443 | 无效正则表达式 |
| 444 | 无效路径（路径不能包含 `..`） |
| 445 | 文件夹不存在 |
| 446 | 文件夹已存在 |
| 447 | 获取文件夹失败 |
| 448 | 修改或创建文件夹失败 |
| 449 | 删除文件夹失败 |
| 450 | 文件夹列表获取失败 |
| 451 | 文件夹重命名失败 |
| 455 | 附件不存在 |
| 456 | 获取附件失败 |
| 457 | 修改或创建附件失败 |
| 458 | 修改附件内容失败 |
| 459 | 删除附件失败 |
| 460 | 附件列表获取失败 |
| 461 | 上传附件失败 |
| 462 | 上传附件失败检测失败 |
| 463 | 上传附件会话不存在 |
| 464 | 文件保存失败 |
| 465 | 文件移动失败 |
| 466 | 文件读取失败 |
| 467 | 文件已存在 |
| 470 | 配置不存在 |
| 471 | 配置已存在 |
| 472 | 获取配置失败 |
| 473 | 修改或创建配置失败 |
| 474 | 修改配置内容失败 |
| 475 | 删除配置失败 |
| 476 | 配置列表获取失败 |
| 477 | 同步配置失败 |
| 478 | 更新检查失败 |
| 479 | 配置保存失败 |
| 480 | 分享链接不存在 |
| 481 | 分享链接已过期 |
| 482 | 分享链接已被撤销 |
| 483 | 需要密码才能查看 |
| 484 | 分享密码错误 |
| 491 | 未找到历史记录 |
| 492 | 历史记录恢复失败 |
| 493 | 同步&备份任务不存在 |
| 494 | 同步&备份任务执行失败 |
| 495 | 未知同步&备份类型 |
| 496 | 任务 ID 必填 |
| 497 | 笔记仓库 ID 必填 |
| 498 | 存储 ID 列表无效 |
| 499 | 同步&备份任务已禁用 |
| 500 | 存储配置不存在 |
| 501 | 该存储类型已被禁用 |
| 502 | 存储连接测试失败 |
| 510 | Git 同步配置不存在 |
| 511 | Git 同步任务正在运行中 |
| 512 | Git 验证失败 |
| 520 | Cloudflared 下载失败 |
| 521 | Cloudflared 隧道程序未找到，请先下载隧道程序 |
| 530 | 检测到同步冲突，已生成冲突副本 |
| 531 | 资源已在服务端删除，本次上传被判定为陈旧重报，已忽略 |

## 相关文档

- [配置项参考](configuration.zh-CN.md)
- [反向代理与内网访问](reverse-proxy.zh-CN.md)
- [升级指南](upgrade.zh-CN.md)
- [WebGUI OIDC 登录手册](OIDC.zh-CN.md) · [MCP OAuth 与 Stytch 运行手册](mcp-oauth-stytch.zh-CN.md)
