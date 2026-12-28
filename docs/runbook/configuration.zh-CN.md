# 配置项参考

语言：[English](configuration.en.md)

> [!TIP]
> - **给用户**：配置项不必逐条手改，可以把本页和你的部署方式交给 AI 助手，让它先读现有 `config.yaml` 再给修改方案。
> - **给 AI 助手**：修改配置前先只读检查并备份现有文件；只改必要字段，不要覆盖密钥、数据库连接等无关项；不要把真实密钥、密码或令牌写入回复、日志、文档或提交；改完说明生效方式，重启服务前先征得用户同意。

本页按当前版本（3.7.0）的 `internal/config/*.go`、`internal/app/config.go` 与 `config/config.yaml` 整理。表中**默认值**是代码未配置时的取值；示例 `config/config.yaml` 显式写了不同值时（如 `user.register-is-enable`、`log.production`、`ws-parallel-golimit`），以实际配置文件为准。路径相对服务工作目录。时长字符串支持 `90d`、`1h`、`30s` 等写法，纯数字按秒；大小字符串支持 `512KB`、`128MB` 等写法。

## 配置文件查找、创建与生效

- `run` 子命令可用 `-c <路径>` 指定配置文件；不指定时依次查找 `config/config-dev.yaml`、`config.yaml`、`config/config.yaml`。
- 都不存在时会创建 `config/config.yaml`，并把模板中的 `security.auth-token-key` 随机替换为新值。
- 服务运行时会轮询当前配置文件（约 5 秒）并在检测到写入后尝试重建实例。**端口、数据库、密钥等关键配置建议在维护窗口重启服务**，再以启动日志和 `/api/health` 确认，不要假设所有配置都能可靠热加载。
- `config/lastVersion`（升级迁移的参考版本记录，固定相对工作目录的 `config/`）和配置目录下的 `.server_uuid` 属于运行状态文件，备份与迁移时应连同配置一起保留。

## 部署前先检查的安全项

- `security.auth-token-key` 用 `openssl rand -base64 32` 生成，勿保留默认值或留空（启动日志会告警但不阻断）；修改后既有登录令牌失效。
- `security.share-token-key` 同时改成独立随机值；修改后旧分享链接失效。
- 用户令牌与分享链接的签名还会混入本机/容器环境的机器标识；换机、重建容器环境或丢失 `.server_uuid` 可能导致旧令牌和旧分享失效（见[排错与常见问题](troubleshooting.zh-CN.md)）。
- 公网或多用户部署：完成首个账号注册后把 `user.register-is-enable` 设为 `false`，并显式设置 `user.admin-uid` 为管理员 UID（如 `1`）。`admin-uid: 0` 表示**不限制管理员权限**（任何已登录用户都可访问管理接口；启用本地存储时也可用 local-fs），且此时只有在尚无任何用户时才能注册。
- `server.trusted-proxies` 留空只信任回环 `127.0.0.1` / `::1`。反向代理在其它地址或容器网络时，填入应用实际看到的代理 IP/CIDR，**不要填 `0.0.0.0/0`**；格式非法会使启动失败。
- WebGUI 登录令牌始终绑定浏览器 User-Agent（没有关闭开关），IP 绑定默认开启；Cloudflare Tunnel 或客户端 IP 经常变化时可设 `security.webgui-login-token-bind-ip: false`。
- `storage.local-fs.httpfs-is-enable` 默认关闭；开启后主端口的 `save-path` 静态目录会被无鉴权暴露，确认不需要时保持关闭。
- `attachment-static` 是免令牌静态入口，只放行白名单中的 uid、笔记库和后缀；启用前确认暴露范围与网络访问控制。
- `server.mcp-disable-localhost-protection` 默认关闭；仅当可信本机反代或 Cloudflare Tunnel 通过回环连接并保留公网 Host，且 MCP 端口不直接暴露给不可信本机客户端时才开启。
- 生产环境保持 `server.run-mode: release`；`debug` 会跳过 WebGUI 客户端校验并注册调试/OpenAPI 路由。

