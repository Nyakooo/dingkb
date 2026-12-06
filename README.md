# DingKB

DingKB 将本机钉钉聊天记录同步到本地 SQLite，通过终端界面和网页浏览。

## 环境要求

- Windows、Linux 或 macOS
- Go 1.25 或更新版本

## 快速开始

```powershell
go build -o dingkb.exe .
.\dingkb.exe          # 打开终端界面
```

Linux/macOS 使用 `go build -o dingkb .` 构建，运行 `./dingkb`。首次使用时需确认并保存钉钉目录、UID 和版本。程序会尝试自动识别账号目录及数字 UID，并校验解密；识别失败时可手动设置。

## 命令

| 命令 | 说明 |
| --- | --- |
| `dingkb` | 打开终端界面 |
| `dingkb start` | 启动后台并立即同步 |
| `dingkb status` | 查看同步进度 |
| `dingkb sync` | 请求立即同步 |
| `dingkb stop` | 当前安全写入结束后停止 |
| `dingkb web` | 打开本地聊天网页，`Ctrl+C` 关闭 |

## 使用说明

### 终端界面（TUI）

- 方向键或 `j` / `k`：移动选择
- `Enter`：编辑或执行
- `q`：退出
- 编辑时 `Enter` 确认，`Esc` 取消

### 后台同步

- 默认每十分钟同步一次。
- 状态与配置位于 Windows 的 `%APPDATA%\DingKB`、Linux 的 `$XDG_CONFIG_HOME/DingKB`（默认 `~/.config/DingKB`）或 macOS 的 `~/Library/Application Support/DingKB`。

### 网页浏览

- 首屏加载 50 条，向上滚动加载更早消息。
- 顶部外观菜单可选择跟随系统、白天或黑夜，选择保存在当前浏览器。
- 支持按会话、消息搜索；较长关键词使用 SQLite FTS5 trigram 索引，少于三个字符时使用兼容查询。
- 仅监听本机随机端口，地址包含临时访问凭据，请勿分享。

## 数据与资源

| 内容 | 位置 |
| --- | --- |
| 消息、会话、联系人名称、资源映射、搜索索引 | `Documents/DingKB/dingkb.db` |
| 附件资源 | `Documents/DingKB/attachments/` |
| 缩略图 | `Documents/DingKB/thumbnails/` |
| 同步配置与状态 | `%APPDATA%\DingKB` |

- 数据库路径可在 TUI 中修改。
- `dingkb.db` 运行时可能伴随 `-wal`、`-shm` 文件。

## 迁移说明

- 首次同步直接从钉钉本机数据库读取历史消息并写入 SQLite，不会读取、迁移或删除旧版 Markdown 文件。
- 新同步不再生成 Markdown 文件，原始富文本和附件元数据保存在数据库中；未知消息类型会显示类型提示。
- Windows 同步时会只读检查本机钉钉进程中已加载的 2950 卡片，按实例 ID 和修改时间还原文本、链接、表格和列表；群机器人的 Markdown 消息也支持多个片段。匹配到的卡片原始结构保存在本机 SQLite，便于后续重新解析。无法完整解析时会显示提示并保留上次完整内容；未加载或内存不可读时可能仍显示占位文字。读取依赖钉钉当前内部数据格式，客户端更新后可能失效，且会增加同步耗时。
- 仅能同步本机客户端可获取的数据；撤回前已保存的记录继续保留。

## 资源补全

- 每次同步重查本地资源缓存，仅在同名候选唯一时补全。
- 联网补全仅尝试 `https://down.dingtalk.com` 和 `https://down-cdn.dingtalk.com` 资源，遵循系统代理与 TLS 校验；头像在本地缓存缺失时会尝试公开的钉钉 CDN 地址；Linux 和 macOS 还会尝试从本机钉钉日志匹配已加载头像的图片地址。
- 失败、过期、需要登录、跨域重定向或超过 32 MiB 的资源保持缺失；每轮最多尝试 8 个附件，个人头像和群头像各最多尝试 32 个，失败后至少 6 小时重试。
- 对支持的 JPEG、PNG、GIF 图片生成缩略图，其余格式保留原图。
- 显示的资源状态与实际客户端缓存或链接权限有关。

## 备份

备份时请先停止后台与网页，再复制整个 DingKB 数据目录。

## 源码参考与许可

- 源码参考 [dingwave-V3](https://github.com/E2ern1ty/dingwave-V3)，许可见 `THIRD_PARTY_LICENSES/dingwave-V3.txt`。
- 本项目采用 [Apache License 2.0](LICENSE) 许可，Copyright 2026 Nyakooo。第三方组件与参考实现的许可见 `THIRD_PARTY_LICENSES/`。

## Linux 和 macOS 支持情况

程序支持在 Linux 和 macOS 构建，网页、终端界面和后台使用相同的本地归档格式。已使用 Linux 钉钉 9.0.0 的本机数据库验证自动识别、同步和增量去重；其他版本的目录和数据库格式可能不同。macOS 钉钉真实数据尚未验证。自动识别失败时可在终端界面手动填写账号目录、UID 和版本。Linux/macOS 暂不支持扫描钉钉进程内存还原 2950 卡片，相关消息可能显示占位文字；进程资源指标仅统计网页进程。

### macOS 设置

程序会在 `~/Library/Application Support/DingTalkMac`、`~/Library/Application Support/DingTalk` 和钉钉应用沙盒目录 `~/Library/Containers/5ZSL2CJU2T.com.dingtalk.mac/Data/Library/Application Support/DingTalkMac` 查找账号。首次运行需确认账号目录、UID 和版本；识别失败时可手动填写。终端需要对钉钉数据目录有读取权限。

macOS 的账号发现、解密、后台进程、资源恢复和浏览器启动尚未在真实 macOS 钉钉环境验证；不同客户端版本可能有差异。
