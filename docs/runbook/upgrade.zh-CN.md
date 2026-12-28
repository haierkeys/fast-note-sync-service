# 升级指南

语言：[English](upgrade.en.md)

> [!TIP]
> - **给用户**：升级前先停客户端同步并备份 `config/` 与 `storage/`（外部数据库还要备份全部用户库）。升级后先看 `/api/health` 的 `data.status` 和 `data.database`，再登录 WebGUI 验证同步。
> - **给 AI 助手**：不要直接删除旧容器、旧二进制或存储卷；先确认部署方式与备份。升级失败时优先保留现场与日志，回滚必须连同数据库备份恢复，不能只换回旧二进制。不要把真实密钥、Token 或数据库密码写入命令输出和提交。

本文适用于当前 3.7.0 版本。升级指替换服务端程序/镜像并沿用原有配置与数据；客户端（Obsidian 插件、CLI 等）是否兼容取决于各自的版本说明，服务端升级不会自动升级客户端。

## 确认当前版本

- 二进制：运行 `./fast-note-sync-service version`（显示 `v<版本> ( Git:<提交> ) BuidTime:<构建时间>`，字段拼写为 `BuidTime`）。
- 运行中服务：`curl -sS http://127.0.0.1:9000/api/health` 查看 `data.version`。注意该接口 HTTP 状态码始终是 200，必须看 JSON 中的 `code`、`status` 和 `data.status`/`data.database`（健康时为 `code:1`、`status:true`、`data.status:"healthy"`、`data.database:"connected"`；主库探测失败时 `code:0`、`status:false`、`data.status:"unhealthy"`、`data.database:"error"`）。
- WebGUI 的更新入口也会显示当前版本并检查上游 Release；自动更新只适用于进程能替换自身二进制并重启的部署。Docker 部署请拉取镜像，不要依赖进程内升级。

## 升级前：停写与备份

1. **暂停写入并停服**：先暂停/退出正在同步的客户端，再停止服务（`docker compose stop`、`systemctl stop fast-note.service`，或启动脚本的 `stop`），避免备份时仍有写入。
2. **备份配置与状态**：完整保存服务工作目录的 `config/`（含 `auth-token-key`、`share-token-key`、`lastVersion` 及可能的 `.server_uuid`）和 `storage/`（SQLite 数据库文件、附件、索引、日志、临时目录）。若配置文件不在默认路径，同时备份 `-c` 指向的文件。
3. **备份外部数据库**：备份主库，并确认备份覆盖每个用户的 `user_<uid>` 数据库（MySQL）或 schema（PostgreSQL）。即使 `user-database.type` 留空、沿用主库连接配置，用户数据仍按库或 schema 隔离。若单独配置了用户数据库，还要核对其所在实例的备份。
4. **记录现状**：当前版本、启动命令/Compose 文件、监听端口与挂载卷、反代配置、正在使用的 `pull-source`/镜像来源。保留一份旧二进制或旧镜像 ID 以便回滚。
5. **保留身份材料**：不要重新生成 `auth-token-key`、`share-token-key`，也不要丢弃 `.server_uuid`。用户令牌和分享链接的签名混入机器标识；换机器、重建容器或丢失 `.server_uuid` 可能导致旧登录令牌和分享链接失效。

## 选择升级方式

### Docker / Compose

使用官方 README 的镜像 `haierkeys/fast-note-sync-service:latest`，生产建议按 Release 固定具体版本号而不是长期盲用 `latest`。一个自洽的最小 Compose 示例（按你的实际数据目录修改）：

```yaml
services:
  fast-note-sync-service:
    image: haierkeys/fast-note-sync-service:latest
    container_name: fast-note-sync-service
    restart: unless-stopped
    ports:
      - "9000:9000"
      - "9001:9001" # 仅在 config.yaml 设置 webgui-port 时需要
    volumes:
      - ./data/config:/fast-note-sync/config
      - ./data/storage:/fast-note-sync/storage
```

容器工作目录是 `/fast-note-sync`，配置和存储必须映射到持久卷（如上）。升级步骤：

```bash
docker compose pull
docker compose up -d
docker compose logs -f --tail=200
```

不要删除或重建 `config`、`storage` 卷。若 `docker compose` 报网络引用错误，检查是否混用了旧版仓库示例中未定义的外部网络；用上面自洽的服务定义或补全网络配置。

### 二进制或系统服务

1. 停止服务并备份旧二进制与 `config/`、`storage/`。
2. 用新版本对应平台（linux/darwin/windows，amd64/arm64 等）的 Release 包替换旧二进制，保持启动参数和工作目录不变。
3. 启动服务：

```bash
./fast-note-sync-service run -c config/config.yaml
```

`run` 还支持 `-d/--dir`（工作目录）、`-p/--port`（覆盖监听端口）、`-m/--mode`（覆盖运行模式）；生产保持默认 `release`。通过 systemd 等托管时，确认服务的 `WorkingDirectory`、用户权限、配置路径与端口未变，再重启服务。

### 一键安装脚本（Linux / macOS）

README 提供一键脚本（默认从 GitHub 获取，也可加 `--cnb` 使用 CNB 镜像源）：

```bash
bash <(curl -fsSL https://raw.githubusercontent.com/haierkeys/fast-note-sync-service/master/scripts/quest_install.sh)
```

脚本安装后可用 `fns` 管理：`fns status`、`fns stop`、`fns start`、`fns update`（安装最新版）、`fns install [版本]`、`fns uninstall` 等。默认目录如下：

