// App shell in the DBX layout: toolbar on top, connection and resource tree on
// the left, tabs (connection, resource list, object) or the welcome dashboard
// in the middle, status bar at the bottom.
import { useCallback, useEffect, useState } from "react";
import { ChevronsRightIcon } from "lucide-react";
import { BrowseService, ConnectionService, MCPService, errorMessage, type ConnectionView, type ResourceType } from "@/api";
import { Notice } from "@/components/common";
import { AskpassDialog } from "@/components/dialogs/AskpassDialog";
import { ConfirmDeleteDialog } from "@/components/dialogs/ConfirmDeleteDialog";
import { ConnectionDialog } from "@/components/dialogs/ConnectionDialog";
import { ImportDialog } from "@/components/dialogs/ImportDialog";
import { SettingsDialog, type SettingsSection } from "@/components/dialogs/SettingsDialog";
import { AppSidebar, type TypesState } from "@/components/layout/AppSidebar";
import { AppTabBar } from "@/components/layout/AppTabBar";
import { AppToolbar } from "@/components/layout/AppToolbar";
import { StatusBar } from "@/components/layout/StatusBar";
import { Button } from "@/components/ui/button";
import { TooltipProvider } from "@/components/ui/tooltip";
import { useLoad, useProgressOp, useTheme } from "@/hooks";
import { ConnectionPage } from "@/pages/connection/ConnectionPage";
import { ObjectPage } from "@/pages/object/ObjectPage";
import { ResourceListPage } from "@/pages/resource/ResourceListPage";
import { WelcomePage } from "@/pages/welcome/WelcomePage";
import type { ConnStatus, Tab } from "@/types";

type DialogState =
  | { kind: "connection"; conn?: ConnectionView }
  | { kind: "import" }
  | { kind: "settings"; section: SettingsSection }
  | { kind: "delete"; conn: ConnectionView }
  | null;

