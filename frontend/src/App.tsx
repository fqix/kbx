// App shell in the DBX layout: toolbar on top, connection tree on the left,
// welcome dashboard or connection page in the middle, status bar at the bottom.
import { useCallback, useEffect, useState } from "react";
import { ChevronsRightIcon } from "lucide-react";
import { ConnectionService, MCPService, errorMessage, type ConnectionView } from "@/api";
import { Notice } from "@/components/common";
import { AskpassDialog } from "@/components/dialogs/AskpassDialog";
import { ConfirmDeleteDialog } from "@/components/dialogs/ConfirmDeleteDialog";
import { ConnectionDialog } from "@/components/dialogs/ConnectionDialog";
import { ImportDialog } from "@/components/dialogs/ImportDialog";
import { SettingsDialog, type SettingsSection } from "@/components/dialogs/SettingsDialog";
import { AppSidebar } from "@/components/layout/AppSidebar";
import { AppToolbar } from "@/components/layout/AppToolbar";
import { StatusBar } from "@/components/layout/StatusBar";
import { Button } from "@/components/ui/button";
import { TooltipProvider } from "@/components/ui/tooltip";
import { useLoad, useProgressOp, useTheme } from "@/hooks";
import { ConnectionPage } from "@/pages/connection/ConnectionPage";
import { WelcomePage } from "@/pages/welcome/WelcomePage";
import type { ConnStatus } from "@/types";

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
  const [dialog, setDialog] = useState<DialogState>(null);
  const [sidebarOpen, setSidebarOpen] = useState(true);
  const [error, setError] = useState("");
  const testOp = useProgressOp();
  const [testingId, setTestingId] = useState<string | null>(null);
  const [lastTestedId, setLastTestedId] = useState<string | null>(null); // owner of testOp.steps

  const conns = list.data ?? [];
  const selected = conns.find((c) => c.id === selectedId);
  const reload = useCallback(() => {
    void list.reload();
    void mcp.reload();
  }, [list, mcp]);

  // forget the selection when the connection disappears
  useEffect(() => {
    if (selectedId && list.data && !list.data.some((c) => c.id === selectedId)) setSelectedId(null);
  }, [list.data, selectedId]);

  const runTest = async (c: ConnectionView) => {
    setSelectedId(c.id);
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
              selectedId={selectedId}
              onSelect={setSelectedId}
              onTest={(c) => void runTest(c)}
              onEdit={(c) => setDialog({ kind: "connection", conn: c })}
              onDelete={(c) => setDialog({ kind: "delete", conn: c })}
              onImport={() => setDialog({ kind: "import" })}
              onRefresh={reload}
              onCollapse={() => setSidebarOpen(false)}
            />
          ) : (
            <div className="border-r p-1">
              <Button variant="ghost" size="icon-sm" onClick={() => setSidebarOpen(true)}>
                <ChevronsRightIcon />
              </Button>
            </div>
          )}
          <main className="min-w-0 flex-1 overflow-y-auto">
            {(secrets.data && !secrets.data.available) || error || list.error ? (
              <div className="mx-auto flex max-w-[960px] flex-col gap-2 px-8 pt-6">
                {secrets.data && !secrets.data.available && (
                  <Notice kind="warning">Credentials kept by kbx are unavailable: {secrets.data.error}. Remote kubeconfigs and exec plugins still work.</Notice>
                )}
                {list.error && <Notice kind="error">{list.error}</Notice>}
                {error && <Notice kind="error">{error}</Notice>}
              </div>
            ) : null}
            {selected ? (
              <ConnectionPage
                conn={selected}
                status={statuses[selected.id]}
                steps={lastTestedId === selected.id ? testOp.steps : []}
                testing={testingId === selected.id}
                onTest={() => void runTest(selected)}
                onEdit={() => setDialog({ kind: "connection", conn: selected })}
                onDelete={() => setDialog({ kind: "delete", conn: selected })}
              />
            ) : (
              <WelcomePage
                connections={conns}
                statuses={statuses}
                mcp={mcp.data}
                onOpen={setSelectedId}
                onNewConnection={() => setDialog({ kind: "connection" })}
                onImport={() => setDialog({ kind: "import" })}
                onMCP={() => openSettings("mcp")}
                onSettings={() => openSettings("about")}
              />
            )}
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
            setSelectedId(id);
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
