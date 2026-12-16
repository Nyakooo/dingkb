# DingKB

将本机钉钉聊天记录增量同步到本地 SQLite 的单机知识库工具——零 CGO、单二进制、纯本地运行，提供 **终端界面（TUI）**、**本地网页浏览**、**零停机全量备份** 与 **RESTful / MCP 开放服务**。

## 核心特性

- **本机增量归档**：只读快照解密钉钉加密库（含 WAL），增量去重写入本地 SQLite + FTS5 全文索引。
- **双端浏览体验**：现代化浅/深色网页界面（支持群组/人名/正文分级搜索、灯箱预览、Markdown 与表态）+ 自适应卡片终端界面。
- **开放查询服务**：后台常驻进程内置 RESTful API 与 MCP（HTTP / Stdio 双模式），方便脚本与 AI Agent 按人、群组、时间与关键词检索记录。
- **轻量与自维护**：支持多线程无损 PNG 压缩、零停机全量热备份（ZIP）、以及带进度条的 GitHub Release 一键更新。

---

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

安装完成后运行 `dingkb` 打开终端界面，自动识别本机钉钉账号后即可启动后台同步。

<details>
<summary>从源码构建（需要 Go 1.25+）</summary>

```bash
# Linux / macOS
go build -o dingkb .
./dingkb

# Windows (PowerShell)
go build -o dingkb.exe .
.\dingkb.exe
```

</details>

---

## 常用命令

| 命令 | 说明 |
| --- | --- |
| `dingkb` | 打开终端界面（TUI） |
| `dingkb start` / `stop` | 启动或停止常驻后台（定时同步 + 本地网页 `52745` + RESTful/MCP `47639`） |
| `dingkb status` / `sync` | 查看后台进度与访问地址 / 触发立即同步 |
| `dingkb web` | 快捷打开本地网页（后台未运行时自动唤醒，不占用终端） |
| `dingkb mcp` | 以 Stdio 模式运行 MCP 服务（供本地 AI 客户端直接拉起） |
| `dingkb backup [路径.zip]` | 零停机全量热备份（数据库快照 + 全部静态资源 + 配置） |
| `dingkb update [--check]` | 检查并带进度条自动更新至 GitHub 最新 Release |
| `dingkb version` | 查看当前版本号（`-v` / `--version`） |

---

## 界面与快捷键

- **网页端（`dingkb web`）**：
  - 顶部支持一键切换「跟随系统 / 白天 / 黑夜」，`/` 聚焦搜索（支持群名、人名、正文），`,` 进入管理面板。
  - 管理面板含 **后台管理 (`B`)**、**资源占用与无损压缩/全量导出 (`R`)**、**开放服务与在线调试台 (`A`)**。
- **终端界面（`dingkb`）**：
  - 账号目录、UID、版本自动识别并只读展示；支持 `60×20` 最小尺寸保护与大窗口自适应平铺。
  - `↑/↓`（`j/k`）移动 · `Enter` 编辑/执行 · `←/→` 调同步间隔 · `w` 保存 · `s/t` 启停 · `y` 同步 · `r` 刷新 · `d` 重检账号 · `e` 展开/收起阶段 · `q` 退出。

---

## 对外开放服务（RESTful & MCP）

由常驻后台进程固定监听本机 **`127.0.0.1:47639`** 提供（关闭网页后持续在线），外部调用需携带 `Authorization: Bearer <token>` 或 `X-API-Key: <token>`（可在网页「管理 → 开放服务」一键查看、复制配置并在线调试）。

| 协议 / 端点 | 用途 |
| --- | --- |
| `GET /api/v1/schema` | 自描述接口：获取全部 RESTful 参数规范与 MCP Tools Schema |
| `GET /api/v1/health` | 服务健康状态与会话/消息统计 |
| `GET /api/v1/conversations` | 查询会话列表（`kind`, `q`, `limit`） |
| `GET /api/v1/messages` | 多条件过滤查询消息（`conversation`, `kind`, `sender`, `q`, `since`, `until`, `limit`, `order`, `cursor`） |
| `GET /api/v1/person/recent` | 获取某人近期聊天记录（`name`, `sender_id`, `scope`, `since`, `q`, `limit`, `order`, `cursor`） |
| `GET /api/v1/group/recent` | 获取群组近期聊天记录（`name`, `sender`, `since`, `q`, `limit`, `order`, `cursor`） |
| `POST /mcp` / `dingkb mcp` | MCP 服务（Streamable HTTP 与 Stdio 双模式，内置 5 个查询工具） |

