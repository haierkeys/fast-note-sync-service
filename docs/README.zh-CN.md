[简体中文](https://github.com/haierkeys/fast-note-sync-service/blob/master/docs/README.zh-CN.md) / [English](https://github.com/haierkeys/fast-note-sync-service/blob/master/README.md) / [日本語](https://github.com/haierkeys/fast-note-sync-service/blob/master/docs/README.ja.md) / [한국어](https://github.com/haierkeys/fast-note-sync-service/blob/master/docs/README.ko.md) / [繁體中文](https://github.com/haierkeys/fast-note-sync-service/blob/master/docs/README.zh-TW.md)

有问题请新建 [issue](https://github.com/haierkeys/fast-note-sync-service/issues/new) , 或加入电报交流群寻求帮助: [https://t.me/obsidian_users](https://t.me/obsidian_users)

中国大陆地区，推荐使用腾讯 `cnb.cool` 镜像库: [https://cnb.cool/haierkeys/fast-note-sync-service](https://cnb.cool/haierkeys/fast-note-sync-service)


<h1 align="center">Fast Note Sync Service</h1>

<p align="center">
    <a href="https://github.com/haierkeys/fast-note-sync-service/releases"><img src="https://img.shields.io/github/release/haierkeys/fast-note-sync-service?style=flat-square" alt="release"></a>
    <a href="https://github.com/haierkeys/fast-note-sync-service/releases"><img src="https://img.shields.io/github/v/tag/haierkeys/fast-note-sync-service?label=release-alpha&style=flat-square" alt="alpha-release"></a>
    <a href="https://github.com/haierkeys/fast-note-sync-service/blob/master/LICENSE"><img src="https://img.shields.io/github/license/haierkeys/fast-note-sync-service?style=flat-square" alt="license"></a>
    <img src="https://img.shields.io/badge/Language-Go-00ADD8?style=flat-square" alt="Go">
</p>

<p align="center">
  <strong>高性能、低延迟的笔记同步, 在线管理, 远端 REST API 服务平台</strong>
  <br>
  <em>基于 Golang + Websocket + React 构建</em>
</p>

<p align="center">
  数据提供需配合客户端插件使用：<a href="https://github.com/haierkeys/obsidian-fast-note-sync">Obsidian Fast Note Sync Plugin</a>
</p>

<div align="center">
  <div align="center">
    <a href="/docs/images/vault.png"><img src="/docs/images/vault.png" alt="fast-note-sync-service-preview" width="400" /></a>
    <a href="/docs/images/attach.png"><img src="/docs/images/attach.png" alt="fast-note-sync-service-preview" width="400" /></a>
    </div>
  <div align="center">
    <a href="/docs/images/note.png"><img src="/docs/images/note.png" alt="fast-note-sync-service-preview" width="400" /></a>
    <a href="/docs/images/setting.png"><img src="/docs/images/setting.png" alt="fast-note-sync-service-preview" width="400" /></a>
  </div>
</div>

---

## 🎯 核心功能

* **🧰 MCP (Model Context Protocol) 原生支持**：
  * `FNS` 可以作为 MCP 服务端接入 `Cherry Studio`、`Cursor` 等兼容的 AI 客户端，即可让 AI 具备读写私人笔记与附件的能力，且所有变更实时同步到各端。
* **🚀 REST API 支持**：
  * 提供标准的 REST API 接口，支持通过编程方式（如自动化脚本、AI 助手集成）对 Obsidian 笔记进行增删改查。
  * 详情请参阅 [RESTful API 文档](/docs/REST_API.md) 或 [OpenAPI 文档](/docs/swagger.yaml)。
* **💻 Web 管理面板**：
  * 内置现代化管理界面，轻松创建用户、生成插件配置、管理仓库及笔记内容。
  * 支持 WebGUI OIDC 登录。请参阅 [OIDC 登录运行手册](/docs/runbook/OIDC.zh-CN.md)。
* **🔄 多端笔记同步**：
  * 支持 **Vault (仓库)** 自动创建。
  * 支持笔记管理（增、删、改、查），变更毫秒级实时分发至所有在线设备。
* **🖼️ 附件同步支持**：
  * 完美支持图片等非笔记文件同步。
  * 支持大附件 分片上传下载，分片大小可配置，提升同步效率。
* **⚙️ 配置同步**：
  * 支持 `.obsidian` 配置文件的同步。
  * 支持 `PDF` 进度状态同步。
* **📝 笔记历史**：
  * 可以在 Web 页面，插件端查看每一个笔记的 历史修改版本。
  * (需服务端 v1.2+ )
* **🗑️ 回收站**：
  * 支持笔记删除后，自动进入回收站。
  * 支持从回收站恢复笔记。(后续会陆续新增附件恢复功能)

* **🚫 离线同步策略**：
  * 支持笔记离线编辑自动合并。(需要插件端设置)
  * 离线删除，重连之后自动补全或删除同步。(需要插件端设置)

* **🔗 分享功能**：
  * 可以 创建/取消 笔记分享。
  * 自动解析分享笔记中引用的图片、音视频等附件。
  * 提供分享访问统计功能。
  * 可以设置分享笔记的访问密码。
  * 可以对分享笔记生成短链接。
* **📂 目录同步**：
  * 支持文件夹的 创建/重命名/移动/删除 同步。

* **🌳 Git 自动化**：
  * 当附件和笔记发生变更时，自动更新并推送至远程 Git 仓库。
  * 任务结束后自动释放系统内存。

* **☁️ 多存储备份与单向镜像同步**：
  * 适配 S3/OSS/R2/WebDAV/本地 等多种存储协议。
  * 支持全量/增量 ZIP 定时归档备份。
  * 支持 Vault 资源单向镜像同步至远程存储。
  * 自动清理过期备份，支持自定义保留天数。

* **🗄️ 多数据库支持**：
  * 原生支持 SQLite、MySQL、PostgreSQL 等多种主流数据库，满足从个人到团队的不同部署需求。

## ☕ 赞助与支持

- 如果觉得这个插件很有用，并且想要它继续开发，请在以下方式支持我:

  | Ko-fi *非中国地区*                                                                               |    | 微信扫码打赏 *中国地区*                        |
  |--------------------------------------------------------------------------------------------------|----|------------------------------------------------|
  | [<img src="/docs/images/kofi.png" alt="BuyMeACoffee" height="150">](https://ko-fi.com/haierkeys) | 或 | <img src="/docs/images/wxds.png" height="150"> |

  - 已支持名单：
    - <a href="https://github.com/haierkeys/fast-note-sync-service/blob/master/docs/Support.zh-CN.md">Support.zh-CN.md</a>
    - <a href="https://cnb.cool/haierkeys/fast-note-sync-service/-/blob/master/docs/Support.zh-CN.md">Support.zh-CN.md (cnb.cool 镜像库)</a>

## ⏱️ 更新日志

- ♨️ [访问查看更新日志](/docs/CHANGELOG.zh-CN.md)

## 🗺️ 路线图 (Roadmap)

- [ ] 增加 WebSocket `Protobuf` 传输格式的支持, 强化同步传输效率.
- [ ] 对现有授权机制进行隔离以及优化,  提升整体安全性.
- [ ] 增加 WebGui 笔记实时更新
- [ ] 增加客户端 点对点 消息传送(非笔记&附件,类似localsend功能,不支持客户端保存, 可保存到服务端)
- [ ] 各类帮助文档完善
- [ ] 更多的内网穿透(中继网关)的支持
- [ ] 快速部署计划
  * 只需要提供服务器地址(公网), 账号密码 即可完成 FNS 服务端的部署
- [ ] 优化现有的离线笔记合并方案, 增加冲突处理机制

我们正在持续改进，以下是未来的开发计划：

> **如果您有改进建议或新想法，欢迎通过提交 issue 与我们分享——我们会认真评估并采纳合适的建议。**

## 🚀 快速部署

我们提供多种安装方式，推荐使用 **一键脚本** 或 **Docker**。

### 方式一：一键脚本（推荐）

自动检测系统环境并完成安装、服务注册。

```bash
bash <(curl -fsSL https://raw.githubusercontent.com/haierkeys/fast-note-sync-service/master/scripts/quest_install.sh)
```

中国地区可以使用腾讯 `cnb.cool` 镜像源
```bash
bash <(curl -fsSL https://cnb.cool/haierkeys/fast-note-sync-service/-/git/raw/master/scripts/quest_install.sh) --cnb
```


**脚本主要行为：**

  * 自动下载适配当前系统的 Release 二进制文件。
  * 默认安装至 `/opt/fast-note`，并在 `/usr/local/bin/fns` 创建全局快捷命令 `fns`。
  * 配置并启动 Systemd（Linux）或 Launchd（macOS）服务，实现开机自启。
  * **管理命令**：`fns [install|uninstall|start|stop|status|update|menu]`
  * **交互菜单**：直接运行 `fns` 可进入交互菜单，支持安装/升级、服务控制、开机自启配置，以及在 GitHub / CNB 镜像之间切换。

-----

### 方式二：Docker 部署

#### Docker Run

```bash
# 1. 拉取镜像
docker pull haierkeys/fast-note-sync-service:latest

# 2. 启动容器
docker run -tid --name fast-note-sync-service \
    -p 9000:9000 \
    -v /data/fast-note-sync/storage/:/fast-note-sync/storage/ \
    -v /data/fast-note-sync/config/:/fast-note-sync/config/ \
    haierkeys/fast-note-sync-service:latest
```

#### Docker Compose

创建 `docker-compose.yaml` 文件：

```yaml
version: '3'
services:
  fast-note-sync-service:
    image: haierkeys/fast-note-sync-service:latest
    container_name: fast-note-sync-service
    restart: always
    logging:
      driver: "json-file"
      options:
        max-size: "20m"
        max-file: "3"
    # 1–2 GB 内存的 VPS 可选用以下配置
    # mem_limit: 512m
    # environment:
    #   - GOMEMLIMIT=384MiB
    ports:
      - "9000:9000"  # RESTful API & WebSocket 端口 其中 /api/user/sync 为 WebSocket 接口地址
    volumes:
      - ./storage:/fast-note-sync/storage  # 数据存储
      - ./config:/fast-note-sync/config    # 配置文件
```

启动服务：

```bash
docker compose up -d
```

-----

### 方式三：手动二进制安装

从 [Releases](https://github.com/haierkeys/fast-note-sync-service/releases) 下载对应系统的最新版本，解压后运行：

```bash
./fast-note-sync-service run -c config/config.yaml
```

## 📖 使用指南

1.  **访问管理面板**：
    在浏览器打开 `http://{服务器IP}:9000`。
2.  **初始化设置**：
    首次访问需注册账号。*(安全提示：若服务暴露在公网，请在完成首个账号注册后，立即在配置文件 `config.yaml` 中设置 `user.register-is-enable: false` 关闭公开注册，并将 `user.admin-uid` 设置为您的管理员 UID（例如 `1`）；设置 `admin-uid > 0` 后，本地文件系统备份 `localfs` 也将仅限管理员使用。)*
3.  **配置客户端**：
    登录管理面板，点击 **“复制 API 配置”**。
4.  **连接 Obsidian**：
    打开 Obsidian 插件设置页面，粘贴刚才复制的配置信息即可。


## ⚙️ 配置说明

默认配置文件为 `config.yaml`，程序会自动在 **根目录** 或 **config/** 目录下查找。

查看完整配置示例：[config/config.yaml](https://github.com/haierkeys/fast-note-sync-service/blob/master/config/config.yaml)

部署与运维手册：[配置项参考](runbook/configuration.zh-CN.md) · [反向代理与内网访问](runbook/reverse-proxy.zh-CN.md) · [升级指南](runbook/upgrade.zh-CN.md) · [排错与常见问题](runbook/troubleshooting.zh-CN.md)

## 🌐 Nginx 反代配置示例

查看完整配置示例：[https-nginx-example.conf](https://github.com/haierkeys/fast-note-sync-service/blob/master/scripts/https-nginx-example.conf)

## 🧰 MCP (模型上下文协议) 支持

FNS 现已原生支持 **MCP (Model Context Protocol)**，并同时提供 **SSE** 和 **StreamableHTTP** 两种传输协议。

您可以将 FNS 作为 MCP 服务端直接接入 Cherry Studio、Cursor、Claude Code、hermes-agent 等兼容的 AI 客户端。接入后，AI 即可具备读写私人笔记和附件的能力。同时，所有由 MCP 产生的修改，都会通过 WebSocket 实时同步到您的各个设备终端。

如需使用 Stytch 配置受 OAuth 保护的 MCP 部署，请阅读 [MCP OAuth 与 Stytch 运行手册](runbook/mcp-oauth-stytch.zh-CN.md)。

### 通用请求头参数

无论使用哪种传输模式，均支持以下请求头：

- **鉴权 Header**：`Authorization: Bearer <您的 API Token>`（在 WebGUI 的复制 API 配置中获取）
- **可选 Header**：`X-Default-Vault-Name: <笔记库名称>`（用于指定 MCP 操作的默认笔记库，若工具调用时未指定 `vault` 参数，则使用此值）
- **可选 Header**：`X-Client: <客户端类型>`（用于连接 MCP 的客户端类型，如：Cherry Studio / OpenClaw）
- **可选 Header**：`X-Client-Version: <客户端版本>`（用于连接 MCP 的客户端版本，如：1.1）
- **可选 Header**：`X-Client-Name: <客户端名称>`（用于连接 MCP 的客户端名称，如：Mac）

---

### 接入配置：StreamableHTTP 模式（推荐）

StreamableHTTP 是 MCP 生态的标准传输协议，单个端点即可完成请求，对防火墙更友好，被较新的 MCP 客户端（如 Claude Code、hermes-agent）原生支持。

- **接口地址**：`http://<您的服务器IP或域名>:<端口>/api/mcp`
- **请求方式**：`POST`（发送请求/通知）、`GET`（监听服务端推送）、`DELETE`（终止会话）

#### 示例：Claude Code / hermes-agent / Cursor 等

*(注：请将 `<ServerIP>`、`<Port>`、`<Token>` 和 `<VaultName>` 替换为您自己的实际信息)*

```json
{
  "mcpServers": {
    "fns": {
      "url": "http://<ServerIP>:<Port>/api/mcp",
      "type": "http",
      "headers": {
        "Content-Type": "application/json",
        "Authorization": "Bearer <Token>",
        "X-Default-Vault-Name": "<VaultName>",
        "X-Client": "<Client>",
        "X-Client-Version": "<ClientVersion>",
        "X-Client-Name": "<ClientName>"
      }
    }
  }
}
```

---

### 接入配置：SSE 模式（向后兼容）

SSE 模式为旧版传输协议，仍完整保留以保持向后兼容，适用于仅支持 SSE 的 MCP 客户端（如 Cherry Studio）。

- **接口地址**：`http://<您的服务器IP或域名>:<端口>/api/mcp/sse`

#### 示例：Cherry Studio / Cline 等

*(注：请将 `<ServerIP>`、`<Port>`、`<Token>` 和 `<VaultName>` 替换为您自己的实际信息)*

```json
{
  "mcpServers": {
    "fns": {
      "url": "http://<ServerIP>:<Port>/api/mcp/sse",
      "type": "sse",
      "headers": {
        "Content-Type": "application/json",
        "Authorization": "Bearer <Token>",
        "X-Default-Vault-Name": "<VaultName>",
        "X-Client": "<Client>",
        "X-Client-Version": "<ClientVersion>",
        "X-Client-Name": "<ClientName>"
      }
    }
  }
}
```

## 🔗 客户端 & 客户端插件 & 协作项目

* Obsidian Fast Note Sync 插件
  * [Obsidian Fast Note Sync Plugin](https://github.com/haierkeys/obsidian-fast-note-sync) / [cnb.cool 镜像库](https://cnb.cool/haierkeys/obsidian-fast-note-sync)
* 三方客户端
  * [FastNodeSync-CLI ](https://github.com/Go1c/FastNodeSync-CLI) 一款基于 Python 和 FNS WebSocket 同步协议实现的双向实时同步的命令行客户端, 适用于无 GUI 的 Linux 服务器环境（如 OpenClaw），实现与 Obsidian 桌面/移动端等价的同步能力。
  * [go-fast-note-sync](https://github.com/erichll/go-fast-note-sync) 一款基于 Go 和 FNS WebSocket 同步协议的 Go CLI 后台同步守护进程，主要面向 Linux 无头（headless）环境，同时也支持 macOS 和 Windows。
  * [Fast-note-sync-docker](https://github.com/youpingfang/obsidian-note-sync-docker) 一款基于 Docker ， Python ， FNS WebSocket 同步协议 的 快速容器化部署方案，实现 笔记库和配置文件到远程服务器。
* 协作项目
  * [Share to Save](https://github.com/chenxiccc/Obsidian-Share-to-Save) 是一款 Obsidian 插件，将分享的网页 URL 自动下载为 Markdown 笔记。
