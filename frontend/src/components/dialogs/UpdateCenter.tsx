// The Update Center, opened from the toolbar: new versions of Theseus and of the
// installed theseus-mcp, and the release notes (DBX update center layout).
import { useState, type ReactNode } from "react";
import { LoaderCircleIcon, RefreshCwIcon } from "lucide-react";
import { MCPService, UpdateService, errorMessage, type MCPStatus } from "@/api";
import { Notice } from "@/components/common";
import { Markdown } from "@/components/common/Markdown";
import { ago, mcpOutdated, stageText, useUpdateStatus } from "@/components/common/Updates";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { useT } from "@/i18n";

const tabClass =
  "flex-none rounded-none border-0 border-b-2 border-transparent px-0 pb-2 data-[state=active]:border-transparent data-[state=active]:border-b-primary data-[state=active]:bg-transparent data-[state=active]:shadow-none";

export function UpdateCenter(props: { mcp?: MCPStatus; onMCPChanged: () => void; onClose: () => void }) {
  const t = useT();
  const { mcp } = props;
  const status = useUpdateStatus();
  const [chosen, setTab] = useState<string | null>(null);
  const [installingMCP, setInstallingMCP] = useState(false);
  const [error, setError] = useState("");

  const app = status?.available;
  const mcpNew = mcpOutdated(mcp);
  const count = (app ? 1 : 0) + (mcpNew ? 1 : 0);
  const updating = installingMCP || !!status?.installing;
  const busy = updating || !!status?.checking; // a check may change which version gets installed
  const tab = chosen ?? (!app && mcpNew ? "mcp" : "theseus");
  const progress = status?.installing && status.stage === "download" && status.progress?.total ? status.progress.written / status.progress.total : undefined;

  const run = async (fn: () => Promise<unknown>) => {
    setError("");
    try {
      await fn();
    } catch (e) {
      setError(errorMessage(e));
    }
  };
  const updateMCP = async () => {
    setTab(tab); // the default tab changes once this is done
    setInstallingMCP(true);
    try {
      await MCPService.Install();
      props.onMCPChanged();
    } finally {
      setInstallingMCP(false);
    }
  };
  // Theseus last: it restarts
  const updateAll = async () => {
    if (mcpNew) await updateMCP();
    if (app) await UpdateService.Install();
  };
  const updateTab = tab === "mcp" ? mcpNew && updateMCP : app && (() => UpdateService.Install());

  return (
    <Dialog open onOpenChange={(o) => !o && props.onClose()}>
      <DialogContent className="gap-0 overflow-hidden p-0 sm:max-w-[480px]" aria-describedby={undefined}>
        <div className="flex flex-col gap-2 border-b px-4 py-3">
          <div className="flex h-7 items-center gap-2 pr-7">
            <DialogTitle>{t("settings.updates.center")}</DialogTitle>
            {count > 0 && <Badge variant="secondary">{t("settings.updates.count", { count })}</Badge>}
            <div className="flex-1" />
            {count > 0 && (
              <Button size="xs" disabled={busy} onClick={() => void run(updateAll)}>
                {updating && <LoaderCircleIcon className="animate-spin" />} {t("settings.updates.all")}
              </Button>
            )}
          </div>
          {updating && (
            <div className="flex flex-col gap-1.5">
              <span className="text-xs text-muted-foreground">{status?.installing ? stageText(status) : t("settings.updates.updating")}</span>
              <div className="h-1 overflow-hidden rounded bg-muted">
                <div className={`h-full rounded bg-primary transition-all ${progress === undefined ? "w-1/2 animate-pulse" : ""}`} style={progress === undefined ? undefined : { width: `${progress * 100}%` }} />
              </div>
            </div>
          )}
        </div>

        <Tabs value={tab} onValueChange={setTab} className="gap-3 p-4">
          <TabsList className="h-auto gap-5 rounded-none border-0 bg-transparent p-0">
            <TabsTrigger value="theseus" className={tabClass}>
              Theseus {app && <Badge variant="secondary">1</Badge>}
            </TabsTrigger>
            <TabsTrigger value="mcp" className={tabClass}>
              MCP {mcpNew && <Badge variant="secondary">1</Badge>}
            </TabsTrigger>
            <TabsTrigger value="changelog" className={tabClass}>
              {t("settings.updates.changelog")}
            </TabsTrigger>
          </TabsList>
          <div className="max-h-60 min-h-20 overflow-y-auto text-sm">
            <TabsContent value="theseus" className="flex flex-col gap-2">
              <Row name="theseus" from={status?.current} to={app?.version}>
                {app ? <Badge variant="secondary">{t("settings.updates.updateAvailable")}</Badge> : status?.last_checked && !status.error && <Badge variant="success">{t("settings.updates.latest")}</Badge>}
              </Row>
              {app && <p className="text-xs text-muted-foreground">{t("settings.updates.installHint")}</p>}
              {status && !status.enabled && <p className="text-xs text-muted-foreground">{t("settings.updates.off", { reason: status.disabled })}</p>}
            </TabsContent>
            <TabsContent value="mcp" className="flex flex-col gap-2">
              <Row name="theseus-mcp" from={mcp?.installed ? mcp.version : undefined} to={mcpNew ? mcp?.app_version : undefined}>
                {mcpNew ? (
                  <Badge variant="secondary">{t("settings.updates.updateAvailable")}</Badge>
                ) : mcp && !mcp.installed ? (
                  <Badge>{t("settings.about.notInstalled")}</Badge>
                ) : (
                  mcp?.version_matches && <Badge variant="success">{t("settings.updates.latest")}</Badge>
                )}
              </Row>
              <p className="text-xs text-muted-foreground">{t("settings.updates.mcpHint")}</p>
            </TabsContent>
            <TabsContent value="changelog" className="selectable">
              {app?.notes?.trim() ? <Markdown text={app.notes.trim()} /> : <p className="text-muted-foreground">{t("settings.updates.noNotes")}</p>}
            </TabsContent>
          </div>
          {status?.failed && <Notice kind="warning">{status.failed}</Notice>}
          {(error || status?.error) && <Notice kind="error">{error || status?.error}</Notice>}
        </Tabs>

        <div className="flex items-center justify-end gap-2 border-t bg-muted/40 px-4 py-2">
          {updating ? (
            <Button variant="ghost" size="xs" onClick={props.onClose}>
              {t("settings.updates.background")}
            </Button>
          ) : (
            <>
              <span className="mr-auto text-xs text-muted-foreground">
                {status?.enabled && (status.last_checked ? t("settings.updates.checkedAt", { when: ago(status.last_checked) }) : t("settings.updates.notChecked"))}
              </span>
              <Button variant="ghost" size="xs" disabled={!status?.enabled || status.checking} onClick={() => void run(() => UpdateService.Check())}>
                <RefreshCwIcon className={status?.checking ? "animate-spin" : undefined} /> {status?.checking ? t("settings.updates.checking") : t("settings.updates.checkNow")}
              </Button>
            </>
          )}
          {(updating || updateTab) && (
            <Button size="xs" disabled={busy} onClick={() => updateTab && void run(updateTab)}>
              {updating ? (
                <>
                  <LoaderCircleIcon className="animate-spin" /> {t("settings.updates.updating")}
                </>
              ) : (
                t(tab === "mcp" ? "settings.updates.badge" : "settings.updates.install")
              )}
            </Button>
          )}
        </div>
      </DialogContent>
    </Dialog>
  );
}

function Row(props: { name: string; from?: string; to?: string; children: ReactNode }) {
  return (
    <div className="flex items-center gap-3 rounded-lg border border-border/80 px-3 py-2">
      <span className="font-medium">{props.name}</span>
      <div className="flex-1" />
      <span className="selectable text-muted-foreground">{[props.from, props.to].filter(Boolean).join(" → ")}</span>
      {props.children}
    </div>
  );
}