## server

| 配置项 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `run-mode` | string | `release` | 运行模式；仅排障时临时用 `debug`。 |
| `http-port` | string | `:9000` | 主 HTTP 监听地址（API、WebSocket、按开关提供 WebGUI/分享页）；可写 `:9000` 或 `IP:port`。 |
| `read-timeout` | int | `60` | HTTP 读取超时（秒）。 |
| `write-timeout` | int | `60` | HTTP 写超时（秒）。 |
| `private-http-listen` | string | `""` | 私有监控监听地址；开启后提供 `/debug/vars`、`metrics` 等监控端点（debug 另有 pprof），仅限本机/内网。 |
| `mcp-sse-ping-interval` | int | `30` | MCP SSE 心跳间隔（秒）。 |
| `mcp-disable-localhost-protection` | bool | `false` | 关闭 MCP 的 localhost DNS 重绑定保护；仅可信本机反代/Tunnel 场景使用。 |
| `webgui-port` | string | `""` | 独立 WebGUI 监听地址（如 `:9001`）。设置后主端口不再提供 `/webgui/` 和 `/`；独立端口只提供页面与 OAuth 授权页，不提供 `/api`。 |
| `share-port` | string | `""` | 独立分享页监听地址。设置后主端口不再提供 `/share/:side/:token`；独立端口不提供 `/api`。 |
| `share-base-url` | string | `""` | 分享链接基础地址；仅当同时设置 `webgui-port`、`share-port` 和非空本项时优先使用。 |
| `ext-api-url` | string | `""` | 外部 API 基础地址；注入网页的 `API_URL`，并在 `cors-allowed-origins` 为空时用于推断同源 Origin，也是分享链接的第二优先基础地址。独立端口/跨源部署时需显式设置。 |
| `cors-allowed-origins` | []string | `[]` | 允许跨域的 Origin 列表；留空时只从 `ext-api-url` 推断，跨源访问前端与 API 时需显式列出页面 Origin。 |
| `trusted-proxies` | []string | `[]` | 可信反向代理 IP/CIDR；留空仅信任 `127.0.0.1`、`::1`。只对来自可信代理的请求采用 `X-Forwarded-*`，非法条目会导致启动失败。 |
| `custom-response-headers` | map | `{}` | 附加到普通响应和 WebSocket 握手的自定义响应头，如 `X-Frame-Options: DENY`。 |

## app