| 项目 | 默认路径 |
| --- | --- |
| 安装目录与二进制 | `/opt/fast-note`、`/opt/fast-note/fast-note-sync-service` |
| 命令链接 | `/usr/local/bin/fns`、`/usr/local/bin/fns-bin` |
| 配置文件 | `/opt/fast-note/config/config.yaml`（安装时已有配置不覆盖） |
| 服务日志 | `/var/log/fast-note.log`（systemd 追加输出） |
| Linux 服务单元 | `/etc/systemd/system/fast-note.service` |
| macOS 服务单元 | `/Library/LaunchDaemons/com.haierkeys.fast-note.plist` |

首次安装/升级时仍建议先手动备份上述配置与 `storage`。若机器上存在旧版的 `/storage` 目录，脚本启动前会尝试把数据复制到 `/opt/fast-note/storage` 并把原目录改名为 `/storage.bak.<时间戳>`；升级后确认数据完整再自行决定临时目录去留。

## 启动时自动迁移与 `upgrade` 子命令

服务每次启动都会执行自动迁移与升级检查（主库自动补表/补列，并遍历所有用户库/用户 schema 套用同样的表结构），因此通常不需要单独运行迁移命令。也可在停服状态下手动执行：

```bash
./fast-note-sync-service upgrade -c config/config.yaml
```

注意 `upgrade` 子命令的默认配置路径是字面 `config/config.yaml`；若你的配置在别处必须传 `-c`，否则会按另一份配置连接数据库。该命令可重复执行。

版本化数据迁移由 `config/lastVersion` 控制（固定相对工作目录的 `config/lastVersion`；升级程序默认不随 `-c` 改变其位置）：

- 文件不存在或为空时按 `v0.8.1` 处理；内容不是合法 semver 时也会回退。
- 当前版本不高于 `lastVersion` 时跳过版本化迁移检查；执行后把当前版本写入 `config/lastVersion`（写入失败只记日志）。
- 已记录在 `schema_version` 表的迁移不会重复执行。当前代码只包含 3 个版本化迁移：
  - `1.6.4`：SQLite 下把旧历史表 `user_note_history<uid>` 重命名为 `user_note_history_<uid>` 格式。
  - `3.3.2`：主库 user 表邮箱转为小写。
  - `3.5.2`：各用户 `backup_config.retention_days` 为 0 时设为默认 10。

因此从较新版本升级通常只做自动建表/补列；从更早版本跨级升级会按版本顺序补跑上述迁移。不要手工修改或删除 `schema_version` 与 `config/lastVersion` 来“强制重跑”。

## 升级后验证

1. 查看启动日志，确认没有迁移错误、配置校验错误、数据库连接错误，并可见升级/迁移完成或跳过记录。
2. 调用健康接口并核对字段：

```bash
curl -sS http://127.0.0.1:9000/api/health
```

期望 `code` 为 `1`、`data.status` 为 `healthy`、`data.database` 为 `connected`，`data.version` 已是目标版本。HTTP 200 本身不代表健康。

3. 登录 WebGUI，确认账号、笔记库、笔记、附件和设置可见；用客户端完成一次小量同步（修改一条测试笔记并同步到另一台设备）。
4. 如使用分享链接、MCP OAuth、OIDC、Git 同步、云存储备份或独立端口，分别各做一次冒烟验证；若使用反向代理，确认 WebSocket 仍可连接。
5. 观察日志一段时间，无持续报错后再恢复其它客户端写入并清理临时备份（按你的备份策略保留回滚点）。

## 升级注意与行为变化

- **令牌与分享链接**：更改 `security.auth-token-key`/`share-token-key`，或机器标识变化（换机/重建容器/丢失 `.server_uuid`），会使旧登录令牌或分享链接失效，用户需要重新登录或重新生成分享，这不是升级必须的步骤。
- **管理员与注册语义**：`user.admin-uid: 0` 表示不限制管理员权限，任何已登录用户都可访问管理接口（本地存储启用时也可用 local-fs）；多用户/公网部署请显式设置为管理员 UID。`admin-uid: 0` 时即使 `register-is-enable: true`，也只有系统尚无任何用户时才能注册。`register-is-enable` 代码默认是 `false`，示例配置写 `true`；旧配置文件里已有的值不会被升级自动改写。
- **只读检查配置默认值**：升级时缺失的字段会补代码默认值。例如 `log.production`、`ws-parallel-golimit` 以及 `oidc` / `oauth` 段可能因示例与默认值不同而表现不同；如果启用了 OAuth、OIDC，缺少必填项会直接导致启动失败，升级前对照[配置项参考](configuration.zh-CN.md)检查。
- **Windows/跨架构**：附件与路径按操作系统区分；从其它平台迁移数据时保持工作目录结构，并确认 SQLite 文件与附件目录可写。

## 回滚

1. 停止新版本服务，保留当前日志和现场。
2. 恢复升级前备份：旧二进制或旧镜像、完整 `config/` 与 `storage/`；外部数据库恢复主库与全部 `user_<uid>` 库/schema 的备份。
3. 启动旧版本并验证 `/api/health`、登录和同步。升级一旦执行了建表/补列或数据迁移，**不能只回退程序**；必须同时恢复数据库备份，否则可能因表结构或数据已变化而异常。
4. 若只是配置改错且未升级程序，恢复原配置文件并重启即可。

## 相关文档

- [配置项参考](configuration.zh-CN.md)
- [反向代理与内网访问](reverse-proxy.zh-CN.md)
- [排错与常见问题](troubleshooting.zh-CN.md)
