# DingKB

DingKB 将本机钉钉聊天记录增量同步到本地 SQLite，提供 **终端界面（TUI）**、**本地网页浏览与管理**、**全量热备份**，以及面向外部脚本和 AI Agent 的 **RESTful API / MCP 开放服务**。

## 环境要求

- Windows、Linux 或 macOS
- Go 1.25 或更新版本

## 快速开始

### 一键安装（推荐）

**Linux / macOS**：

```bash
curl -fsSL https://raw.githubusercontent.com/Nyakooo/dingkb/master/install.sh | sh
```

**Windows (PowerShell)**：

```powershell
irm https://raw.githubusercontent.com/Nyakooo/dingkb/master/install.ps1 | iex
```

> 安装脚本会自动识别系统与架构（amd64/arm64），从 GitHub Latest Release 下载并校验 SHA-256，安装完成后直接运行 `dingkb` 即可；后续可通过 `dingkb update` 一键升级。

### 从源码构建

```bash
# Linux / macOS
go build -o dingkb .
./dingkb              # 打开终端界面

# Windows (PowerShell)
go build -o dingkb.exe .
.\dingkb.exe          # 打开终端界面
```

首次运行时，程序会自动扫描本机钉钉账号目录、识别数字 UID 与数据库版本并校验解密；在终端界面确认文档保存路径与同步间隔后即可启动后台同步。

## 命令一览

| 命令 | 说明 |
| --- | --- |
| `dingkb` | 打开终端界面（TUI） |
| `dingkb start` | 启动后台常驻服务（定时同步 + RESTful/MCP 开放服务）并立即同步 |
| `dingkb status` | 查看后台同步状态与进度 |
| `dingkb sync` | 请求后台立即执行一次同步 |
| `dingkb stop` | 等待当前安全写入完成后停止后台 |
| `dingkb web` | 启动本地网页浏览与管理界面，`Ctrl+C` 关闭 |
| `dingkb mcp` | 以 Stdio 模式运行 MCP 服务（供本地 AI 客户端直接拉起，无需启动网页或后台） |
| `dingkb backup [路径.zip]` | 零停机全量打包导出数据库热快照、静态资源与配置 |
| `dingkb update [--check]` | 检查 GitHub 最新 Release 并带进度条自动更新（`--check` 仅检查） |
| `dingkb version` | 查看当前版本号（支持 `-v` / `--version`） |

## 使用说明

### 终端界面（TUI）

采用自适应卡片布局（最小支持 `60×20`，大窗口自动平铺，窄屏自动折叠早期同步阶段），账号信息为自动识别只读展示：

- `↑` / `↓` 或 `j` / `k`：移动选择
- `Enter`：编辑设置或执行操作；编辑时 `Enter` 确认，`Esc` 取消
- `←` / `→` 或 `h` / `l`：在「同步间隔」上快速增减分钟数
- 快捷操作：`w` 保存设置 · `r` 刷新状态 · `s` 启动后台 · `t` 停止后台 · `y` 立即同步 · `d` 重新检测账号 · `e` 展开/收起全部同步阶段 · `q` 退出

### 后台同步与常驻服务

- 默认每 10 分钟增量同步一次，控制与开放服务固定监听本机 `127.0.0.1:47639`。
- 状态与配置位于：
  - Windows：`%APPDATA%\DingKB`
  - Linux：`$XDG_CONFIG_HOME/DingKB`（默认 `~/.config/DingKB`）
  - macOS：`~/Library/Application Support/DingKB`

### 网页浏览与管理

- 默认监听 `http://127.0.0.1:52745/`（端口被占用时自动回退随机端口），仅限本机访问。
- **聊天浏览**：首屏加载 50 条，向上滚动游标分页加载更早消息；支持图片/头像灯箱预览、Markdown 表格与有序列表渲染、表情表态展示。
- **主题切换**：顶部「外观」分段按钮支持一键切换「跟随系统 / 白天 / 黑夜」，偏好保存在当前浏览器。
- **搜索**：支持按**群组名称、联系人/发送人姓名与消息正文**检索（按相关性分级排序）；≥3 字符走 SQLite FTS5 trigram 索引，短词自动兼容查询；会话内搜索支持高亮与 `P` / `N` 上下条跳转。
- **管理面板（快捷键 `,`）**：
  - **后台管理 (`B`)**：查看运行状态、同步阶段耗时、启停后台与修改文档路径/同步间隔。
  - **资源占用 (`R`)**：实时查看 CPU/内存与各类磁盘占用，支持按类别多线程无损压缩 PNG（可随时停止并断点续压），支持一键**全量打包导出 (.zip)**。
  - **开放服务 (`A`)**：查看 RESTful / MCP 接入地址与 Token、展开接口参数文档、一键复制 cURL / MCP 配置并在页面内直接调试调用。

## 对外开放服务（RESTful & MCP）

RESTful API 与 MCP Streamable HTTP 托管在**常驻后台进程**（`127.0.0.1:47639`），关闭 `dingkb web` 后依然持续可用；外部调用需携带 `Authorization: Bearer <token>` 或 `X-API-Key: <token>`（Token 可在网页「管理 → 开放服务」查看或复制）。

### RESTful 端点