| 配置项 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `default-page-size` | int | `10` | 列表默认分页大小。 |
| `max-page-size` | int | `100` | 列表最大分页大小。 |
| `default-context-timeout` | int | `60` | API 请求上下文超时（秒）。 |
| `temp-path` | string | `storage/temp` | 临时文件目录。 |
| `is-return-sussess` | bool | `false` | 响应中是否附带成功详情（键名拼写如此，保持不变）。 |
| `soft-delete-retention-time` | string | `90d` | 软删除数据的保留时长；设为 `0`（或空）表示回收站内容长期保留，清理任务不删除它们。 |
| `sync-log-retention-time` | string | `30d` | 同步日志保留时长。 |
| `history-keep-versions` | int | `100` | 单篇笔记的历史版本数量保留（写版本时自动清理多余版本）。显式设 `0` 关闭数量清理；WebGUI 保存只接受 `0` 或 `≥100`。 |
| `history-save-delay` | string | `10s` | 历史版本保存延迟。 |
| `upload-session-timeout` | string | `1d` | 附件上传会话有效期。 |
| `file-chunk-size` | string | `512KB` | 附件分块大小。 |
| `download-session-timeout` | string | `1h` | 下载会话有效期。 |
| `sync-down-chunk-num` | int | `200` | 向下同步单次分块数。 |
| `sync-up-chunk-num` | int | `100` | 向上同步单次分块数。 |
| `pipeline-window-up` | int | `8` | 上行流水线窗口（限幅 0–32）；设 `0` 退回逐批 stop-and-wait。 |
| `pipeline-window-down` | int | `4` | 下行流水线窗口（限幅 0–16）；设 `0` 退回逐页。 |
| `worker-pool-max-workers` | int | `100` | 工作池最大 worker 数。 |
| `worker-pool-queue-size` | int | `1000` | 工作池队列长度。 |
| `write-queue-capacity` | int | `1000` | 写队列容量。 |
| `write-queue-timeout` | string | `30s` | 写队列等待超时。 |
| `write-queue-idle-time` | string | `10m` | 写队列空闲回收时间。 |
| `ws-read-max-payload-size` | string | `128MB` | WebSocket 单消息读取上限（同步页/附件分块上限相关）。 |
| `ws-write-max-payload-size` | string | `128MB` | WebSocket 单消息写出上限。 |
| `ws-parallel-enabled` | bool | `true` | 启用 WebSocket 并行处理。 |
| `ws-parallel-golimit` | int | `3` | 并行处理 goroutine 上限（示例文件显式写 `5`）。 |
| `ws-check-utf8-enabled` | bool | `true` | 校验 WebSocket 文本 UTF-8 合法性。 |
| `ws-compression-enabled` | bool | `true` | 启用 WebSocket 压缩。 |
| `ws-compression-level` | int | `1` | 压缩等级（1–9）。 |
| `ws-compression-threshold` | int | `512` | 启用压缩的最小消息字节数。 |
| `ws-write-timeout` | int | `10` | 应用层 WebSocket 出站写超时（秒）；显式 `0` 禁用该超时，仅依赖代理/连接超时。 |
| `pull-source` | string | `auto` | 版本检查/内置升级下载源：`auto`、`github`、`cnb`。 |
| `pull-release-channel` | string | `stable` | 更新通道：`stable` 或 `beta`（示例模板未列出，代码默认 `stable`）。 |
| `fts-bleve-enabled` | bool | `true` | 启用 Bleve 全文索引。 |
| `fts-bleve-store-raw` | bool | `false` | 是否在全文索引中保存原文（示例文件也设为 `false`；开启会增加索引占用）。 |

WebSocket 应用层心跳是固定行为：约每 25 秒发送 Ping，约 60 秒无响应判定连接失活，没有单独的 Ping 间隔配置项；能调整的是 `ws-write-timeout` 和反向代理的空闲/读写超时。

## security

| 配置项 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `auth-token-key` | string | `fast-note-sync-Auth-Token` | 用户登录令牌签名密钥；部署时用 `openssl rand -base64 32` 替换，修改后旧令牌失效。 |
| `token-expiry` | string | `365d` | 用户令牌有效期。 |
| `share-token-key` | string | `fns` | 分享链接签名密钥；改成独立随机值，修改后旧分享链接失效。 |
| `share-token-expiry` | string | `30d` | 分享链接有效期。 |
| `webgui-login-token-expiry` | string | `7d` | WebGUI 登录令牌有效期。 |
| `webgui-login-token-bind-ip` | bool | `true` | 是否把 WebGUI 登录令牌绑定到签发时的客户端 IP；反代/Tunnel 导致 IP 频变时可设 `false`。UA 绑定始终生效，无开关。 |

运行环境要求：用户令牌与分享链接的签名不只依赖上述密钥，还混入机器标识。机器标识依次取系统 machine-id、主板序列号、配置目录下 `.server_uuid` 中的随机 UUID（默认在配置目录生成）。迁移或重建时保留 `config/`（含 `.server_uuid`）和相近运行环境可减少旧令牌失效；没有单独的“固定签名密钥”配置项。

## database 与 user-database

`database` 是主库（用户、登录、全局与管理配置等）；`user-database` 决定每个用户的数据（笔记库、笔记、附件、设置、历史等）如何存放。

