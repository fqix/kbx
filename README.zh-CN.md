<div align="center">

<img src="build/icon/appicon.svg" width="96" alt="Theseus 图标">

# Theseus

**管理 Kubernetes 集群的桌面应用，只有 SSH 堡垒机能访问的集群也能管理；AI 对话和 MCP server 只给 AI agent 你允许的权限。**

名字取自“忒修斯之船”：船板一块块换掉，船还是那艘船，正如 Pod 来来去去，应用不变。

[![CI](https://github.com/fqix/theseus/actions/workflows/ci.yml/badge.svg)](https://github.com/fqix/theseus/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue)](LICENSE)
[![Go version](https://img.shields.io/github/go-mod/go-version/fqix/theseus)](go.mod)
![平台](https://img.shields.io/badge/platforms-macOS%20%7C%20Windows%20%7C%20Linux-lightgrey)

[English](README.md) | 简体中文 | [网站](https://fqix.github.io/theseus/?lang=zh)

<img src="site/img/overview.png" width="900" alt="Theseus 集群概览：节点、CPU 和内存与容量的对比、GPU，以及按状态统计的工作负载">

</div>

## 为什么用 Theseus

- **能访问只有堡垒机才能到达的集群。** Theseus 经过你已经在用的 SSH 主机，不用在上面安装任何东西，也不新开监听端口。
- **连生产环境也放心。** 连接标为生产后，在所有地方都是只读的：应用界面、Theseus 的终端，以及 AI agent。
- **AI agent 能做什么由你定。** Claude Code、Codex、Copilot 等 MCP 客户端只能看到你开放的连接；除非你打开写工具，否则只读。
- **在应用里直接问集群的问题。** AI 对话可以用你本机已有的 Claude Code、Codex、Antigravity CLI 或 opencode，也可以用 Anthropic API key 或自建的 OpenAI 兼容模型。它只能看到你开放给它的连接，默认是只读的计划模式；切到执行模式后，每次修改都会先给你看预览，确认了才执行。可以同时进行多个对话，也可以添加文件和截图。

## 目录

[功能](#功能) · [安装](#安装) · [快速开始](#快速开始) · [接入 AI agent](#接入-ai-agent) · [连接方式](#连接方式) · [安全模型](#安全模型) · [插件](#插件) · [项目状态](#项目状态) · [参与贡献](#参与贡献) · [致谢](#致谢) · [许可证](#许可证)

## 功能

| | |
|---|---|
| **浏览** | 集群提供的所有资源类型，包括自定义资源；表格实时刷新，支持排序、label 过滤、同时看多个 namespace；可以选择显示哪些列，包括 `kubectl get -o wide` 的列和任意 label；没有 list 权限的类型会隐藏 |
| **组织** | 集群按环境分组，每个环境可以设置颜色和在侧栏里的顺序；可以把整个环境标为生产；双击集群后，侧栏只显示它的资源；kubeconfig 文件自动同步 |
| **查看** | 每种资源都有专属的详情抽屉，以及关联对象、一键诊断（Pod、工作负载、Service、Ingress、PVC 和 CronJob，指出可能原因并附依据）、YAML、事件和日志（一个 Pod 的全部容器或一个工作负载的全部 Pod，可搜索、保存） |
| **观测** | 对一个集群或整个环境做健康检查，列出不健康的对象、快到期的证书和正在触发的告警；节点健康、requests 和 limits 与容量的对比、工作负载状态；各节点的 GPU（设备插件和 DRA 驱动提供的），其中不健康或带污点的，以及占用和等待它们的 Pod，有 NVIDIA DCGM exporter 时还有利用率和显存；实时用量来自 metrics-server，曲线来自集群里已有的 Prometheus，自动发现 |
| **修改** | 编辑 YAML 前先看 diff，apply YAML 或模板，扩缩容、重启、回滚到历史版本、批量删除，cordon 和 drain 节点，立即运行或暂停 CronJob |
| **文件** | 在本机和容器之间上传、下载文件和文件夹，有进度和校验和，单个文件可以断点续传 |
| **集群网络** | 把本机接入集群网络，任何程序都能直接用服务名（例如 `order.dev.svc:8080`）、Pod IP 和 Service IP 访问集群，支持 TCP 和 UDP，不用配置代理；点一下就能切换到另一个集群；Windows 和 Linux 上是[实验性支持](#项目状态) |
| **转到本机** | 让发给一个 Service 的请求到你电脑上的程序：只转带你的请求头的，或者全部；也可以把本机程序作为新的 Service 暴露给集群。你的电脑断开后，请求自动回到原来的 Pod，Service 自动恢复原状 |
| **终端** | 容器 Shell（镜像里没有 shell 时，可以往运行中的 Pod 加一个调试容器）、节点上的 root Shell、端口转发（可以保存为常用，随连接自动启动），以及一个本地终端：其中的 `kubectl` 和 `helm` 已经能访问集群，磁盘上不落凭据 |
| **Helm** | 从集群读取 values、清单、历史版本和 diff；调用本机的 `helm` 升级、回滚、卸载和安装 |
| **MCP** | AI agent 可以做健康检查和诊断，查看对象、日志、事件、告警、节点状态和 Helm release，执行 PromQL；经你允许还可以 apply、扩缩容、回滚、删除、执行命令和安装 chart，每次都由你确认。还可以打开 Tekton、KubeVirt、Kiali（Istio）、Loki 和 Tempo 的工具 |
| **其他** | 托盘图标、命令面板（<kbd>Cmd</kbd>/<kbd>Ctrl</kbd>+<kbd>K</kbd>）、重启后恢复打开的标签页、十套浅深成对的配色主题、中英文界面、带签名的应用内更新 |

| 集群里哪里有问题 | 用插件查看 Argo CD 应用 |
|---|---|
| ![一个 namespace 的健康检查：各项检查的问题数，下面是有问题的 Pod、Deployment、PVC 和证书](site/img/health.png) | ![Argo CD 插件页面：未同步、不健康和同步失败的应用数，以及每个应用的同步状态、健康状态和目标位置](site/img/argocd.png) |
| **Pod 列表与详情** | **整个工作负载的日志** |
| ![Pod 列表和详情抽屉，显示状态、用量、节点和 conditions](site/img/pods-drawer.png) | ![Deployment 的日志：三个 Pod 的日志在同一个视图里，每行标出来自哪个 Pod](site/img/logs.png) |
| **GPU 以及谁在占用** | **调试运行中的 Pod** |
| ![GPU 页面：已申请和空闲的 GPU、等待中的 Pod 及调度器给出的原因、各节点的 GPU，以及占用它们的 Pod](site/img/gpu.png) | ![Pod 列表下方的调试容器终端，显示 Pod 原有容器的进程](site/img/debug.png) |
| **Helm release** | **AI agent 的访问权限** |
| ![Helm release 详情：状态、chart、来源和它安装的资源](site/img/helm.png) | ![MCP 访问设置：只读模式，以及每个连接的开关](site/img/mcp.png) |

与 Lens、Freelens 的对比见[网站](https://fqix.github.io/theseus/?lang=zh#compare)。

## 安装

一条命令安装最新版本：

```bash
curl -fsSL https://raw.githubusercontent.com/fqix/theseus/main/scripts/install.sh | sh
```

Windows 上在 PowerShell 里运行：

```powershell
irm https://raw.githubusercontent.com/fqix/theseus/main/scripts/install.ps1 | iex
```

脚本先按发布的 `SHA256SUMS` 核对下载的文件，再安装：macOS 把 `Theseus.app` 装进 `/Applications`；Linux 用 apt、dnf、yum 或 zypper 安装 `.deb` 或 `.rpm`（会要求 sudo），都没有时把 `.tar.gz` 解压到 `~/.local/share/theseus` 并链接为 `~/.local/bin/theseus-desktop`；Windows 运行安装包，按当前用户安装。要装指定版本，设置 `THESEUS_INSTALL_VERSION`，例如 `curl -fsSL … | THESEUS_INSTALL_VERSION=v1.0.0 sh`；其他选项见 [`scripts/install.sh`](scripts/install.sh) 和 [`scripts/install.ps1`](scripts/install.ps1) 开头的说明。

也可以到[发布页](https://github.com/fqix/theseus/releases)下载安装包：

| 平台 | 文件 | 方法 |
|---|---|---|
| macOS（Apple 芯片、Intel） | `theseus-<version>-macos-<arch>.dmg` | Apple 芯片（M1 及以后）选 `arm64`，Intel 选 `amd64`；打开后把 Theseus 拖进「应用程序」 |
| Windows（amd64、arm64） | `theseus-<version>-windows-<arch>-setup.exe` | 直接运行；按当前用户安装，不需要管理员权限。也可以解压 `.zip` |
| Debian、Ubuntu（amd64、arm64） | `theseus-<version>-linux-<arch>.deb` | `sudo apt install ./theseus-….deb` |
| Fedora 等（amd64、arm64） | `theseus-<version>-linux-<arch>.rpm` | `sudo dnf install ./theseus-….rpm` |
| 其他 Linux（amd64、arm64） | `theseus-<version>-linux-<arch>.tar.gz` | 解压后运行 `theseus`；需要 GTK 4 和 WebKitGTK 6.0。Ubuntu 24.04 及以后请用 `.deb`，它带有 Theseus 在那里需要的 AppArmor 规则 |

- **macOS** 会拦截下载的、没有 Developer ID 签名的构建首次打开：到「系统设置 → 隐私与安全性 → 仍要打开」放行。用安装脚本安装不需要这一步。
- **Windows** 的安装包还没有代码签名，运行下载的安装包时可能弹出「Windows 已保护你的电脑」（SmartScreen）：点「更多信息 → 仍要运行」。Windows 11 开启了「智能应用控制」时，可能会直接阻止运行。
- **更新**：Theseus 每天检查一次，经你确认后更新自身；deb 和 rpm 包则用包管理器更新。

## 快速开始

1. 点 **Import kubeconfig**（导入 kubeconfig）选择要用的 context；也可以点 **New Connection**（新建连接）粘贴 kubeconfig，需要时选择经 SSH 主机访问，或者使用 SSH 主机上的 `kubectl`。
2. 在侧栏双击连接，进入集群开始浏览；想同时看到其他连接，就展开它。按 <kbd>Cmd</kbd>/<kbd>Ctrl</kbd>+<kbd>K</kbd> 可以跳到任何地方。
3. 在连接设置里把生产集群标为 **Production**（生产），或在侧栏右键环境 →「编辑」把整个环境标为生产，这样就无法从 Theseus 修改它们。

## 接入 AI agent

1. 在 Theseus 里打开 **Settings → About → Install theseus-mcp**，它会把 `theseus-mcp` 复制到 `~/.theseus/bin`。
2. 注册到你用的 agent：

   | Agent | 注册 theseus-mcp |
   |---|---|
   | Claude Code | `claude mcp add --scope user theseus -- ~/.theseus/bin/theseus-mcp` |
   | Codex | `codex mcp add theseus -- ~/.theseus/bin/theseus-mcp` |
   | GitHub Copilot CLI | `copilot mcp add theseus -- ~/.theseus/bin/theseus-mcp` |
   | Gemini CLI | `gemini mcp add --scope user theseus ~/.theseus/bin/theseus-mcp` |
   | opencode | `opencode mcp add theseus -- ~/.theseus/bin/theseus-mcp` |
   | Qwen Code | `qwen mcp add --scope user theseus ~/.theseus/bin/theseus-mcp` |
   | VS Code、Cursor、其他 | 在 Theseus 里复制命令或 JSON 配置，里面是完整路径 |

3. 在 **Settings → MCP access** 里打开允许它使用的连接；默认一个都不开放。

然后就可以这样问：*“shop namespace 里的 checkout Pod 为什么一直重启？”*

## 连接方式

```mermaid
flowchart LR
  subgraph local["你的电脑"]
    gui["theseus"]
    ai["AI agent"] --> mcp["theseus-mcp"]
  end
  subgraph remote["SSH 主机"]
    fwd["端口转发"]
  end
  api[("Kubernetes API")]
  gui -- "ssh" --> fwd
  mcp -- "ssh" --> fwd
  fwd --> api
  gui -- "直连" --> api
  mcp -- "直连" --> api
```

| 模式 | 路径 | 凭据 |
|---|---|---|
| `direct` | Theseus 直接访问 API server，也可以经 SOCKS5 或 HTTP 代理 | 从 kubeconfig 导入 |
| `ssh-tunnel` | 经 SSH 主机的端口转发，把它当跳板机 | 从 kubeconfig 导入 |
| `ssh-kubectl` | 在 SSH 主机上执行 `kubectl get`；只读，适合不支持端口转发的堡垒机 | 留在主机的 kubeconfig 里，或者使用你粘贴的 kubeconfig |

`ssh-tunnel` 用系统的 `ssh`，你的配置、密钥和跳板机照常生效，也可以给单个连接设置 `ProxyCommand`。主机上不运行任何程序，它只能看到发往 API server 的加密流量。

`ssh-kubectl` 只要求主机上有 `kubectl`。你粘贴的 kubeconfig 每次经 `ssh` 交给它，不会在主机上写文件，但主机的管理员有能力读到；不支持 exec 插件。每个请求都是一次单独的 `ssh` 会话，所以更慢，大列表也会整个读取；已有 `ControlMaster` 时不用每次登录。

每个连接还可以设置**连接命令**：Theseus 或 `theseus-mcp` 连接前在本机执行，登录过期时会再次执行，例如 `tsh status || tsh login`；以及**断开命令**：在应用里断开连接时执行。连接命令失败后一分钟内不会再次执行，以免锁定你的账号。

## 安全模型

- **凭据**加密保存，密钥放在系统钥匙串里。Theseus 终端里的 `kubectl` 和 `helm` 只拿到一个随机 token，用来访问 `127.0.0.1` 上的代理。
- **生产连接**拒绝一切修改、Shell、端口转发和文件传输，不论从哪条路径进来。
- **连接命令和断开命令**以你的身份执行，只能在应用里设置，MCP 客户端看不到。它们以明文保存，所以不要在里面写密码。
- **MCP** 默认不开放任何连接，且只读。Secret 的值始终打码。
- **AI 对话**有自己的一套限制，同样默认什么都不开放；只有在执行模式下、在你允许的连接上、并由你确认预览之后才会修改集群。保存的对话是加密的。它读到的内容会发给你选择的模型服务；使用本机 AI CLI 时，会关掉 CLI 自带的工具。
- **更新包**带 ed25519 签名，替换任何文件之前都会先校验。

Kubernetes RBAC 仍是最后一道防线：以上限制只管得住经过 Theseus 的请求。对共享给 AI agent 的连接，建议使用只有读权限的 kubeconfig。

## 插件

插件可以为你自己的资源添加页面、详情面板、动作和命令。[Argo CD 插件](plugins/argocd)显示各个应用的同步和健康状态，也可以触发同步和回滚，在**设置 → 插件**里安装。插件是一个使用 JSON-RPC 通信的本地程序，只能使用你批准的权限，用什么语言写都可以。可以从[示例插件](examples/plugins/deployment-info)和[插件文档](docs/plugins.md)入手。

> [!WARNING]
> 插件不在沙箱里运行，而是以你的身份在本机运行。只安装你信任的插件。

## 项目状态

Theseus 还处于早期阶段，设置项和插件协议都可能变化。所有连接方式都有针对真实集群的集成测试；Windows 和 Linux 上的应用用得还不多，特别欢迎反馈。

连接集群网络在 Windows 和 Linux 上是实验性支持，目前在 Windows Server 2025 和 Ubuntu 24.04 上通过了自动测试，并在虚拟机里的 ARM 版 Windows 11 和 Ubuntu 24.04 上试用过。还没有试过：Windows 10、其他处理器上的 Windows 11、其他 Linux 发行版、睡眠唤醒、和其他 VPN 同时使用，以及在 Linux 弹出的管理员授权框里输入密码。

## 参与贡献

欢迎在 [issue](https://github.com/fqix/theseus/issues) 里报告问题、提建议，也欢迎提交 PR。请不要贴出 kubeconfig、token 和集群地址。构建、测试和发布见 [CONTRIBUTING.md](CONTRIBUTING.md)（英文），Theseus 的工作原理和设计取舍见[设计文档](docs/design.md)。

## 致谢

Theseus 的布局和思路来自数据库领域的 [DBX](https://github.com/t8y2/dbx)。它基于 [Wails](https://wails.io)、[client-go](https://github.com/kubernetes/client-go)、[React](https://react.dev)、[xterm.js](https://xtermjs.org)、[Monaco Editor](https://microsoft.github.io/monaco-editor/)、[Recharts](https://recharts.org) 和 [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk) 构建。Tekton、KubeVirt、Kiali、Loki 和 Tempo 的 MCP 工具来自 [kubernetes-mcp-server](https://github.com/containers/kubernetes-mcp-server)。

## 许可证

[MIT](LICENSE)
