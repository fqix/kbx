# kbx

[English](README.md) | 简体中文

一款管理 Kubernetes 连接的桌面应用，思路类似数据库领域的 [DBX](https://github.com/t8y2/dbx)；自带 MCP server（`kbx-mcp`），让 Claude Code 以只读方式（经你允许也可以读写）访问你选定的集群。

- **连接**：直连，或经远端主机访问（`ssh-remote` 使用你的 `ssh` 配置，`tsh-remote` 经 Teleport）。远端模式下，kbx 通过会话在主机上安装一个小 agent（`kbx-agent`），并经 HTTP/2 与它通信；不在网络上监听任何端口。
- **凭据**：从 kubeconfig 导入，用存在系统钥匙串里的主密钥加密保存；或者直接使用远端主机上的 kubeconfig。
- **浏览**：集群提供的所有资源类型（包括自定义资源），按树形分组，没有 list 权限的类型会隐藏；实时刷新的表格，带状态配色、排序，可同时看多个 namespace；详情抽屉为每种资源提供专属面板（Pod、工作负载、Service、Ingress、节点、存储、RBAC、配额、自动扩缩容、CRD……），以及关联对象、YAML、事件和日志。
- **概览**：节点、CPU 和内存 requests 与节点容量的对比、按状态统计的工作负载、最近的告警事件；实时用量来自 metrics-server，历史曲线来自集群里的 Prometheus（经 API server 的 service proxy 自动发现）。
- **修改**：编辑 YAML 前先看 diff，apply YAML 或模板，扩缩容、重启、删除（单个或批量），cordon 和 drain 节点，立即运行或暂停 CronJob。
- **终端**：进入（或 attach 到）容器的 Shell、节点上的 root Shell、Pod 和 Service 的端口转发，以及一个本地终端，其中的 `kubectl` 和 `helm` 经 kbx 访问该连接——经 `ssh-remote`、`tsh-remote` 主机的连接同样可用，磁盘上不落凭据。
- **Helm**：从集群读取 release 的 values、清单、历史版本和版本间 diff；调用本机的 `helm` 升级、回滚、卸载，以及从你的仓库安装。
- **更新**：kbx 每天检查新版本，经你确认后原地更新自身；更新包带签名（ed25519），替换任何文件之前都会先校验。
- **其他**：系统托盘图标（关闭窗口后 kbx 和端口转发继续运行，从托盘退出）、命令面板（Cmd/Ctrl+K）、kubeconfig 文件自动同步、配色主题，以及可为你自己的资源添加面板、动作和命令的插件（[docs/plugins.md](docs/plugins.md)，示例见 `examples/plugins`）。
- **MCP**：提供列出、获取、describe、跟随事件和日志、查看用量和历史指标、读取 Helm release 的工具，经你允许还可以 apply、扩缩容、重启和删除；每个连接可单独设限（namespace、禁止访问的资源、Secret 打码），生产连接永远只读。

生产连接在所有地方都是只读的：应用界面、远端 agent、本地代理以及 kbx-mcp。

网站：<https://fqix.github.io/kbx>（源码在 `site/`）。设计文档：[docs/design.md](docs/design.md)（中文）。

## 安装

macOS：打开 `kbx-<version>-macos-universal.dmg`，把 kbx 拖进「应用程序」。没有 Developer ID 签名的构建只做了 ad hoc 签名，macOS 会拦截首次打开：到「系统设置 → 隐私与安全性 → 仍要打开」放行。

Windows（amd64 或 arm64）：运行 `kbx-<version>-windows-<arch>-setup.exe`，按当前用户安装到 `%LOCALAPPDATA%\Programs\kbx`，不需要管理员权限。也可以解压 `kbx-<version>-windows-<arch>.zip` 后运行 `kbx.exe`。

Linux（amd64 或 arm64）：安装 `kbx-<version>-linux-<arch>.deb`（`sudo apt install ./kbx-….deb`）或 `.rpm`（`sudo dnf install ./kbx-….rpm`）。它们把 kbx 装到 `/opt/kbx`，并自动装上 GTK 4 和 WebKitGTK 6.0；升级也用同样的方式，此时 kbx 不会自己更新。也可以解压 `kbx-<version>-linux-<arch>.tar.gz` 后运行 `kbx`（需要 GTK 4 和 WebKitGTK 6.0，可以自己更新）。

然后在 kbx 里打开 **Settings → About → Install kbx-mcp**。它会把 `kbx-mcp` 复制到 `~/.kbx/bin`、把 agent 包复制到 `~/.kbx/agent`，并显示把它注册到所选 AI agent 的方法：

| Agent | 注册 kbx-mcp |
|---|---|
| Claude Code | `claude mcp add --scope user kbx -- ~/.kbx/bin/kbx-mcp` |
| Codex | `codex mcp add kbx -- ~/.kbx/bin/kbx-mcp` |
| GitHub Copilot CLI | `copilot mcp add kbx -- ~/.kbx/bin/kbx-mcp` |
| Gemini CLI | `gemini mcp add --scope user kbx ~/.kbx/bin/kbx-mcp` |
| opencode | `opencode mcp add kbx -- ~/.kbx/bin/kbx-mcp` |
| Qwen Code | `qwen mcp add --scope user kbx ~/.kbx/bin/kbx-mcp` |
| VS Code、Cursor、其他 | 在 kbx 里复制命令或 JSON 配置，里面是完整路径 |

在 **Settings → MCP access** 里选择向 MCP 开放哪些连接；默认一个都不开放。

## 从源码构建

依赖：Go 1.27、Node.js 22、[wails3](https://v3.wails.io) v3.1.0（`go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0`）；Linux 上还需要 `libgtk-4-dev libwebkitgtk-6.0-dev`。

| 任务 | 命令 |
|---|---|
| 开发（热重载） | `wails3 dev` |
| 为本机构建应用 | `scripts/build-gui.sh [version]` → `dist/kbx` |
| 打包 macOS（universal .app + .dmg） | `scripts/package-macos.sh [version]` → `dist/package/` |
| 打包 Windows（安装包 + zip，amd64 和 arm64） | `scripts/package-windows.sh [version] [arch...]` → `dist/package/` |
| 打包 Linux（deb、rpm、tar.gz） | `scripts/package-linux.sh [version] [arch...]` → `dist/package/` |
| agent 包 | `scripts/build-agent.sh [version] [dir]` |
| 应用图标（修改 `build/icon/*.svg` 之后） | `scripts/build-icons.sh` |
| 单元测试 | `go test ./...` 和 `cd frontend && npm run typecheck` |
| 集成测试（kind + podman） | `test/integration/run.sh [kind-cluster]` |

`wails3 dev` 和直接 `go build` 出来的程序使用你真实的数据目录；想在别处试用，设置 `KBX_DATA_DIR`。开发构建从 `KBX_AGENT_DIR`（默认 `~/.kbx/agent`）查找 agent 包。

### 签名（macOS）

`scripts/package-macos.sh` 默认做 ad hoc 签名。要签名并公证以便分发：

```bash
KBX_SIGN_IDENTITY="Developer ID Application: …" KBX_NOTARY_PROFILE=<notarytool profile> scripts/package-macos.sh 1.0.0
```

## 发布

推送 `v*` tag 会运行 `.github/workflows/release.yml`：GoReleaser 发布全平台的 `kbx-mcp` 和 `kbx-agent` 包（远端主机从 release 下载这些包，下载不了时由 kbx 上传），随后为 macOS（通用包）、Linux 和 Windows（amd64 与 arm64；Windows 在 Linux 上交叉编译）打包桌面应用，打包同样这些文件，并附加到（草稿）release。最后一个 job 为更新包和可执行文件旁的文件签名，并上传 `kbx-update.json`；草稿发布后，已安装的应用才能看到这个 release。

应用内更新需要签名密钥。只需创建一次，私钥不要放进 Git，把它存为仓库 secret `KBX_UPDATE_SIGNING_KEY`；命令写出的公钥 `internal/update/update_key.pub` 要提交（没有它的构建不会更新）：

```bash
go run ./scripts/update-manifest genkey -private ~/kbx-update-signing.key
```

## 许可证

[MIT](LICENSE)
