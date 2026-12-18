# Contributing to kbx

Bug reports, ideas and pull requests are welcome in the [issue tracker](https://github.com/fqix/kbx/issues).

- **Bugs**: include the kbx version, your operating system, the connection mode (`direct`, `ssh-remote` or `tsh-remote`) and the Kubernetes version. Leave out kubeconfigs, tokens and cluster addresses.
- **Larger changes**: open an issue first, so the approach is settled before you write the code.

## Pull requests

- CI runs `go vet` and `go test -race` on the Go code, and builds the app on macOS, Windows and Linux. Run the unit tests and the type check below before you push.
- Production connections must stay read-only on every path; a new way to change a cluster has to enforce that too.
- Code comments and error messages are in English. Interface text goes through `frontend/src/i18n`, in English and Simplified Chinese.
- A change in behavior also updates `README.md` and `README.zh-CN.md`, and `docs/design.md` (Chinese) where it describes that behavior.
- Commit messages follow [Conventional Commits](https://www.conventionalcommits.org/).
- Pull requests are merged by comments, as in Prow: a maintainer writes `/lgtm` after a review (github-actions then approves the pull request) and `/approve` to merge. Once both labels are on and the checks pass, the pull request is merged with a merge commit; a new push takes `lgtm` off again.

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

## Signing (macOS)

`scripts/package-macos.sh` signs ad hoc by default. To sign and notarize for distribution:

```bash
KBX_SIGN_IDENTITY="Developer ID Application: …" KBX_NOTARY_PROFILE=<notarytool profile> scripts/package-macos.sh 1.0.0
```

## Releasing

Pushing a `v*` tag runs `.github/workflows/release.yml`: GoReleaser publishes `kbx-mcp` for all platforms and the `kbx-agent` packages (remote hosts download them from the release, falling back to an upload from kbx), then the desktop app is packaged for macOS (universal), Linux and Windows (amd64 and arm64; Windows is cross-compiled on Linux) with those same files bundled and attached to the (draft) release. A last job signs the update archives and the files next to the executable and uploads `kbx-update.json`; installed apps see the release once the draft is published.

In-app updates need a signing key. Create it once, keep the private key out of Git, and store it as the `KBX_UPDATE_SIGNING_KEY` repository secret; commit the public key the command writes to `internal/update/update_key.pub` (builds without it don't update):

```bash
go run ./scripts/update-manifest genkey -private ~/kbx-update-signing.key
```
