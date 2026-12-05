# DingKB（Windows）

DingKB 将本机钉钉聊天记录同步到本地 SQLite，通过终端和网页浏览。消息、会话、联系人名称、资源映射和搜索索引存入 `Documents/DingKB/dingkb.db`，资源和缩略图保存在同目录的 `attachments/`、`thumbnails/`。数据库路径可在 TUI 修改。

## 使用

需要 Go 1.25 或更新版本：

```powershell
go build -o dingkb.exe .
.\dingkb.exe              # 打开终端界面
.\dingkb.exe start        # 启动后台并立即同步
.\dingkb.exe status       # 查看同步进度
.\dingkb.exe sync         # 请求立即同步
.\dingkb.exe stop         # 当前安全写入结束后停止
.\dingkb.exe web          # 打开本地聊天网页；Ctrl+C 关闭
```

TUI 使用方向键或 `j/k` 选择、Enter 编辑或执行、`q` 退出；编辑时 Enter 确认，Esc 取消。首次需确认并保存钉钉目录、UID 和版本。Windows 下会尝试自动识别账号目录及数字 UID，并校验解密；识别失败时可手动设置。

后台默认每十分钟同步一次。网页首屏加载 50 条，向上滚动加载更早消息；可按会话、消息搜索。较长关键词使用 SQLite FTS5 trigram 索引，少于三个字符时使用兼容查询。网页仅监听本机随机端口，地址包含临时访问凭据，请勿分享。

## 迁移和资源

首次同步直接从钉钉本机数据库读取历史消息并写入 SQLite。程序不会读取、迁移或删除旧版 Markdown 文件。

新同步不再生成 Markdown 文件。原始富文本和附件元数据保存在数据库中；未知消息类型会显示类型提示。仅能同步本机客户端可获取的数据，撤回前已保存的记录继续保留。

每次同步重查本地资源缓存，仅在同名候选唯一时补全。用户允许联网补全：程序只尝试 `https://down.dingtalk.com` 资源，遵循系统代理与 TLS 校验；失败、过期、需要登录、跨域重定向或超过 32 MiB 的资源保持缺失，每轮最多尝试 8 个，失败后至少 6 小时重试。对于支持的 JPEG、PNG、GIF 图片生成缩略图，其余格式保留原图。显示的资源状态与实际客户端缓存或链接权限有关。

同步配置和状态位于 `%APPDATA%\DingKB`。`dingkb.db` 运行时可能伴随 `-wal`、`-shm` 文件；备份时请先停止后台与网页，再复制整个 DingKB 数据目录。源码参考 [dingwave-V3](https://github.com/E2ern1ty/dingwave-V3)，许可见 `THIRD_PARTY_LICENSES/dingwave-V3.txt`。

## 许可

本项目采用 [Apache License 2.0](LICENSE) 许可，Copyright 2026 Nyakooo。第三方组件与参考实现的许可见 `THIRD_PARTY_LICENSES/`。


