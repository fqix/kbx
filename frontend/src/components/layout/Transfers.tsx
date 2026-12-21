// The file transfers of this session, in the side panel: progress, pause,
// resume, cancel and, for downloads, the file manager.
import { useEffect, useRef, useState, type ReactNode } from "react";
import { DownloadIcon, FolderOpenIcon, PauseIcon, PlayIcon, RotateCwIcon, UploadIcon, XIcon } from "lucide-react";
import { BrowseService, errorMessage, onTransfers, type ConnectionView, type TransferView } from "@/api";
import { Button } from "@/components/ui/button";
import { Tip } from "@/components/ui/tooltip";
import { useT } from "@/i18n";
import { cn } from "@/utils";
import { connLabel } from "@/utils/connection";
import { formatBytes } from "@/utils/k8s";

/** The file transfers, kept current. */
export function useTransfers(): TransferView[] {
  const [list, setList] = useState<TransferView[]>([]);
  const request = useRef(0); // ignores responses of superseded requests
  useEffect(() => {
    const load = () => {
      const id = ++request.current;
      BrowseService.Transfers()
        .then((l) => id === request.current && setList(l ?? []))
        .catch(() => {});
    };
    load();
    return onTransfers(load);
  }, []);
  return list;
}

export function TransfersList({ list, connections }: { list: TransferView[]; connections: ConnectionView[] }) {
  const t = useT();
  const [error, setError] = useState("");
  const act = (call: Promise<void>) => {
    setError("");
    call.catch((e) => setError(errorMessage(e)));
  };
  return (
    <div className="flex min-h-0 flex-1 flex-col">
      <div className="flex h-8.5 shrink-0 items-center border-b border-border/75 bg-muted/25 px-3 text-xs text-muted-foreground">
        <span className="flex-1">{t("shell.transfers.title")}</span>
        <Button variant="ghost" size="xs" disabled={!list.some((v) => v.state !== "running" && v.state !== "paused")} onClick={() => act(BrowseService.ClearTransfers())}>
          {t("shell.transfers.clear")}
        </Button>
      </div>
      {error && <div className="border-b px-3 py-1.5 text-xs break-words text-destructive">{error}</div>}
      {list.length === 0 ? (
        <p className="p-6 text-center text-xs text-muted-foreground">{t("shell.transfers.none")}</p>
      ) : (
        <ul className="min-h-0 flex-1 overflow-y-auto text-sm">
          {list.map((v) => (
            <TransferRow key={v.id} view={v} conn={connections.find((c) => c.id === v.conn_id)} act={act} />
          ))}
        </ul>
      )}
    </div>
  );
}

function TransferRow({ view: v, conn, act }: { view: TransferView; conn?: ConnectionView; act: (call: Promise<void>) => void }) {
  const t = useT();
  const Icon = v.upload ? UploadIcon : DownloadIcon;
  const percent = v.total > 0 ? Math.min(100, Math.floor((v.bytes / v.total) * 100)) : null;
  const amount = v.total >= 0 && v.state !== "done" ? `${formatBytes(v.bytes)} / ${formatBytes(v.total)}` : formatBytes(v.bytes);
  const state = () => {
    switch (v.state) {
      case "running":
        return v.verifying ? t("shell.transfers.verifying") : `${percent === null ? "" : `${percent}% · `}${formatBytes(v.rate)}/s`;
      case "paused":
        return t("shell.transfers.paused");
      case "done":
        return v.verified === "sha256" ? t("shell.transfers.doneChecksum") : v.verified === "size" ? t("shell.transfers.doneSize") : t("shell.transfers.done");
      case "canceled":
        return t("shell.transfers.canceled");
      default:
        return t("shell.transfers.failed");
    }
  };
  const open = v.state === "running" || v.state === "paused" || v.state === "failed";
  return (
    <li className="flex items-start gap-2 border-b px-3 py-2 last:border-b-0">
      <Icon className="mt-0.5 size-3.5 shrink-0 text-muted-foreground" aria-label={v.upload ? t("shell.transfers.upload") : t("shell.transfers.download")} />
      <div className="min-w-0 flex-1">
        <div className="truncate font-mono text-xs" title={`${v.upload ? v.local : v.remote} → ${v.upload ? v.remote : v.local}`}>
          {v.upload ? v.remote : v.local}
        </div>
        <div className="truncate text-xs text-muted-foreground">
          {conn ? connLabel(conn) : "?"}, {v.namespace}/{v.pod} ({v.container})
        </div>
        {(v.state === "running" || v.state === "paused") && percent !== null && (
          <div className="my-1 h-1 overflow-hidden rounded-full bg-muted">
            <div className={cn("h-full rounded-full", v.state === "paused" ? "bg-muted-foreground/60" : "bg-primary")} style={{ width: `${percent}%` }} />
          </div>
        )}
        <div className={cn("text-xs tabular-nums", v.state === "failed" ? "text-destructive" : v.state === "done" ? "text-success" : "text-muted-foreground")}>
          {state()}
          <span className="text-muted-foreground"> · {amount}</span>
          {v.skipped > 0 && <span className="text-warning"> · {t("shell.transfers.skipped", { count: v.skipped })}</span>}
        </div>
        {v.error && <div className="selectable text-xs break-words whitespace-pre-wrap text-destructive">{v.error}</div>}
        {v.warning && <div className="selectable text-xs break-words whitespace-pre-wrap text-warning">{v.warning}</div>}
      </div>
      {v.state === "running" && v.resumable && !v.verifying && (
        <RowButton label={t("shell.transfers.pause")} onClick={() => act(BrowseService.PauseTransfer(v.id))}>
          <PauseIcon className="size-3.5" />
        </RowButton>
      )}
      {(v.state === "paused" || v.state === "failed") && (
        <RowButton label={v.resumable ? t("shell.transfers.resume") : t("shell.transfers.retry")} onClick={() => act(BrowseService.ResumeTransfer(v.id))}>
          {v.resumable ? <PlayIcon className="size-3.5" /> : <RotateCwIcon className="size-3.5" />}
        </RowButton>
      )}
      {open && (
        <RowButton label={t("shell.transfers.cancel")} className="text-destructive" onClick={() => act(BrowseService.CancelTransfer(v.id))}>
          <XIcon className="size-3.5" />
        </RowButton>
      )}
      {v.state === "done" && !v.upload && (
        <RowButton label={t("shell.transfers.reveal")} onClick={() => act(BrowseService.RevealTransfer(v.id))}>
          <FolderOpenIcon className="size-3.5" />
        </RowButton>
      )}
    </li>
  );
}

function RowButton(props: { label: string; className?: string; onClick: () => void; children: ReactNode }) {
  return (
    <Tip label={props.label}>
      <button aria-label={props.label} className={cn("rounded p-1 hover:bg-accent", props.className)} onClick={props.onClick}>
        {props.children}
      </button>
    </Tip>
  );
}
