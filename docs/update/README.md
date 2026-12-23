# 应用内更新

桌面端支持在应用内检查、下载、校验并安装新版本，安装完成后自动重启。

- 自动检查：应用启动时以及从后台切回前台时，都会静默检查一次更新（失败不提示）
- 检查更新：macOS 菜单栏 **文件 → 检查更新...**
- 更新详情：配置页的“应用更新”区块显示当前版本、最新版本和发布说明；如果当前版本落后多个版本，会异步加载并依次显示当前版本之后到最新版本的所有发布说明
- 下载安装：显示百分比进度，校验 `release.json` 中的 SHA256 后替换应用并自动重启

[查看界面截图](screenshots.md)

## 版本清单

发布时会在版本目录生成 `release.json`，并同步到：

- `https://dl.uiauto.dev/updates/latest.json`
- `https://dl.uiauto.dev/<version>/release.json`

客户端只读取 `updates/latest.json`，安装包和 SHA256 都来自同一份清单。

## 历史版本发布说明

`GET /api/v1/update/releases` 返回当前版本（不含）到最新版本（含）之间所有版本的发布说明，按版本号倒序排列：

- 服务端通过 `https://get.uiauto.dev/api/versions` 获取全部版本号，筛选出中间的版本
- 再逐个请求 `https://dl.uiauto.dev/<version>/release.json` 获取发布说明并合并返回
- 单个中间版本读取失败时跳过，最新版本读取失败时回退到 `latest.json` 的字段
- 配置页单独异步请求该接口，不阻塞更新检查；失败时回退显示 `latest.json` 中的最新版本说明
