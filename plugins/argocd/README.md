# Argo CD plugin

Shows Argo CD applications in Theseus: a page with the sync and health of all of them, and a panel in the details of an Application with its last sync, resources and history. **Sync**, **Refresh**, **Hard refresh** and **Roll back** are in the plugin menu of the details drawer; all ask first, and none works on production connections.

It reads and writes `applications.argoproj.io` through Theseus, with the credentials of the connection, and never talks to the Argo CD server. So:

- What differs in a resource, line by line, is not shown.
- Argo CD's own RBAC does not apply, only that of Kubernetes. Sync windows do: a sync they do not allow is canceled.
- The health of each resource is only shown if Argo CD keeps it in the Application; that of the application always is.
- Sync uses the application's sync options and does not prune.
- Roll back deploys an earlier deployment that Argo CD keeps in the Application, or after a failed sync the last that succeeded, with the source it had then, like Argo CD itself: not while automatic sync is on, without hooks and without pruning. Git is not changed, so the next sync deploys its version again.
- Hard refresh has Argo CD generate the manifests again instead of taking them from its cache.

## Install

In Theseus, open **Settings → Plugins**, choose **Install** next to `argocd`, then review and approve what it may do.

Without internet access, or to try a change: download `theseus-plugin-argocd_<version>_<os>_<arch>.zip` from the [releases](https://github.com/fqix/theseus/releases) and unpack it, or build it with `go build -o plugins/argocd/argocd ./plugins/argocd`. Then choose the `argocd` folder with **Install from a folder**.

**Argo CD** appears in the sidebar of connections whose cluster has it.
