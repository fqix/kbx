// In-app updates: the toolbar badge that says a new version is out, and the
// About page panel to check, read the release notes, and update in place.
import { useEffect, useState } from "react";
import { ArrowUpCircleIcon, RefreshCwIcon } from "lucide-react";
import { UpdateService, errorMessage, onUpdate, type UpdateStatus } from "@/api";
import { Notice } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Label } from "@/components/ui/label";
import { Switch } from "@/components/ui/switch";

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

/** A toolbar button shown while a newer version is available. */
export function UpdateBadge(props: { onClick: () => void }) {
  const status = useUpdateStatus();
  if (!status?.available) return null;
  return (
    <Button variant="outline" size="xs" onClick={props.onClick} title="See what's new and update">
      <ArrowUpCircleIcon /> kbx {status.available.version}
    </Button>
  );
}

function stageText(s: UpdateStatus): string {
  switch (s.stage) {
    case "download": {
      const p = s.progress;
      if (!p || !p.total) return "Downloading…";
      return `Downloading… ${Math.floor((p.written / p.total) * 100)}% of ${(p.total / 1024 / 1024).toFixed(1)} MB`;
    }
    case "files":
      return "Updating the agent packages and kbx-mcp…";
    case "restart":
      return "Restarting into the new version…";
    default:
      return "Updating…";
  }
}

function ago(iso?: string): string {
  if (!iso) return "";
  const min = Math.round((Date.now() - new Date(iso).getTime()) / 60000);
  if (min < 1) return "just now";
  if (min < 60) return `${min} min ago`;
  const h = Math.round(min / 60);
  return h < 24 ? `${h} h ago` : new Date(iso).toLocaleString();
}

/** The Updates part of Settings → About. */
export function UpdatesPanel() {
  const status = useUpdateStatus();
  const [error, setError] = useState("");
  if (!status) return null;
  if (!status.enabled) {
    return <p className="text-sm text-muted-foreground">In-app updates are off: {status.disabled}.</p>;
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
            ? "Checking for updates…"
            : avail
              ? `kbx ${avail.version} is available.`
              : status.last_checked
                ? `kbx is up to date (checked ${ago(status.last_checked)}).`
                : "Not checked yet."}
        </span>
        <Button variant="outline" size="sm" disabled={busy} onClick={() => void run(() => UpdateService.Check())}>
          <RefreshCwIcon /> Check now
        </Button>
      </div>
      {avail && (
        <div className="flex flex-col gap-2 rounded-md border p-3">
          {avail.notes?.trim() && <div className="selectable max-h-48 overflow-y-auto whitespace-pre-wrap text-xs text-muted-foreground">{avail.notes.trim()}</div>}
          <div className="flex items-center gap-2">
            <Button size="sm" disabled={busy} onClick={() => void run(() => UpdateService.Install())}>
              Update and restart
            </Button>
            <span className="text-xs text-muted-foreground">
              {status.installing ? stageText(status) : "kbx restarts into the new version; open terminals and port forwards are closed."}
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
          Check for updates when kbx starts and once a day
        </Label>
      </div>
      {status.failed && <Notice kind="warning">{status.failed}</Notice>}
      {(error || status.error) && <Notice kind="error">{error || status.error}</Notice>}
    </div>
  );
}
