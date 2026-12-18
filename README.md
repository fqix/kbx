# kbx

English | [简体中文](README.zh-CN.md)

A desktop app for Kubernetes connections, in the spirit of [DBX](https://github.com/t8y2/dbx) for databases, with an MCP server (`kbx-mcp`) that gives Claude Code read-only — or, if you allow it, read-write — access to the clusters you choose.

- **Connections**: direct, or through a remote host (`ssh-remote` via your `ssh` config, `tsh-remote` via Teleport). For remote modes, kbx installs a small agent (`kbx-agent`) on the host over the session and talks HTTP/2 to it; nothing listens on the network.
- **Credentials**: imported from kubeconfig and encrypted with a master key kept in the system keyring, or taken from the kubeconfig on the remote host.
- **Browsing**: every resource type the cluster serves (custom resources too), grouped in a tree and hidden when you may not list them; live tables with status colors, sorting and several namespaces at once; a details drawer with a panel per kind (pods, workloads, services, ingresses, nodes, storage, RBAC, quotas, autoscalers, CRDs…), related objects, YAML, events and logs.
- **Overview**: nodes, CPU and memory requests against what nodes offer, workloads by status, recent warnings; live usage from metrics-server and history charts from the cluster's Prometheus (found automatically, through the API server's service proxy).
- **Changes**: edit YAML with a diff preview, apply YAML or a template, scale, restart, delete (one or many), cordon and drain nodes, run or suspend CronJobs.
- **Terminals**: a shell in (or attached to) a container, a root shell on a node, port forwards to pods and services, and a local terminal whose `kubectl` and `helm` reach the connection through kbx — also through `ssh-remote` and `tsh-remote` hosts, without credentials on disk.
- **Helm**: releases with values, manifests, history and diffs read from the cluster; upgrade, roll back, uninstall and install from your repositories with the `helm` on your computer.
- **Updates**: kbx checks for new versions daily and updates itself in place after you confirm; updates are signed (ed25519) and checked before anything is replaced.
- **Also**: a tray icon (closing the window keeps kbx and its port forwards running; quit from the tray), a command palette (Cmd/Ctrl+K), kubeconfig files kept in sync, color themes, and plugins that add panels, actions and commands for your own resources ([docs/plugins.md](docs/plugins.md), example in `examples/plugins`).
- **MCP**: tools to list, get, describe, follow events and logs, check usage and metrics history, read Helm releases, and — if you allow it — apply, scale, restart and delete; per-connection limits (namespaces, denied resources, Secret masking), production connections always read-only.

Production connections are read-only everywhere: in the GUI, at the remote agent, through the local proxy and for kbx-mcp.

Website: <https://fqix.github.io/kbx> (source in `site/`). Design: [docs/design.md](docs/design.md) (Chinese).

## Install

macOS: open `kbx-<version>-macos-universal.dmg` and drag kbx to Applications. Builds without a Developer ID signature are only signed ad hoc, so macOS blocks the first launch: allow it under System Settings → Privacy & Security → Open Anyway.

Windows (amd64 or arm64): run `kbx-<version>-windows-<arch>-setup.exe`. It installs for your user under `%LOCALAPPDATA%\Programs\kbx`, without administrator rights. Or unpack `kbx-<version>-windows-<arch>.zip` and run `kbx.exe`.

Linux (amd64 or arm64): install `kbx-<version>-linux-<arch>.deb` (`sudo apt install ./kbx-….deb`) or `.rpm` (`sudo dnf install ./kbx-….rpm`). They put kbx in `/opt/kbx` and pull in GTK 4 and WebKitGTK 6.0; update them the same way, as kbx does not update itself then. Or unpack `kbx-<version>-linux-<arch>.tar.gz` and run `kbx` (it needs GTK 4 and WebKitGTK 6.0, and updates itself).

Then, in kbx, open **Settings → About → Install kbx-mcp**. It copies `kbx-mcp` to `~/.kbx/bin` and the agent packages to `~/.kbx/agent`, and shows how to register it with the AI agent you pick:

| Agent | Register kbx-mcp |
|---|---|
| Claude Code | `claude mcp add --scope user kbx -- ~/.kbx/bin/kbx-mcp` |
| Codex | `codex mcp add kbx -- ~/.kbx/bin/kbx-mcp` |
| GitHub Copilot CLI | `copilot mcp add kbx -- ~/.kbx/bin/kbx-mcp` |
| Gemini CLI | `gemini mcp add --scope user kbx ~/.kbx/bin/kbx-mcp` |
| opencode | `opencode mcp add kbx -- ~/.kbx/bin/kbx-mcp` |
| Qwen Code | `qwen mcp add --scope user kbx ~/.kbx/bin/kbx-mcp` |
| VS Code, Cursor, others | Copy the command or JSON config from kbx; it holds the full path |

Expose connections to MCP under **Settings → MCP access**; none are exposed by default.

## Build from source

Requirements: Go 1.27, Node.js 22, [wails3](https://v3.wails.io) v3.1.0 (`go install github.com/wailsapp/wails/v3/cmd/wails3@v3.1.0`); on Linux also `libgtk-4-dev libwebkitgtk-6.0-dev`.

| Task | Command |
|---|---|
| Develop with hot reload | `wails3 dev` |
| Build the app for this machine | `scripts/build-gui.sh [version]` → `dist/kbx` |
| Package for macOS (universal .app + .dmg) | `scripts/package-macos.sh [version]` → `dist/package/` |
| Package for Windows (installer + zip, amd64 and arm64) | `scripts/package-windows.sh [version] [arch...]` → `dist/package/` |
| Package for Linux (deb, rpm, tar.gz) | `scripts/package-linux.sh [version] [arch...]` → `dist/package/` |
| Agent packages | `scripts/build-agent.sh [version] [dir]` |
| App icons (after editing `build/icon/*.svg`) | `scripts/build-icons.sh` |
| Unit tests | `go test ./...` and `cd frontend && npm run typecheck` |
| Integration tests (kind + podman) | `test/integration/run.sh [kind-cluster]` |

`wails3 dev` and a plain `go build` use your real data directory; set `KBX_DATA_DIR` to try things out elsewhere. Development builds look for agent packages in `KBX_AGENT_DIR` (default `~/.kbx/agent`).

### Signing (macOS)

`scripts/package-macos.sh` signs ad hoc by default. To sign and notarize for distribution:

```bash
KBX_SIGN_IDENTITY="Developer ID Application: …" KBX_NOTARY_PROFILE=<notarytool profile> scripts/package-macos.sh 1.0.0
```

## Release

Pushing a `v*` tag runs `.github/workflows/release.yml`: GoReleaser publishes `kbx-mcp` for all platforms and the `kbx-agent` packages (remote hosts download them from the release, falling back to an upload from kbx), then the desktop app is packaged for macOS (universal), Linux and Windows (amd64 and arm64; Windows is cross-compiled on Linux) with those same files bundled and attached to the (draft) release. A last job signs the update archives and the files next to the executable and uploads `kbx-update.json`; installed apps see the release once the draft is published.

In-app updates need a signing key. Create it once, keep the private key out of Git, and store it as the `KBX_UPDATE_SIGNING_KEY` repository secret; commit the public key the command writes to `internal/update/update_key.pub` (builds without it don't update):

```bash
go run ./scripts/update-manifest genkey -private ~/kbx-update-signing.key
```

## License

[MIT](LICENSE)
