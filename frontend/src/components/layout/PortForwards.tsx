// Port forwards: the running ones in the status bar (open, copy, save, stop),
// with the saved ones that are not running (start, auto-start, delete), and
// a connection's saved forwards on its page.
import { useEffect, useState } from "react";
import { Browser } from "@wailsio/runtime";
import { ArrowRightLeftIcon, BookmarkIcon, CopyIcon, ExternalLinkIcon, PlayIcon, SquareIcon, Trash2Icon, ZapIcon } from "lucide-react";
import { BrowseService, errorMessage, onForwards, type ConnectionView, type PortForwardView, type SavedForward } from "@/api";
import { forwardURL } from "@/components/dialogs/PortForwardDialog";
import { Notice } from "@/components/common";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader } from "@/components/ui/card";
import { DropdownMenu, DropdownMenuContent, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Tip } from "@/components/ui/tooltip";
import { useT } from "@/i18n";
import { cn } from "@/utils";
import { connLabel } from "@/utils/connection";

/** The running and the saved port forwards, kept current. */
function useForwards() {
  const [running, setRunning] = useState<PortForwardView[]>([]);
  const [saved, setSaved] = useState<SavedForward[]>([]);
  useEffect(() => {
    const load = () => {
      BrowseService.PortForwards()
        .then((l) => setRunning(l ?? []))
        .catch(() => {});
      BrowseService.SavedForwards()
        .then((l) => setSaved(l ?? []))
        .catch(() => {});
    };
    load();
    return onForwards(load);
  }, []);
  return { running, saved };
}

const target = (f: { kind: string; name: string; port: number }) => `${f.kind.toLowerCase()}/${f.name}:${f.port}`;

function IconButton(props: { tip: string; onClick: () => void; className?: string; children: React.ReactNode }) {
  return (
    <Tip label={props.tip}>
      <button className={cn("rounded p-1 hover:bg-accent", props.className)} aria-label={props.tip} onClick={props.onClick}>
        {props.children}
      </button>
    </Tip>
  );
}

/** Start, auto-start and delete for a saved forward that is not running. */
function SavedActions({ f, onError }: { f: SavedForward; onError: (e: string) => void }) {
  const t = useT();
  const run = (p: Promise<unknown>) => void p.catch((e) => onError(errorMessage(e)));
  return (
    <>
      <IconButton tip={t("shell.portForwards.start")} onClick={() => run(BrowseService.StartSavedForward(f.id))}>
        <PlayIcon className="size-3.5" />
      </IconButton>
      <IconButton
        tip={f.auto_start ? t("shell.portForwards.autoStartOn") : t("shell.portForwards.autoStartOff")}
        className={f.auto_start ? "text-primary" : "text-muted-foreground"}
        onClick={() => run(BrowseService.SaveForward({ ...f, auto_start: !f.auto_start }, ""))}
      >
        <ZapIcon className={cn("size-3.5", f.auto_start && "fill-current")} />
      </IconButton>
      <IconButton tip={t("shell.portForwards.forget")} className="text-destructive" onClick={() => run(BrowseService.DeleteSavedForward(f.id))}>
        <Trash2Icon className="size-3.5" />
      </IconButton>
    </>
  );
}

