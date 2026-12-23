# 应用内更新

桌面端支持在应用内检查、下载、校验并安装新版本，安装完成后自动重启。

- 自动检查：应用启动时以及从后台切回前台时，都会静默检查一次更新（失败不提示）
- 检查更新：macOS 菜单栏 **文件 → 检查更新...**
- 更新详情：配置页的“应用更新”区块显示当前版本、最新版本和发布说明；如果当前版本落后多个版本，会依次显示中间所有版本的发布说明
- 下载安装：显示百分比进度，校验 `release.json` 中的 SHA256 后替换应用并自动重启

[查看界面截图](screenshots.md)

## 版本清单

发布时会在版本目录生成 `release.json`，并同步到：

- `https://dl.uiauto.dev/updates/latest.json`
- `https://dl.uiauto.dev/<version>/release.json`

`release.json` 的 `history` 字段会附带历史版本的发布说明（发布 workflow 从 GitHub Releases 汇总，并去掉当前版本；清理时会过滤空说明，最多保留最近的 100 个版本且序列化不超过 128KB）。
客户端只读取 `updates/latest.json`，会筛选出当前版本之后到最新版本之间的所有发布说明，安装包和 SHA256 都来自同一份清单。