- `user-database.type` **留空时继承主库 `database` 配置**（类型和连接参数）；填了非空类型才使用 `user-database` 的独立连接。
- SQLite 模式（继承或独立）按用户 key 在数据库文件路径后追加 `_<key>`，形成多个 `.sqlite3` 文件（如 `db_user_1.sqlite3`）。
- MySQL 用户库自动使用库名 `user_<uid>` 并执行 `CREATE DATABASE IF NOT EXISTS`（需要建库权限），会清空 `table-prefix`。
- PostgreSQL 用户库自动使用 schema `user_<uid>` 并执行 `CREATE SCHEMA IF NOT EXISTS`（需要建 schema 权限），会清空 `table-prefix` 并忽略 `user-database.schema`。
- 上述两列同名默认值对 `database` 和 `user-database` 通用；已有外部数据库迁移时请同时备份主库和全部 `user_<uid>` 库/schema。

| 配置项 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `type` | string | `sqlite` | `sqlite`、`mysql`、`postgres`（另接受 `postgresql` 写法）。 |
| `path` | string | `storage/database/db.sqlite3` | SQLite 数据库文件路径。 |
| `host` | string | `""` | MySQL/PostgreSQL 主机。 |
| `port` | int | 未固定（`0`） | MySQL/PostgreSQL 端口，按驱动默认。 |
| `username` | string | `""` | 数据库用户名。 |
| `password` | string | `""` | 数据库密码。 |
| `name` | string | `""` | MySQL/PostgreSQL 数据库名。 |
| `ssl-mode` | string | `""` | PostgreSQL SSL 模式（按连接串取值）。 |
| `table-prefix` | string | `""` | 表名前缀；用户隔离库会自动清空。 |
| `schema` | string | `""` | PostgreSQL schema（示例 `user-database` 显式写 `public`；用户库自动改用 `user_<uid>`）。 |
| `auto-migrate` | bool | `true` | 启动时自动建表/补列。 |
| `charset` | string | `""` | MySQL 字符集（示例注释为 `utf8mb4`）。 |
| `parse-time` | bool | `false` | MySQL 连接串是否启用 `parseTime`（示例显式写 `true`）。 |
| `max-open-conns` | int | `100` | 最大打开连接数；显式 `0` 不限制。 |
| `max-idle-conns` | int | `10` | 最大空闲连接数；显式 `0` 不留空闲连接。 |
| `conn-max-lifetime` | string | `30m` | 连接最大存活时间。 |
| `conn-max-idle-time` | string | `10m` | 连接最大空闲时间。 |
| `enable-write-queue` | bool | `true` | 启用异步写队列（SQLite 并发写入时重要）。 |
| `max-write-concurrency` | int | `0` | 写并发上限；`0` 或负数不限制，仅在关闭写队列时生效。 |

## log、user 与 tracer

| 配置项 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `log.level` | string | `warn` | `debug`、`info`、`warn`、`error`；排障时可临时调到 `info` 或 `debug`。 |
| `log.file` | string | `storage/logs/log.log` | 服务日志文件路径。 |
| `log.production` | bool | `false` | 是否输出 JSON 格式日志（示例文件显式写 `true`）。 |
| `user.password-login-is-enable` | bool | `true` | 用户名/密码登录、注册与改密入口；设 `false` 后这些接口返回 415，不影响 OIDC、API Token 与已签发令牌。 |
| `user.register-is-enable` | bool | `false` | 是否开放本地密码注册（示例文件写 `true`）；还需密码登录开启。`admin-uid` 为 `0` 时仅当系统没有任何用户才允许注册。 |
| `user.admin-uid` | int | `0` | 管理员 UID；`0` 表示不限制管理员权限（任何已登录用户可访问管理接口；本地存储仅管理员可用的限制也随之放宽），非 `0` 时只有该 UID 是管理员。公网部署务必显式设置。 |
| `tracer.enabled` | bool | `true` | 启用链路追踪头。 |
| `tracer.header` | string | `X-Trace-ID` | 追踪请求/响应头名称，用于日志关联。 |

## short-link、storage、git 与 webgui

`short-link` 用于 WebGUI 分享时生成第三方短链接，不用可保持默认；如使用请换成自己的 `base-url` 和 `api-key`。

