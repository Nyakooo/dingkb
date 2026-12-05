# DingKB（Windows）

DingKB 从本机钉钉客户端数据库生成可编辑的 Markdown 聊天记录。参考 [dingwave-V3](https://github.com/E2ern1ty/dingwave-V3) 的数据库解密、数据结构和消息格式。仅处理本机已有的数据，不连接钉钉服务器。

## 构建与启动

需要 Go 1.25 或更新版本：

```powershell
go build -o dingkb.exe .
.\dingkb.exe
```

首次进入终端菜单后确认文档目录、钉钉账号目录、UID 和数据库版本，选择“保存设置”，再选择“启动后台”。程序会尝试自动查找唯一的钉钉账号目录，并从本机日志中识别 V3 UID，以数据库文件头校验候选；无法识别时需要手动填写。UID 是数字账号 ID，不是 `_v3` 文件夹名。

把 `dingkb.exe` 放入 PATH 后，也可使用：

```powershell
dingkb start   # 启动后台并立即同步
dingkb status  # 查看进程和最近同步结果
dingkb sync    # 请求立即同步
dingkb stop    # 等待当前同步结束并停止
```

设置变更后重启后台生效。后台关闭终端后继续运行，不会自动开机启动。配置和运行状态位于 `%APPDATA%\DingKB`；默认输出为 Windows 当前用户实际的“文档”文件夹下 `DingKB`。后台本机控制接口使用 127.0.0.1:47639，不向网络提供访问。

## 文件组织

每个单聊、群聊按本机时间每天一份 Markdown；文件夹名包含会话标识摘要，避免重名。图片和附件复制到对应 Markdown 同一目录，未缓存的附件记录名称。文本、图片、语音、文件和常见富文本会提取可读内容；暂不能识别的类型保留原始内容。资料来源只有本机，客户端未保存的内容无法导出。

`.dingkb/index.json` 是去重索引，`.dingkb/pending.json` 用于中断恢复。不要手动修改或删除这两个文件。Markdown 可以自由编辑；后续同步保留原有内容并追加新消息。程序不会同步撤回或修改，已同步消息即使手动删除也不会自动恢复。用户更改输出目录后，新目录会作为独立知识库首次导出。

每次同步复制并解密本机数据库及有效 WAL 快照，校验快照和 SQLite，再按消息标识去重；数据库持续变化可能导致本轮同步失败，后台会在下次间隔重试。请通过 `status` 检查错误。首次同步可能需要较长时间和磁盘空间。

## 测试

```powershell
go test ./...
```

源码包含基于 MIT 许可的 dingwave-V3 实现思路；其许可见 `THIRD_PARTY_LICENSES/dingwave-V3.txt`。
