<div align="center">

<img src="build/icon/appicon.svg" width="96" alt="Theseus icon">

# Theseus

**A Kubernetes desktop app for any cluster, even those only an SSH bastion can reach. Its AI chat and MCP server give AI agents only the access you allow.**

Named after the ship of Theseus: its planks are replaced one by one, and it stays the same ship, much like an app whose pods come and go.

[![CI](https://github.com/fqix/theseus/actions/workflows/ci.yml/badge.svg)](https://github.com/fqix/theseus/actions/workflows/ci.yml)
[![License: MIT](https://img.shields.io/badge/license-MIT-blue)](LICENSE)
[![Go version](https://img.shields.io/github/go-mod/go-version/fqix/theseus)](go.mod)
![Platforms](https://img.shields.io/badge/platforms-macOS%20%7C%20Windows%20%7C%20Linux-lightgrey)

English | [简体中文](README.zh-CN.md) | [Website](https://fqix.github.io/theseus/)

<img src="site/img/overview.png" width="900" alt="Theseus cluster overview: nodes, CPU and memory against capacity, GPUs, and workloads by status">

</div>

## Why Theseus

- **Reaches clusters only a bastion can reach.** Theseus goes through the SSH host you already use. Nothing is installed there, and nothing new listens on the network.
- **Safe to point at production.** Mark a connection as production and it is read-only everywhere: in the app, in Theseus's terminals and for AI agents.
- **AI agents on your terms.** Claude Code, Codex, Copilot and other MCP clients see only the connections you expose, read-only unless you turn on write tools.
- **Ask about your clusters in the app.** The AI chat uses the Claude Code, Codex, Antigravity CLI or opencode already on your computer, an Anthropic API key, or your own OpenAI-compatible model. It sees only the connections you expose to it, starts in a read-only plan mode, and in execute mode shows you a preview of every change to confirm. Several chats can run at once, and you can attach files and screenshots.

## Contents

[Features](#features) · [Install](#install) · [Quick start](#quick-start) · [Connect an AI agent](#connect-an-ai-agent) · [How it connects](#how-it-connects) · [Security model](#security-model) · [Plugins](#plugins) · [Project status](#project-status) · [Contributing](#contributing) · [Acknowledgements](#acknowledgements) · [License](#license)

## Features

| | |
|---|---|
| **Browse** | Every resource type the cluster serves, custom resources included, in live tables with sorting, label filters and several namespaces at once; choose the columns, including those of `kubectl get -o wide` and one for any label; types you may not list are hidden |
| **Organize** | Clusters grouped into environments, each with its place and color in the sidebar; mark a whole environment as production; double-click a cluster to have only its resources in the sidebar; kubeconfig files kept in sync |
| **Inspect** | A details drawer for each kind, with related objects, a one-click diagnosis of pods, workloads, Services, Ingresses, PersistentVolumeClaims and CronJobs that names the likely cause with its evidence, YAML, events and logs (all containers of a pod or all pods of a workload, search, save) |
| **Observe** | A health check of a cluster, or of all clusters of an environment: what is not healthy, certificates about to expire and firing alerts; node health, requests and limits against capacity, workloads by status; GPUs by node, from device plugins and DRA drivers, with those that are unhealthy or tainted and the pods that hold or wait for them, and their utilization and memory from NVIDIA's DCGM exporter; live usage from metrics-server and charts from the cluster's own Prometheus, found automatically |
| **Change** | Edit YAML with a diff preview, apply YAML or templates, scale, restart, roll back to an earlier revision, delete in bulk, cordon and drain nodes, run or suspend CronJobs |
| **Files** | Upload and download files and folders between this computer and a container, with progress, checksums, and resuming of single files |
| **Cluster network** | Connect your computer to a cluster's network and use its Services by name, such as `order.dev.svc:8080`, and its pods and Services by IP from any program, over TCP and UDP and with no proxy settings; switch to another cluster with a click; [experimental](#project-status) on Windows and Linux |
| **Local development** | Have requests to a Service arrive at a program on your computer: only those with your header, or all of them; or expose a program as a new Service. When your computer goes away, the pods answer again and the Service is put back by itself |
| **Terminals** | A shell in a container, or in a debug container added to a running pod whose image has none, a root shell on a node, port forwards you can save and start with the connection, and a local terminal whose `kubectl` and `helm` already reach the cluster, with no credentials on disk |
| **Helm** | Values, manifests, history and diffs read from the cluster; upgrade, roll back, uninstall and install with the `helm` on your computer |
| **MCP** | Health check, diagnosis, get, logs, events, PromQL, alerts, node statistics, Helm releases and more for AI agents; apply, scale, roll back, delete, run commands and install charts if you allow them, each confirmed by you. Optional tools for Tekton, KubeVirt, Kiali (Istio), Loki and Tempo |
| **And** | Tray icon, command palette (<kbd>Cmd</kbd>/<kbd>Ctrl</kbd>+<kbd>K</kbd>), your tabs back after a restart, ten color themes in light and dark pairs, English and Simplified Chinese, signed in-app updates |

| What is wrong in a cluster | Argo CD applications, with a plugin |
|---|---|
| ![Health check of a namespace: checks with their number of problems, then the pods, Deployment, claim and certificate that have one](site/img/health.png) | ![Argo CD plugin page: counts of applications out of sync, unhealthy or failed, and a table with the sync, health and destination of each](site/img/argocd.png) |
| **Pods and their details** | **Logs of a whole workload** |
| ![Pod list with a details drawer showing status, usage, node and conditions](site/img/pods-drawer.png) | ![Logs of a Deployment: the lines of its three pods in one view, each marked with its pod](site/img/logs.png) |
| **GPUs, and who holds them** | **Debugging a running pod** |
| ![GPU page: requested and free GPUs, a pod waiting with the scheduler's reason, GPUs on each node, and the pods that hold them](site/img/gpu.png) | ![A debug container's terminal under the pod list, showing the processes of the pod's own container](site/img/debug.png) |
| **Helm releases** | **What AI agents may access** |
| ![Helm release details: status, chart, sources and the resources it installed](site/img/helm.png) | ![MCP access settings: read-only mode, and a switch for each connection](site/img/mcp.png) |

How it compares with Lens and Freelens: see the [website](https://fqix.github.io/theseus/#compare).

## Install

Install the latest release with one command:

```bash
curl -fsSL https://raw.githubusercontent.com/fqix/theseus/main/scripts/install.sh | sh
```

On Windows, in PowerShell:

```powershell
irm https://raw.githubusercontent.com/fqix/theseus/main/scripts/install.ps1 | iex
```

The script checks the download against the release's `SHA256SUMS`, then installs it: on macOS `Theseus.app` into `/Applications`; on Linux the `.deb` or `.rpm` with apt, dnf, yum or zypper (asking for sudo), or else the `.tar.gz` into `~/.local/share/theseus`, linked as `~/.local/bin/theseus-desktop`; on Windows the installer, for your user. To install a given release, set `THESEUS_INSTALL_VERSION`, for example `curl -fsSL … | THESEUS_INSTALL_VERSION=v1.0.0 sh`; the other options are at the top of [`scripts/install.sh`](scripts/install.sh) and [`scripts/install.ps1`](scripts/install.ps1).

Or download a package from the [releases page](https://github.com/fqix/theseus/releases):

| Platform | File | How |
|---|---|---|
| macOS (Apple silicon, Intel) | `theseus-<version>-macos-<arch>.dmg` | Pick `arm64` for Apple silicon (M1 and later), `amd64` for Intel. Open it and drag Theseus to Applications |
| Windows (amd64, arm64) | `theseus-<version>-windows-<arch>-setup.exe` | Run it; installs for your user, without administrator rights. Or unpack the `.zip` |
| Debian, Ubuntu (amd64, arm64) | `theseus-<version>-linux-<arch>.deb` | `sudo apt install ./theseus-….deb` |
| Fedora and others (amd64, arm64) | `theseus-<version>-linux-<arch>.rpm` | `sudo dnf install ./theseus-….rpm` |
| Other Linux (amd64, arm64) | `theseus-<version>-linux-<arch>.tar.gz` | Unpack and run `theseus`; needs GTK 4 and WebKitGTK 6.0. On Ubuntu 24.04 and later use the `.deb`: it brings the AppArmor profile Theseus needs there |

- **macOS** blocks the first launch of a downloaded build without a Developer ID signature: allow it under System Settings → Privacy & Security → Open Anyway. The install script needs no such step.
- **Windows** may show “Windows protected your PC” (SmartScreen) for the downloaded installer, because it is not code-signed yet: choose More info → Run anyway. Windows 11 with Smart App Control turned on can block it outright.
- **Updates**: Theseus checks daily and updates itself after you confirm. The deb and rpm packages are updated with your package manager instead.

## Quick start

1. Click **Import kubeconfig** and pick the contexts you want, or **New Connection** to paste a kubeconfig and, if needed, go through an SSH host, or use the `kubectl` on one.
2. Double-click the connection in the sidebar to enter the cluster and browse it, or expand it to keep the others in view. Press <kbd>Cmd</kbd>/<kbd>Ctrl</kbd>+<kbd>K</kbd> to jump anywhere.
3. Mark production clusters as **Production** in the connection's settings, or a whole environment by right-clicking it in the sidebar → **Edit**, so that nothing can change them from Theseus.

## Connect an AI agent

1. In Theseus, open **Settings → About → Install theseus-mcp**. It copies `theseus-mcp` to `~/.theseus/bin`.
2. Register it with your agent:

   | Agent | Register theseus-mcp |
   |---|---|
   | Claude Code | `claude mcp add --scope user theseus -- ~/.theseus/bin/theseus-mcp` |
   | Codex | `codex mcp add theseus -- ~/.theseus/bin/theseus-mcp` |
   | GitHub Copilot CLI | `copilot mcp add theseus -- ~/.theseus/bin/theseus-mcp` |
   | Gemini CLI | `gemini mcp add --scope user theseus ~/.theseus/bin/theseus-mcp` |
   | opencode | `opencode mcp add theseus -- ~/.theseus/bin/theseus-mcp` |
   | Qwen Code | `qwen mcp add --scope user theseus ~/.theseus/bin/theseus-mcp` |
   | VS Code, Cursor, others | Copy the command or JSON config from Theseus; it holds the full path |

3. Under **Settings → MCP access**, turn on the connections it may use. None are exposed by default.

Then ask, for example: *“Why does the checkout pod in the shop namespace keep restarting?”*

## How it connects

```mermaid
flowchart LR
  subgraph local["Your computer"]
    gui["theseus"]
    ai["AI agent"] --> mcp["theseus-mcp"]
  end
  subgraph remote["SSH host"]
    fwd["port forwarding"]
  end
  api[("Kubernetes API")]
  gui -- "ssh" --> fwd
  mcp -- "ssh" --> fwd
  fwd --> api
  gui -- "direct" --> api
  mcp -- "direct" --> api
```

| Mode | Path | Credentials |
|---|---|---|
| `direct` | Theseus talks to the API server, through a SOCKS5 or HTTP proxy if you set one | Imported from a kubeconfig |
| `ssh-tunnel` | Through the port forwarding of an SSH host, like a jump host | Imported from a kubeconfig |
| `ssh-kubectl` | Runs `kubectl get` on an SSH host. Read-only, for bastions that do not forward ports | In the host's kubeconfig, where they stay, or in one you paste |

`ssh-tunnel` uses the system `ssh` with your config, keys and jump hosts; a `ProxyCommand` can be set per connection. Nothing runs on the host, and it only sees the encrypted traffic to the API server.

`ssh-kubectl` needs only `kubectl` on the host. A kubeconfig you paste is passed to it over `ssh` each time, never written to a file there, but the host's administrators could read it; exec plugins are not supported. Every request is an `ssh` session of its own, so it is slower, and large lists are read whole; a running `ControlMaster` saves logging in each time.

A connection can also have a **connect command**, run on your computer before Theseus or `theseus-mcp` connects and again when the login has expired, e.g. `tsh status || tsh login`, and a **disconnect command**, run when you disconnect in the app. A connect command that failed is not run again for a minute, so that it does not lock your account.

## Security model

- **Credentials** are encrypted with a key kept in the system keyring. `kubectl` and `helm` in Theseus's terminals only get a random token for a proxy on `127.0.0.1`.
- **Production connections** refuse every change, shell, port forward and file transfer, whichever way it comes in.
- **Connect and disconnect commands** run as you, and only the app can set them; MCP clients see neither. They are stored as plain text, so keep passwords out of them.
- **MCP** starts with nothing exposed and read-only. Secret values stay masked.
- **AI chat** has limits of its own, also starting with nothing exposed, and changes a cluster only in execute mode, on connections you allow, after you confirm the preview of each change. Saved chats are encrypted. What it reads goes to the model service you choose; agent CLIs run with their own tools switched off.
- **Updates** are signed (ed25519) and verified before anything is replaced.

Kubernetes RBAC remains the final guard: these limits only cover what goes through Theseus. For connections you share with an AI agent, use a kubeconfig with read-only credentials.

## Plugins

Plugins add pages, details panels, actions and commands for your own resources. The [Argo CD plugin](plugins/argocd) shows the sync and health of your applications, and can sync them and roll them back; install it in **Settings → Plugins**. A plugin is a local program that talks JSON-RPC, may only use the permissions you approve, and can be written in any language. Start with the [example plugin](examples/plugins/deployment-info) and the [plugin guide](docs/plugins.md) (Chinese).

> [!WARNING]
> Plugins are not sandboxed: they run on your computer as you. Install only plugins you trust.

## Project status

Theseus is at an early stage; settings and the plugin protocol can still change. All connection modes are covered by integration tests against a real cluster. The app on Windows and Linux has been used less, so reports are especially welcome.

The cluster network is experimental on Windows and Linux. There it has passed automated tests, on Windows Server 2025 and Ubuntu 24.04, and a trial in virtual machines with Windows 11 and Ubuntu 24.04 on ARM. Not tried yet: Windows 10, Windows 11 on other processors, other Linux distributions, sleep and wake, use together with other VPNs, and typing the password into Linux's dialog that asks for an administrator's permission.

## Contributing

Bug reports, ideas and pull requests are welcome in the [issue tracker](https://github.com/fqix/theseus/issues). Please leave out kubeconfigs, tokens and cluster addresses. [CONTRIBUTING.md](CONTRIBUTING.md) covers building, testing and releasing; the [design document](docs/design.md) (Chinese) explains how Theseus works and why.

## Acknowledgements

Theseus takes its layout and spirit from [DBX](https://github.com/t8y2/dbx), which does the same for databases. It is built on [Wails](https://wails.io), [client-go](https://github.com/kubernetes/client-go), [React](https://react.dev), [xterm.js](https://xtermjs.org), [Monaco Editor](https://microsoft.github.io/monaco-editor/), [Recharts](https://recharts.org) and the [MCP Go SDK](https://github.com/modelcontextprotocol/go-sdk). The MCP tools for Tekton, KubeVirt, Kiali, Loki and Tempo come from [kubernetes-mcp-server](https://github.com/containers/kubernetes-mcp-server).

## License

[MIT](LICENSE)
