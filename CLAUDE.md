# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

Theseus is a Kubernetes desktop app (Wails v3 + React/TS) with a companion MCP server (`theseus-mcp`). The full design, including decisions and per-milestone behavior, is in `docs/design.md` (Chinese); plugins are in `docs/plugins.md`. Read the relevant section there before changing a subsystem.

## Commands

| Task | Command |
|---|---|
| Dev with hot reload | `wails3 dev` (uses `build/config.yml` → `scripts/dev.sh`; builds `bin/Theseus` without the `production` tag) |
| Build the GUI | `scripts/build-gui.sh [version] [out]` → `dist/theseus` |
| Regenerate frontend bindings | `wails3 generate bindings -ts -i -silent -d frontend/bindings ./cmd/theseus` |
| Go unit tests (as CI) | `go vet ./internal/... ./plugins/... ./cmd/theseus-mcp ./cmd/theseus-tun ./cmd/theseus-relay && go test -race ./internal/... ./plugins/... ./cmd/theseus-mcp ./cmd/theseus-tun ./cmd/theseus-relay` |
| Single Go test | `go test ./internal/policy -run TestName -v` |
| Frontend type check | `cd frontend && npm run typecheck` |
| Integration tests | `test/integration/run.sh [kind-cluster]` (default cluster `k8s`, i.e. context `kind-k8s`; needs podman + kind) |
| macOS packages (.app + .dmg, arm64/amd64) | `scripts/package-macos.sh [version] [arch...]` → `dist/package/` |
| Windows packages (NSIS installer + zip, amd64/arm64) | `scripts/package-windows.sh [version] [arch...]` → `dist/package/` (cross-compiled; NSIS runs in podman off Linux) |
| Linux packages (deb, rpm, tar.gz) | `scripts/package-linux.sh [version] [arch...]` → `dist/package/` (cgo: native on Linux, else a podman Ubuntu 24.04 container) |

- Tool versions: Go per `go.mod`, Node.js 22, wails3 v3.1.0; Linux GUI builds need `libgtk-4-dev libwebkitgtk-6.0-dev`.
- `wails3 dev` and plain `go build` use the real data directory; set `THESEUS_DATA_DIR` to experiment elsewhere.
- Integration tests use build tag `integration` and skip unless `run.sh` has exported the `THESEUS_IT_*` environment (sshd container on the kind network, tokens). `TestOldCluster` also needs `THESEUS_IT_OLD_KUBECONFIG` / `THESEUS_IT_OLD_CONTEXT`.
- `theseus-mcp` must cross-compile with `CGO_ENABLED=0` for darwin/linux/windows × amd64/arm64 (CI checks this); keep cgo and GUI-only dependencies out of the packages it imports.
- `frontend/dist` is embedded by `embed.go` (`.gitkeep` keeps the pattern valid). `frontend/bindings` is generated but committed: regenerate it whenever an exported method or type of a service in `internal/service` changes.

## Architecture

Two binaries share `internal/*` and a data directory (`os.UserConfigDir()/theseus` or `--data-dir` / `THESEUS_DATA_DIR`: `config.json` + AES-GCM-encrypted `secrets.json`, master key in the system keyring). The GUI is the only writer; files are written atomically (temp file + rename) because `theseus-mcp` reads them concurrently. The GUI and `theseus-mcp` are separate processes that never talk to each other.

- **`cmd/theseus`** (GUI): Wails services in `internal/service` (`ConnectionService`, `BrowseService`, `MCPService`, `AppService`, `PluginService`, `ChatService`, `DevService`, `AskpassService`, `UpdateService`, registered in `cmd/theseus/main.go`) are called from React through the generated bindings, re-exported with typed event subscriptions in `frontend/src/api/index.ts`. Streams (watch, logs, exec, progress) go to the frontend as Wails events.
- **`cmd/theseus-mcp`** (stdio MCP, `internal/mcpserver`): re-reads the policy from `config.json` on every call; tools pass through `internal/policy` then `internal/sanitize` (truncation, Secret masking). Write tools are only registered when the policy allows them, and each change is confirmed by the user through MCP elicitation (`confirm.go`) unless they turned that off; a new write tool goes through `addWriteTool` and needs a `dry_run` that shows the change.
- Tools for Tekton, KubeVirt, Kiali, Loki and Tempo are those of `kubernetes-mcp-server`, compiled in (`internal/kmcp`, design doc §8.2.2) and off by default. Its handlers get a client whose every request passes `kmcp/guard.go` (policy, Secret masking, dry run for previews); never hand them another client.