export default function App() {
  const { dark, toggle } = useTheme();
  const list = useLoad(() => ConnectionService.List());
  const secrets = useLoad(() => ConnectionService.Secrets());
  const mcp = useLoad(() => MCPService.Status());
  const [selectedId, setSelectedId] = useState<string | null>(null);
  const [statuses, setStatuses] = useState<Record<string, ConnStatus>>({});
  const [types, setTypes] = useState<Record<string, TypesState>>({});
  const [tabs, setTabs] = useState<Tab[]>([]);
  const [activeTab, setActiveTab] = useState<string | null>(null);
  const [dialog, setDialog] = useState<DialogState>(null);
  const [sidebarOpen, setSidebarOpen] = useState(true);
  const [error, setError] = useState("");
  const testOp = useProgressOp();
  const [testingId, setTestingId] = useState<string | null>(null);
  const [lastTestedId, setLastTestedId] = useState<string | null>(null); // owner of testOp.steps

  const conns = list.data ?? [];
  const connById = (id: string) => conns.find((c) => c.id === id);
  const active = tabs.find((t) => t.id === activeTab) ?? null;
  const selected = active ? connById(active.connId) : connById(selectedId ?? "");

  const reload = useCallback(() => {
    void list.reload();
    void mcp.reload();
  }, [list, mcp]);

  // drop selection and tabs of connections that are gone
  useEffect(() => {
    if (!list.data) return;
    const ids = new Set(list.data.map((c) => c.id));
    if (selectedId && !ids.has(selectedId)) setSelectedId(null);
    setTabs((ts) => (ts.some((t) => !ids.has(t.connId)) ? ts.filter((t) => ids.has(t.connId)) : ts));
  }, [list.data, selectedId]);
  useEffect(() => {
    if (activeTab && !tabs.some((t) => t.id === activeTab)) setActiveTab(tabs.length ? tabs[tabs.length - 1].id : null);
  }, [tabs, activeTab]);

  const openTab = (t: Tab) => {
    setTabs((ts) => (ts.some((x) => x.id === t.id) ? ts : [...ts, t]));
    setActiveTab(t.id);
    setSelectedId(t.connId);
  };
  const closeTab = (id: string) => {
    setTabs((ts) => {
      const i = ts.findIndex((t) => t.id === id);
      const next = ts.filter((t) => t.id !== id);
      if (id === activeTab) setActiveTab(next.length ? next[Math.min(i, next.length - 1)].id : null);
      return next;
    });
  };

  const loadTypes = async (c: ConnectionView) => {
    setTypes((s) => ({ ...s, [c.id]: { loading: true } }));
    try {
      const items = (await BrowseService.ResourceTypes(c.id)) ?? [];
      setTypes((s) => ({ ...s, [c.id]: { loading: false, items } }));
      setStatuses((s) => (s[c.id]?.state === "testing" ? s : { ...s, [c.id]: { state: "ok", result: s[c.id]?.result } }));
    } catch (e) {
      setTypes((s) => ({ ...s, [c.id]: { loading: false, error: errorMessage(e) } }));
      setStatuses((s) => ({ ...s, [c.id]: { state: "error", result: { ok: false, error: errorMessage(e), seconds: 0 } } }));
    }
  };

  const openResource = (c: ConnectionView, rt: ResourceType) =>
    openTab({ id: `list:${c.id}:${rt.resource}`, kind: "list", connId: c.id, resource: rt.resource, title: rt.name, namespaced: rt.namespaced });

  const runTest = async (c: ConnectionView) => {
    openTab({ id: `conn:${c.id}`, kind: "connection", connId: c.id });
    setTestingId(c.id);
    setLastTestedId(c.id);
    setStatuses((s) => ({ ...s, [c.id]: { state: "testing" } }));
    try {
      const result = await testOp.run("test", (op) => ConnectionService.Test(op, c.id));
      setStatuses((s) => ({ ...s, [c.id]: { state: result.ok ? "ok" : "error", result } }));
    } catch (e) {
      setStatuses((s) => ({ ...s, [c.id]: { state: "error", result: { ok: false, error: errorMessage(e), seconds: 0 } } }));
    } finally {
      setTestingId(null);
    }
  };

  const remove = async (c: ConnectionView) => {
    setDialog(null);
    try {
      await ConnectionService.Delete(c.id);
      reload();
    } catch (e) {
      setError(errorMessage(e));
    }
  };

  const openSettings = (section: SettingsSection) => setDialog({ kind: "settings", section });

  const renderTab = (t: Tab) => {
    const c = connById(t.connId);
    if (!c) return null;
    switch (t.kind) {
      case "connection":
        return (
          <div className="h-full overflow-y-auto">
            <ConnectionPage
              conn={c}
              status={statuses[c.id]}
              steps={lastTestedId === c.id ? testOp.steps : []}
              testing={testingId === c.id}
              onTest={() => void runTest(c)}
              onEdit={() => setDialog({ kind: "connection", conn: c })}
              onDelete={() => setDialog({ kind: "delete", conn: c })}
            />
          </div>
        );
      case "list":
        return (
          <ResourceListPage
            key={t.id}
            conn={c}
            resource={t.resource}
            title={t.title}
            namespaced={t.namespaced}
            onOpen={(ns, name, kind) =>
              openTab({ id: `obj:${c.id}:${t.resource}:${ns}/${name}`, kind: "object", connId: c.id, resource: t.resource, kindName: kind, namespace: ns, name })
            }
          />
        );
      case "object":
        return <ObjectPage key={t.id} conn={c} resource={t.resource} kind={t.kindName} namespace={t.namespace} name={t.name} onDeleted={() => closeTab(t.id)} />;
    }
  };

  return (
    <TooltipProvider delayDuration={300}>
      <div className="flex h-full flex-col">
        <AppToolbar
          dark={dark}
          onToggleTheme={toggle}
          onNewConnection={() => setDialog({ kind: "connection" })}
          onImport={() => setDialog({ kind: "import" })}
          onMCP={() => openSettings("mcp")}
          onSettings={() => openSettings("about")}
          onRefresh={reload}
        />
        <div className="flex min-h-0 flex-1">
          {sidebarOpen ? (
            <AppSidebar
              connections={conns}
              statuses={statuses}
              selectedId={selected?.id ?? null}
              onSelect={(id) => openTab({ id: `conn:${id}`, kind: "connection", connId: id })}
              onTest={(c) => void runTest(c)}
              onEdit={(c) => setDialog({ kind: "connection", conn: c })}
              onDelete={(c) => setDialog({ kind: "delete", conn: c })}
              onImport={() => setDialog({ kind: "import" })}
              onRefresh={reload}
              onCollapse={() => setSidebarOpen(false)}
              types={types}
              onExpand={(c) => void loadTypes(c)}
              onOpenResource={openResource}
            />
          ) : (
            <div className="border-r p-1">
              <Button variant="ghost" size="icon-sm" onClick={() => setSidebarOpen(true)}>
                <ChevronsRightIcon />
              </Button>
            </div>
          )}
          <main className="flex min-w-0 flex-1 flex-col">
            {(secrets.data && !secrets.data.available) || error || list.error ? (
              <div className="flex flex-col gap-2 px-4 pt-3">
                {secrets.data && !secrets.data.available && (
                  <Notice kind="warning">Credentials kept by kbx are unavailable: {secrets.data.error}. Remote kubeconfigs and exec plugins still work.</Notice>
                )}
                {list.error && <Notice kind="error">{list.error}</Notice>}
                {error && <Notice kind="error">{error}</Notice>}
              </div>
            ) : null}
            <AppTabBar tabs={tabs} activeId={activeTab} connections={conns} onActivate={setActiveTab} onClose={closeTab} />
            <div className="min-h-0 flex-1">
              {active ? (
                renderTab(active)
              ) : (
                <div className="h-full overflow-y-auto">
                  <WelcomePage
                    connections={conns}
                    statuses={statuses}
                    mcp={mcp.data}
                    onOpen={(id) => openTab({ id: `conn:${id}`, kind: "connection", connId: id })}
                    onNewConnection={() => setDialog({ kind: "connection" })}
                    onImport={() => setDialog({ kind: "import" })}
                    onMCP={() => openSettings("mcp")}
                    onSettings={() => openSettings("about")}
                  />
                </div>
              )}
            </div>
          </main>
        </div>
        <StatusBar selected={selected} />
      </div>

      {dialog?.kind === "connection" && (
        <ConnectionDialog
          initial={dialog.conn}
          onClose={() => setDialog(null)}
          onSaved={(id) => {
            setDialog(null);
            setTypes((s) => {
              const n = { ...s };
              delete n[id]; // settings may have changed: reload types on next expand
              return n;
            });
            openTab({ id: `conn:${id}`, kind: "connection", connId: id });
            reload();
          }}
        />
      )}
      {dialog?.kind === "import" && (
        <ImportDialog
          onClose={() => setDialog(null)}
          onImported={() => {
            setDialog(null);
            reload();
          }}
        />
      )}
      {dialog?.kind === "settings" && <SettingsDialog section={dialog.section} onClose={() => setDialog(null)} onSaved={reload} />}
      {dialog?.kind === "delete" && <ConfirmDeleteDialog conn={dialog.conn} onCancel={() => setDialog(null)} onConfirm={() => void remove(dialog.conn)} />}
      <AskpassDialog />
    </TooltipProvider>
  );
}