export function PortForwards({ connections }: { connections: ConnectionView[] }) {
  const t = useT();
  const { running, saved } = useForwards();
  const [error, setError] = useState("");
  const idle = saved.filter((s) => !running.some((r) => r.saved === s.id));
  if (running.length === 0 && saved.length === 0) return null;
  const connName = (id: string) => {
    const c = connections.find((c) => c.id === id);
    return c ? connLabel(c) : "?";
  };
  const save = (f: PortForwardView) =>
    void BrowseService.SaveForward({ id: "", conn_id: f.conn_id, namespace: f.namespace, kind: f.kind, name: f.name, port: f.port, local_port: f.local_port }, f.id).catch((e) =>
      setError(errorMessage(e)),
    );
  return (
    <DropdownMenu onOpenChange={() => setError("")}>
      <DropdownMenuTrigger asChild>
        <button className="flex items-center gap-1 rounded px-1.5 hover:bg-accent hover:text-foreground">
          <ArrowRightLeftIcon className="size-3" />
          {running.length > 0 ? t("shell.portForwards.count", { count: running.length }) : t("shell.portForwards.savedOnly")}
          {running.some((f) => f.last_error) && <span className="text-warning">!</span>}
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" side="top" className="w-[30rem] p-0 font-sans">
        <ul className="max-h-96 overflow-y-auto text-sm">
          {running.map((f) => (
            <li key={f.id} className="flex items-start gap-2 border-b px-3 py-2 last:border-b-0">
              <div className="min-w-0 flex-1">
                <div className="flex items-center gap-1.5 font-mono text-xs">
                  {f.address} → {target(f)}
                  {f.saved && <Badge variant="secondary">{t("shell.portForwards.savedBadge")}</Badge>}
                </div>
                <div className="text-xs text-muted-foreground">
                  {connName(f.conn_id)}, {f.namespace}
                  {f.connections > 0 && t("shell.portForwards.openConnections", { count: f.connections })}
                </div>
                {f.last_error && <div className="text-xs break-words text-warning">{f.last_error}</div>}
              </div>
              <IconButton tip={t("shell.portForwards.openInBrowser")} onClick={() => void Browser.OpenURL(forwardURL(f))}>
                <ExternalLinkIcon className="size-3.5" />
              </IconButton>
              <IconButton tip={t("shell.portForwards.copyAddress")} onClick={() => void navigator.clipboard.writeText(f.address)}>
                <CopyIcon className="size-3.5" />
              </IconButton>
              {!f.saved && (
                <IconButton tip={t("shell.portForwards.save")} onClick={() => save(f)}>
                  <BookmarkIcon className="size-3.5" />
                </IconButton>
              )}
              <IconButton tip={t("shell.portForwards.stop")} className="text-destructive" onClick={() => void BrowseService.StopPortForward(f.id)}>
                <SquareIcon className="size-3.5" />
              </IconButton>
            </li>
          ))}
          {idle.length > 0 && <li className="bg-muted/40 px-3 py-1 text-xs font-medium text-muted-foreground">{t("shell.portForwards.saved")}</li>}
          {idle.map((f) => (
            <li key={f.id} className="flex items-start gap-2 border-b px-3 py-2 last:border-b-0">
              <div className="min-w-0 flex-1">
                <div className="font-mono text-xs text-muted-foreground">
                  127.0.0.1:{f.local_port} → {target(f)}
                </div>
                <div className="text-xs text-muted-foreground">
                  {connName(f.conn_id)}, {f.namespace}
                </div>
              </div>
              <SavedActions f={f} onError={setError} />
            </li>
          ))}
        </ul>
        {error && (
          <Notice kind="error" className="m-2">
            {error}
          </Notice>
        )}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/** A connection's saved port forwards, on its page. */
export function SavedForwardsCard({ conn }: { conn: ConnectionView }) {
  const t = useT();
  const { running, saved } = useForwards();
  const [error, setError] = useState("");
  const mine = saved.filter((f) => f.conn_id === conn.id);
  if (mine.length === 0) return null;
  const runningOf = (f: SavedForward) => running.find((r) => r.saved === f.id);
  const startAll = async () => {
    setError("");
    const errs: string[] = [];
    for (const f of mine.filter((f) => !runningOf(f))) {
      try {
        await BrowseService.StartSavedForward(f.id);
      } catch (e) {
        errs.push(`${target(f)}: ${errorMessage(e)}`);
      }
    }
    setError(errs.join("\n"));
  };
  return (
    <Card className="overflow-hidden">
      <CardHeader>
        <div className="flex w-full items-center gap-2">
          <span className="flex-1">{t("shell.portForwards.savedTitle")}</span>
          <Button variant="outline" size="xs" disabled={mine.every((f) => runningOf(f))} onClick={() => void startAll()}>
            <PlayIcon /> {t("shell.portForwards.startAll")}
          </Button>
        </div>
      </CardHeader>
      <CardContent className="divide-y divide-border/65 p-0">
        {mine.map((f) => {
          const r = runningOf(f);
          return (
            <div key={f.id} className="flex items-center gap-2 px-4 py-2 text-[13px]">
              <span className={cn("size-2 shrink-0 rounded-full", r ? (r.last_error ? "bg-warning" : "bg-success") : "bg-muted-foreground/40")} />
              <span className="selectable min-w-0 flex-1 font-mono text-xs">
                127.0.0.1:{f.local_port} → {target(f)} <span className="text-muted-foreground">({f.namespace})</span>
              </span>
              {r ? (
                <>
                  <IconButton tip={t("shell.portForwards.openInBrowser")} onClick={() => void Browser.OpenURL(forwardURL(r))}>
                    <ExternalLinkIcon className="size-3.5" />
                  </IconButton>
                  <IconButton tip={t("shell.portForwards.stop")} className="text-destructive" onClick={() => void BrowseService.StopPortForward(r.id)}>
                    <SquareIcon className="size-3.5" />
                  </IconButton>
                </>
              ) : (
                <SavedActions f={f} onError={setError} />
              )}
            </div>
          );
        })}
        {error && (
          <Notice kind="error" className="m-2 whitespace-pre-wrap">
            {error}
          </Notice>
        )}
      </CardContent>
    </Card>
  );
}