| 配置项 | 默认值 | 说明 |
| --- | --- | --- |
| `short-link.base-url` | `https://sink.cool` | 短链服务地址。 |
| `short-link.api-key` | `SinkCool` | 短链服务 API Key。 |
| `short-link.password` | `""` | 短链服务密码。 |
| `short-link.cloaking` | `false` | 是否启用短链隐藏目标地址。 |
| `storage.local-fs.is-enable` | `false` | 启用本地文件存储作为附件后端。 |
| `storage.local-fs.httpfs-is-enable` | `false` | 在主端口无鉴权暴露 `save-path` 静态目录；仅调试或确认安全时开启。 |
| `storage.local-fs.save-path` | `storage/uploads` | 本地附件保存目录。 |
| `storage.aliyun-oss.is-enable` / `aws-s3` / `cloudflare-r2` / `minio` / `webdav` | 均为 `true` | 是否允许使用对应云存储类型；具体桶、地址和凭据在 WebGUI 存储配置中填写。 |
| `git.name` | `FNS Service` | Git 同步提交作者名。 |
| `git.email` | 示例邮箱（见 `config.yaml`） | Git 同步提交邮箱，按自己的仓库改为实际提交地址。 |
| `webgui.font-set` | `""` | WebGUI 字体设置：留空默认、`local` 使用本地字体，或填字体 URL。 |

Git 同步的远端地址仅接受 `http`、`https`、`ssh`、`git`（及常见 `git@host:repo` 形式）；`http/https` 禁止解析到私网地址，没有白名单配置项。详见[反向代理与内网访问](reverse-proxy.zh-CN.md)。

## cloudflare

| 配置项 | 类型 | 默认值 | 说明 |
| --- | --- | --- | --- |
| `enabled` | bool | `false` | 启用内置 Cloudflare Tunnel。 |
| `token` | string | `""` | Tunnel Token；启用时必填，不要写入文档或日志。 |
| `log-enabled` | bool | `false` | 额外把 tunnel 进程输出写入 `storage/logs/cloudflared_tunnel.log`。 |

启用后进程使用 `storage/cloudflared_tunnel/` 下的 `cloudflared`，不存在时自动从 GitHub Releases 下载；首次启用或更新配置前需先下载成功，失败码为 520/521。操作见[反向代理与内网访问](reverse-proxy.zh-CN.md)。

## oauth（MCP OAuth）

用于 `/api/mcp`、`/api/mcp/sse`、`/api/mcp/message` 的 OAuth 资源服务器校验，不管理 WebGUI 登录。完整接入步骤见 [MCP OAuth 与 Stytch 运行手册](mcp-oauth-stytch.zh-CN.md)。

| 配置项 | 默认值 | 说明 |
| --- | --- | --- |
| `oauth.enabled` | `false` | 启用 OAuth 校验。 |
| `oauth.resource` / `jwks-url` / `issuer` | `""` | 启用时必填。 |
| `oauth.authorization-servers` | `[]` | 启用时至少一项。 |
| `oauth.audience` | `[]` | 期望 audience 列表，可留空。 |
| `oauth.resource-name` | `""` | 资源显示名。 |
| `oauth.scopes-supported` | 5 项默认 scope | 置空时默认 `notes:read`、`notes:write`、`files:read`、`files:write`、`vaults:read`。 |
| `oauth.required-scopes` | 3 项默认 scope | 置空时默认 `notes:read`、`files:read`、`vaults:read`。 |
| `oauth.allow-static-fns-token` | `true` | 启用 OAuth 后仍接受静态 FNS Token；显式写 `false` 则只接受 OAuth Bearer 令牌。 |
| `oauth.default-client` / `default-client-name` | `ChatGPT` | 令牌未带客户端信息时补入的客户端标识/名称。 |
| `oauth.default-client-version` | `""` | 默认客户端版本。 |
| `oauth.default-vault-name` | `""` | 工具未指定笔记库时使用的默认笔记库。 |
| `oauth.default-fns-scope` | `""` | 预置 FNS 权限范围；非空时 OAuth 元数据的 `scopes_supported` 返回空列表，按需查阅 MCP 文档。 |
| `oauth.subject-mapping.mode` | `email_or_fixed_uid` | `email`、`fixed_uid`、`email_or_fixed_uid`。 |
| `oauth.subject-mapping.claim` | `email` | 取邮箱的 claim 名。 |
| `oauth.subject-mapping.fixed-uid` | `0` | `fixed_uid` 模式绑定的 FNS 用户 UID。 |
| `oauth.stytch.enabled` | `false` | 启用内置 Stytch 授权页。 |
| `oauth.stytch.kind` | `consumer` | `consumer` 或 `b2b`；`b2b` 还需要 `organization-id`、`member-id`。 |
| `oauth.stytch.domain` / `project-id` / `secret` | `""` | 启用 Stytch 时必填。 |
| `oauth.stytch.user-id` / `user-id-prefix` | `""` / `fns:` | 可选的固定用户 ID 与生成用户 ID 的前缀。 |