三个消息接口及对应 MCP 工具每页最多返回 200 条。若 `has_more` 为 true，保持筛选条件不变，把返回的 `next_cursor` 作为下一次请求的 `cursor`，即可继续读取更早的消息。`order=asc` 仅按时间正序排列当前页。相对时间以第一页查询时刻为准。

按联系人查询时，`sender_id` 优先于 `name`。单聊按完整 UID 匹配参与者，包含双方发言，群聊仅返回该 UID 的发言。

> `since` / `until` 支持相对时间（`30m`、`24h`、`7d`、`2w`）、`YYYY-MM-DD`、`RFC3339` 或时间戳；留空则按最新时间直接返回。

---

## 数据目录与备份

| 内容 | 默认位置 |
| --- | --- |
| 数据库与全文索引 | `Documents/DingKB/dingkb.db`（WAL 模式） |
| 附件 / 缩略图 / 头像 | `Documents/DingKB/{attachments,thumbnails,avatars}/` |
| 配置与运行状态 | Windows `%APPDATA%\DingKB` · Linux `~/.config/DingKB` · macOS `~/Library/Application Support/DingKB` |

- **无损 PNG 压缩**：在「管理 → 资源占用」中运行。对符合条件的图片使用精确调色板或移除完全不透明的 Alpha 通道，不缩放、不近似取色。保留原有元数据，仅更新 DingKB 压缩标记，文件变小才替换。旧版已处理或跳过的 PNG 会在下一次手动压缩时重新检查一次，历史节省量会累加。
- **全量热备份**：在网页「管理 → 资源占用」点击 **全量打包导出 (.zip)**，或执行 `dingkb backup`。通过 SQLite `VACUUM INTO` 热快照 + 混合压缩策略（数据库/文本 `Deflate`，图片/音视频 `Store` 直存）高速流式生成，内含 `manifest.json`（含 `SHA-256` 校验）、数据库、全部静态资源与配置。
- 请将备份保存到知识库的 `attachments`、`thumbnails`、`avatars` 目录之外，避免备份包含自身。
- 备份包内的 `config/config.json` 含本机 API Token，请仅保存在个人私有存储中。

---

## 跨平台支持

| 平台 | 构建与同步 | 2950 卡片内存还原 | 验证状态 |
| --- | --- | --- | --- |
| **Windows** | 完整支持 | 支持（只读扫描本机钉钉进程） | 已验证 |
| **Linux** | 完整支持 | 暂不支持 | 已基于 Linux 钉钉 9.0.0 验证 |
| **macOS** | 支持构建与多目录发现 | 暂不支持 | 尚未在真实 macOS 钉钉数据验证 |

<details>
<summary>展开查看：卡片还原、资源补全限流与 macOS 目录说明</summary>

- **同步与卡片还原**：首次同步直接读取钉钉本机加密库，不迁移或删除旧版 Markdown；撤回前已归档的记录保留。Windows 下只读扫描钉钉进程中已加载的 2950 卡片，原始结构缓存至 SQLite 以便后续重解析；客户端升级可能影响内存格式。
- **资源补全与缩略图**：每次同步优先从本机唯一同名缓存补全；联网补全仅访问 `https://down.dingtalk.com` 与 `https://down-cdn.dingtalk.com`（遵循系统代理与 TLS 校验，单文件上限 32 MiB，每轮附件最多 8 个、个人/群头像各最多 32 个，失败退避 6 小时）；支持为 JPEG/PNG/GIF 生成缩略图。
- **macOS 账号发现目录**：依次查找 `~/Library/Application Support/DingTalkMac`、`~/Library/Application Support/DingTalk` 及沙盒目录 `~/Library/Containers/5ZSL2CJU2T.com.dingtalk.mac/Data/Library/Application Support/DingTalkMac`，终端需具备对应目录读取权限。

</details>

---

## 许可与致谢

- 源码参考 [dingwave-V3](https://github.com/E2ern1ty/dingwave-V3)，许可见 [THIRD_PARTY_LICENSES/dingwave-V3.txt](THIRD_PARTY_LICENSES/dingwave-V3.txt)。
- 本项目采用 [Apache License 2.0](LICENSE) 许可，Copyright 2026 Nyakooo。
