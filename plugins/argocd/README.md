# Argo CD plugin

Shows Argo CD applications in Theseus: a page with the sync and health of all of them, and a panel in the details of an Application with its last sync, resources and history. **Sync** and **Refresh** are in the plugin menu of the details drawer; both ask first, and neither works on production connections.

It reads and writes `applications.argoproj.io` through Theseus, with the credentials of the connection, and never talks to the Argo CD server. So:

- What differs in a resource, line by line, is not shown.
- Argo CD's own RBAC does not apply, only that of Kubernetes. Sync windows do: a sync they do not allow is canceled.
- The health of each resource is only shown if Argo CD keeps it in the Application; that of the application always is.
- Sync uses the application's sync options and does not prune.

## Install

1. Download `theseus-plugin-argocd_<version>_<os>_<arch>` from the [releases](https://github.com/fqix/theseus/releases) and unpack it, or build it: `go build -o plugins/argocd/argocd ./plugins/argocd`.
2. In Theseus, open **Settings → Plugins → Install from a folder**, choose the `argocd` folder, then review and approve what it may do.

**Argo CD** appears in the sidebar of connections whose cluster has it.
