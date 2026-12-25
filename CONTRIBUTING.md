# Contributing to Theseus

Bug reports, ideas and pull requests are welcome in the [issue tracker](https://github.com/fqix/theseus/issues).

- **Bugs**: include the Theseus version, your operating system, the connection mode (`direct`, `ssh-tunnel` or `ssh-kubectl`) and the Kubernetes version. Leave out kubeconfigs, tokens and cluster addresses.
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
| Build the app for this machine | `scripts/build-gui.sh [version]` → `dist/theseus` |
| Package for macOS (.app + .dmg, arm64 and amd64) | `scripts/package-macos.sh [version] [arch...]` → `dist/package/` |
| Package for Windows (installer + zip, amd64 and arm64) | `scripts/package-windows.sh [version] [arch...]` → `dist/package/` |
| Package for Linux (deb, rpm, tar.gz) | `scripts/package-linux.sh [version] [arch...]` → `dist/package/` |
| App icons (after editing `build/icon/*.svg`) | `scripts/build-icons.sh` |
| Unit tests | `go test ./...` and `cd frontend && npm run typecheck` |
| Integration tests (kind + podman) | `test/integration/run.sh [kind-cluster]` |

`wails3 dev` and a plain `go build` use your real data directory; set `THESEUS_DATA_DIR` to try things out elsewhere.

## Releasing

Pushing a `v*` tag runs `.github/workflows/release.yml`: GoReleaser publishes `theseus-mcp` for all platforms, then the desktop app is packaged for macOS, Linux and Windows (each amd64 and arm64; Windows is cross-compiled on Linux) with that same `theseus-mcp` bundled and attached to the (draft) release. A last job signs the update archives and the files next to the executable and uploads `theseus-update.json`; installed apps see the release once the draft is published.

A tag such as `v1.2.0-beta.1` makes a pre-release: installed apps and the install scripts are not offered it. The same workflow pushes the relay's image as `ghcr.io/fqix/theseus-relay:<version>`, and as `latest` unless it is a pre-release. GitHub creates a new package as private, so after its first push, make it public in the package's settings, or clusters cannot pull it.

In-app updates need a signing key. Create it once, keep the private key out of Git, and store it as the `THESEUS_UPDATE_SIGNING_KEY` repository secret; commit the public key the command writes to `internal/update/update_key.pub` (builds without it don't update):

```bash
go run ./scripts/update-manifest genkey -private ~/theseus-update-signing.key
```