| 方法与路径 | 说明 |
| --- | --- |
| `GET /api/v1/health` | 服务健康检查与会话/消息统计 |
| `GET /api/v1/schema` | 自描述接口：返回全部端点参数规范与 MCP Tools Schema |
| `GET /api/v1/conversations` | 查询会话列表（`kind`, `q`, `limit`） |
| `GET /api/v1/messages` | 多条件过滤查询消息（`conversation`, `kind`, `sender`, `q`, `since`, `until`, `limit`, `order`） |
| `GET /api/v1/person/recent` | 获取某人近期聊天信息（`name`, `scope`, `since`, `q`, `limit`, `order`） |
| `GET /api/v1/group/recent` | 获取群组近期聊天信息（`name`, `sender`, `since`, `q`, `limit`, `order`） |

> 时间参数 `since` / `until` 支持相对时间（如 `30m`、`24h`、`7d`、`2w`）、`YYYY-MM-DD`、`RFC3339` 及时间戳；不传 `since` 时按最新时间直接返回。

### MCP 接入

同时支持两种模式，暴露 4 个内置工具（`list_conversations`、`query_messages`、`get_person_recent_messages`、`get_group_recent_messages`）：

- **Streamable HTTP**：`POST http://127.0.0.1:47639/mcp`（需后台运行，携带 Bearer Token）
- **Stdio**：在客户端配置命令 `dingkb mcp`（无需预先启动后台或网页，按需直连本地 `dingkb.db`）

## 数据与资源

| 内容 | 位置 |
| --- | --- |
| 消息、会话、联系人名称、资源映射、卡片缓存、全文索引 | `Documents/DingKB/dingkb.db` |
| 原始附件资源 | `Documents/DingKB/attachments/` |
| 图片缩略图 | `Documents/DingKB/thumbnails/` |
| 个人与群头像 | `Documents/DingKB/avatars/` |
| 同步配置与状态 | 系统配置目录下的 `DingKB/` |

- 文档路径可在 TUI 或网页「管理 → 后台管理」中修改。
- `dingkb.db` 运行时使用 WAL 模式，可能伴随 `-wal`、`-shm` 文件。

## 全量备份

支持**零停机热备份**（后台正常运行时也可直接导出，无需停止同步）：

- **网页端**：「管理 → 资源占用」点击 **全量打包导出 (.zip)**，流式下载不占双倍磁盘。
- **命令行**：执行 `dingkb backup [输出路径.zip]`。
- 备份包内含 `manifest.json`（含统计与 `SHA-256` 校验）、通过 SQLite `VACUUM INTO` 生成的一致性 `data/dingkb.db`、全部 `attachments/`、`thumbnails/`、`avatars/` 以及 `config/` 配置与状态文件。采用混合压缩策略（数据库/文本 `Deflate`，已压缩图片/音视频 `Store` 直存）兼顾体积与极速 IO。

> [!NOTE]
> 全量备份中的 `config/config.json` 包含本机 API Token 与路径配置，请妥善保存在本地或私有存储，切勿分享给他人。

## 同步与卡片还原说明

- 首次同步直接从钉钉本机加密数据库读取历史消息并写入 SQLite，不会读取、迁移或删除旧版 Markdown 文件。
- 原始富文本和附件元数据保存在数据库中；仅能同步本机客户端可获取的数据，撤回前已保存的记录继续保留。
- Windows 同步时会只读检查本机钉钉进程中已加载的 2950 卡片，按实例 ID 和修改时间还原文本、链接、表格和列表；群机器人的 Markdown 消息也支持多个片段。匹配到的卡片原始结构保存在本机 SQLite 便于后续重新解析；未加载或内存不可读时可能显示占位文字。

## 资源补全

- 每次同步重查本地资源缓存，仅在同名候选唯一时补全。
- 联网补全仅尝试 `https://down.dingtalk.com` 和 `https://down-cdn.dingtalk.com` 资源，遵循系统代理与 TLS 校验；头像在本地缓存缺失时会尝试公开的钉钉 CDN 地址；Linux 和 macOS 还会尝试从本机钉钉日志匹配已加载头像的图片地址。
- 失败、过期、需要登录、跨域重定向或超过 32 MiB 的资源保持缺失；每轮最多尝试 8 个附件，个人头像和群头像各最多尝试 32 个，失败后至少 6 小时重试。
- 对支持的 JPEG、PNG、GIF 图片生成缩略图，其余格式保留原图。

## Linux 和 macOS 支持情况

程序支持在 Linux 和 macOS 构建，网页、终端界面和后台使用相同的本地归档格式。已使用 Linux 钉钉 9.0.0 的本机数据库验证自动识别、同步和增量去重；其他版本的目录和数据库格式可能不同。macOS 钉钉真实数据尚未验证。Linux/macOS 暂不支持扫描钉钉进程内存还原 2950 卡片，相关消息可能显示占位文字；进程资源指标仅统计网页进程。

### macOS 设置

程序会在 `~/Library/Application Support/DingTalkMac`、`~/Library/Application Support/DingTalk` 和钉钉应用沙盒目录 `~/Library/Containers/5ZSL2CJU2T.com.dingtalk.mac/Data/Library/Application Support/DingTalkMac` 查找账号。终端需要对钉钉数据目录有读取权限。

macOS 的账号发现、解密、后台进程、资源恢复和浏览器启动尚未在真实 macOS 钉钉环境验证；不同客户端版本可能有差异。

## 源码参考与许可

- 源码参考 [dingwave-V3](https://github.com/E2ern1ty/dingwave-V3)，许可见 `THIRD_PARTY_LICENSES/dingwave-V3.txt`。
- 本项目采用 [Apache License 2.0](LICENSE) 许可，Copyright 2026 Nyakooo。第三方组件与参考实现的许可见 `THIRD_PARTY_LICENSES/`。