Cluster access (`internal/cluster`): `cluster.Factory` caches `rest.Config` and clients per connection, rebuilt when the connection's content hash changes. Connection modes:
- `direct`: client-go straight to the API server. `Proxy` must always be set explicitly (nil makes client-go fall back to `HTTPS_PROXY`).
- `ssh-tunnel` (`internal/remote/tunnel.go`): like `direct`, through `ssh -N -L` to a private Unix socket (a loopback port on Windows). Clients reach it as a password-protected HTTP proxy inside this process, because client-go's WebSocket transport ignores `rest.Config.Dial`.
- `ssh-kubectl` (`internal/remote/kubectl.go`): an `http.RoundTripper` that turns each GET into `kubectl get` on the SSH host (`--raw`, or the printed table for Table requests), with the host's kubeconfig or, if the connection has a cluster, Theseus's own through standard input (never a file or an argument; exec plugins are refused). Always read-only: everything else is refused there. Words are quoted for the host's shell; keep it that way.

A connection's connect command (`internal/conncmd`, e.g. a login) runs before first use and again when a login seems to have expired, under a lock file shared by all Theseus processes; after a failure it waits a minute, so that logins do not lock an account.

In the ssh modes, password/OTP/host-key prompts come back through `internal/askpass` as GUI dialogs; `theseus-mcp` runs ssh in `BatchMode`.

Shared Kubernetes logic lives in `internal/kube` (resource resolution, server-side Table requests) and is used by both the GUI and MCP. Helm releases are decoded directly from the in-cluster release Secrets/ConfigMaps (no Helm SDK); Helm writes shell out to the local `helm` binary.

The local auth proxy (`internal/localproxy`) serves a per-connection HTTPS reverse proxy on 127.0.0.1 with a random token, so the in-app terminal's `kubectl`/`helm` and the Helm actions of the GUI and of `theseus-mcp` (which run the local `helm`) reach any connection mode without real credentials on disk. On read-only connections it lets only reads through (`readonly.go`).

Plugins (`internal/plugin`; those we ship are in `plugins/`) are local processes that return UI blocks for pages and details panels, rendered by Theseus's own components; they reach the cluster only through Theseus callbacks, filtered by the permissions the user approved.

The AI chat (`internal/chat`, `ChatService`, design doc §10.1) answers through a model API or an agent CLI found on the computer. It runs `internal/mcpserver`'s tools inside the GUI with its own permissions (`chat` in `config.json`); every write goes through `chatTools.write`, which refuses it in plan mode and has the user confirm a dry run in execute mode. Agent CLIs get them over a token-protected MCP endpoint on 127.0.0.1 with their built-in tools switched off and keep no session: Theseus's own encrypted transcript (`chathistory.go`) is the only record and is retold to the model when needed. Chats run concurrently; plan and execute mode use separate tool servers.

The cluster network (`DevService`, `internal/devnet`, design doc §10.2) lets programs on this computer reach Services by name through a virtual interface. `cmd/theseus-tun`, a launchd, systemd or Windows service that runs as root, owns the interface, routes and DNS files; it never gets cluster credentials and must refuse whatever could take over more than a cluster's network. UDP and whatever else port forwarding cannot carry goes through a pod of `theseus-relay` that `internal/access` creates when it is first needed. Raise `tunctl.Version` whenever `cmd/theseus-tun` or `internal/tunctl` change, or users keep the old service; for a change that only one system has, raise it there alone (`internal/tunctl/version_windows.go`).

Sending requests to Services to this computer (`internal/service/intercept.go`, design doc §10.3): `internal/intercept` puts `cmd/theseus-relay`, a pod, in front of a Service by changing its selector; `internal/relay` is what the relay does and the tunnel between it and Theseus. Whatever happens, the Service must keep answering and get its selector back: the relay, not Theseus, is responsible for that. The relay's image does without client-go. Raise `relay.Version` when an older relay or Theseus would not understand the tunnel any more. `scripts/build-relay.sh` builds the image.

### Safety invariants

Production and `ssh-kubectl` connections are read-only on every path (`Connection.ReadOnly()`, `isReadOnly()` in the frontend), and new code paths must enforce this too: GUI actions (edit, delete, drain, shell, port-forward, file transfer, Helm writes, the cluster network), the local proxy, plugins and `theseus-mcp`. MCP defaults are the strictest: read-only mode, no connection exposed until the user allows it. Secret values stay masked unless the user explicitly reveals them in the GUI.

## Conventions

- UI text goes through `t()` / `useT()` from `frontend/src/i18n` (English in `en/<area>.ts`, Simplified Chinese in `zh-CN/<area>.ts`; a missing key fails `npm run typecheck`). Keep status words that feed `statusTone`, kind names, API field names and cluster data untranslated. Text the Go side returns stays English.
- Code comments, error messages, log/progress strings, MCP tool descriptions and test messages are in English (scripts too). `docs/design.md` stays in Chinese; `README.zh-CN.md` mirrors `README.md`, so update both.
- Release: pushing a `v*` tag runs `.github/workflows/release.yml` (GoReleaser for `theseus-mcp`, then GUI builds, and the signed update manifest and plugin list via `scripts/update-manifest`). Raise `version` in the manifest of a plugin in `plugins/` when it changes, or users are offered no update. The update public key is `internal/update/update_key.pub`; the private key is never committed.
