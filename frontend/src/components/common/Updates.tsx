// In-app updates: the toolbar button that says a new version is out, and the
// About page panel to check, read the release notes, and update in place. The
// button opens the Update Center (dialogs/UpdateCenter.tsx).
import { useEffect, useState } from "react";
import { CloudDownloadIcon, RefreshCwIcon } from "lucide-react";
import { UpdateService, errorMessage, onUpdate, type MCPStatus, type UpdateStatus } from "@/api";
import { Notice } from "@/components/common";
import { Markdown } from "@/components/common/Markdown";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";
import { Tip } from "@/components/ui/tooltip";
import { dateLocale, t, useT } from "@/i18n";

/** The update status, kept current by the backend's update events. */
export function useUpdateStatus(): UpdateStatus | null {
  const [status, setStatus] = useState<UpdateStatus | null>(null);
  useEffect(() => {
    let live = true;
    let evented = false; // an event is newer than the initial Status() call
    void UpdateService.Status().then((s) => live && !evented && setStatus(s));
    const off = onUpdate((s) => {
      evented = true;
      setStatus(s);
    });
    return () => {
      live = false;
      off();
    };
  }, []);
  return status;
}

/** Whether the installed theseus-mcp is of another version than the one this Theseus brings. */
export function mcpOutdated(mcp?: MCPStatus): boolean {
  return !!mcp?.installed && !mcp.version_matches && mcp.can_install;
}

/** The toolbar button of the Update Center: an icon, or "Update" while there is something to update. */
export function UpdateButton(props: { mcp?: MCPStatus; onClick: () => void }) {
  useT();
  const status = useUpdateStatus();
  if (status?.available || mcpOutdated(props.mcp)) {
    return (
      <Button size="xs" className="mr-1" onClick={props.onClick}>
        <CloudDownloadIcon /> {t("settings.updates.badge")}
      </Button>
    );
  }
  return (
    <Tip label={t("settings.updates.center")}>
      <Button variant="ghost" size="icon-sm" aria-label={t("settings.updates.center")} onClick={props.onClick}>
        <CloudDownloadIcon />
      </Button>
    </Tip>
  );
}

export function stageText(s: UpdateStatus): string {
  switch (s.stage) {
    case "download": {
      const p = s.progress;
      if (!p || !p.total) return t("settings.updates.downloading");
      return t("settings.updates.downloadingProgress", { percent: Math.floor((p.written / p.total) * 100), size: (p.total / 1024 / 1024).toFixed(1) });
    }
    case "files":
      return t("settings.updates.files");
    case "restart":
      return t("settings.updates.restarting");
    default:
      return t("settings.updates.updating");
  }
}

export function ago(iso?: string): string {
  if (!iso) return "";
  const min = Math.round((Date.now() - new Date(iso).getTime()) / 60000);
  if (min < 1) return t("common.justNow");
  if (min < 60) return t("common.minutesAgo", { n: min });
  const h = Math.round(min / 60);
  return h < 24 ? t("common.hoursAgo", { n: h }) : new Date(iso).toLocaleString(dateLocale());
}

/** The Updates part of Settings → About. */
export function UpdatesPanel() {
  useT();
  const status = useUpdateStatus();
  const [error, setError] = useState("");
  if (!status) return null;
  if (!status.enabled) {
    return <p className="text-sm text-muted-foreground">{t("settings.updates.off", { reason: status.disabled })}</p>;
  }
  const run = async (fn: () => Promise<unknown>) => {
    setError("");
    try {
      await fn();
    } catch (e) {
      setError(errorMessage(e));
    }
  };
  const busy = status.checking || status.installing;
  const avail = status.available;
  return (
    <div className="flex flex-col gap-2 text-sm">
      <div className="flex items-center gap-2">
        <span className="flex-1">
          {status.checking
            ? t("settings.updates.checking")
            : avail
              ? t("settings.updates.available", { version: avail.version })
              : status.last_checked
                ? t("settings.updates.upToDate", { when: ago(status.last_checked) })
                : t("settings.updates.notChecked")}
        </span>
        <Button variant="outline" size="sm" disabled={busy} onClick={() => void run(() => UpdateService.Check())}>
          <RefreshCwIcon /> {t("settings.updates.checkNow")}
        </Button>
      </div>
      {avail && (
        <div className="flex flex-col gap-2 rounded-md border p-3">
          {avail.notes?.trim() && (
            <div className="selectable max-h-48 overflow-y-auto text-muted-foreground [&>div]:text-xs">
              <Markdown text={avail.notes.trim()} />
            </div>
          )}
          <div className="flex items-center gap-2">
            <Button size="sm" disabled={busy} onClick={() => void run(() => UpdateService.Install())}>
              {t("settings.updates.install")}
            </Button>
            <span className="text-xs text-muted-foreground">
              {status.installing ? stageText(status) : t("settings.updates.installHint")}
            </span>
          </div>
          {status.installing && status.stage === "download" && status.progress?.total ? (
            <div className="h-1 overflow-hidden rounded bg-muted">
              <div className="h-full bg-primary transition-all" style={{ width: `${(status.progress.written / status.progress.total) * 100}%` }} />
            </div>
          ) : null}
        </div>
      )}
      <div className="flex items-center gap-2">
        <Switch id="update-auto" checked={status.auto_check} onCheckedChange={(v) => void run(() => UpdateService.SetAutoCheck(v))} />
        <Label htmlFor="update-auto" className="font-normal">
          {t("settings.updates.auto")}
        </Label>
      </div>
      {status.failed && <Notice kind="warning">{status.failed}</Notice>}
      {(error || status.error) && <Notice kind="error">{error || status.error}</Notice>}
    </div>
  );
}