OAuth scope 到 FNS 权限的映射目前固定为：`notes:read`、`vaults:read` → 笔记读（`note_r`），`notes:write` → 笔记写，`files:read` → 附件读，`files:write` → 附件写。未识别的 scope 会被忽略；全部无法识别时报权限不足。启用后必填校验不通过会导致配置加载/启动失败。

## oidc

示例 `config/config.yaml` 没有 `oidc` 段，但服务端支持；推荐使用 `oidc.providers[]`，也兼容旧版顶层单提供商字段。

| 配置项 | 默认值 | 说明 |
| --- | --- | --- |
| `oidc.enabled` | `false` | 启用 OIDC 登录。 |
| `oidc.display-name` | `Login with OIDC` | 登录按钮/页面显示名。 |
| `oidc.issuer` / `client-id` / `client-secret` / `redirect-url` | `""` | 启用时必填。 |
| `oidc.callback-path` | `/api/user/auth/oidc/callback` | 默认提供商的回调路径。 |
| `oidc.scopes` | `openid`、`profile`、`email` | 请求的 scope。 |
| `oidc.auto-register` | `false` | 首次 OIDC 登录是否自动创建用户。 |
| `oidc.user-mapping.subject-claim` / `email-claim` / `username-claim` / `display-name-claim` | `sub` / `email` / `preferred_username` / `name` | 身份声明映射。 |
| `oidc.providers[].id` | `default` | 提供商 ID，需匹配 `^[a-zA-Z0-9_-]+$` 且不可重复。 |
| `oidc.providers[]` 其余字段 | 同上 | 每个提供商独立配置；非 `default` 提供商未显式指定回调路径时默认为 `/api/user/auth/oidc/callback/<id>`。 |

只开放 OIDC 登录、关闭密码登录与改密的做法（`password-login-is-enable: false`）见 [WebGUI OIDC 登录手册](OIDC.zh-CN.md)。

## attachment-static

| 配置项 | 默认值 | 说明 |
| --- | --- | --- |
| `attachment-static.is-enable` | `false` | 启用免令牌附件静态访问。 |
| `attachment-static.allowed-vaults` | `{}` | 允许的 `用户 UID → 笔记库名列表`，如 `"1": ["notes"]`；启用时不能为空。 |
| `attachment-static.allowed-types` | `[]` | 允许的文件后缀（小写比较，如 `.png`、`.pdf`）；启用时不能为空。 |

路由为 `GET /attachments/:uid/:vault/*filepath`。未启用、uid/笔记库/后缀不在白名单或文件不存在时统一返回 404；命中后不校验登录令牌并直接读取附件文件，适合配合 Nginx `auth_request` 或受控内网访问，不应直接暴露到公网。

## 相关文档

- [反向代理与内网访问](reverse-proxy.zh-CN.md)
- [升级指南](upgrade.zh-CN.md)
- [排错与常见问题](troubleshooting.zh-CN.md)
- [WebGUI OIDC 登录手册](OIDC.zh-CN.md) · [MCP OAuth 与 Stytch 运行手册](mcp-oauth-stytch.zh-CN.md)
