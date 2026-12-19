// The content of a directory in a container, to pick what to copy or where to
// (TransferDialog): a click opens a folder or picks a file.
import { useEffect, useRef, useState } from "react";
import { CornerLeftUpIcon, FileIcon, FileQuestionIcon, FolderIcon, LoaderCircleIcon, RefreshCwIcon } from "lucide-react";
import { BrowseService, errorMessage, type ConnectionView, type ContainerDir } from "@/api";
import { Button } from "@/components/ui/button";
import { Tip } from "@/components/ui/tooltip";
import { useT } from "@/i18n";
import { cn } from "@/utils";
import { formatBytes } from "@/utils/k8s";

/** A directory to list; "" is the container's working directory. A new object lists it again. */
export interface DirRequest {
  path: string;
}

const join = (dir: string, name: string) => (dir === "/" ? `/${name}` : `${dir}/${name}`);
const parent = (dir: string) => dir.replace(/\/[^/]*$/, "") || "/";

export function ContainerBrowser(props: {
  conn: ConnectionView;
  namespace: string;
  pod: string;
  container: string;
  request: DirRequest;
  selected: string; // path of the picked file
  disabled: boolean;
  onLoaded: (path: string) => void;
  onOpen: (path: string) => void;
  onPick: (path: string) => void;
}) {
  const t = useT();
  const { conn, namespace, pod, container, request } = props;
  const [dir, setDir] = useState<ContainerDir | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [again, setAgain] = useState(0);
  const onLoaded = useRef(props.onLoaded);
  onLoaded.current = props.onLoaded;

  useEffect(() => {
    if (!container) return;
    let stale = false; // another directory was asked for meanwhile
    setLoading(true);
    BrowseService.ListContainerDir(conn.id, namespace, pod, container, request.path)
      .then((d) => {
        if (stale) return;
        setDir(d);
        setError("");
        onLoaded.current(d.path);
      })
      .catch((e) => {
        if (stale) return;
        setDir(null);
        setError(errorMessage(e));
      })
      .finally(() => !stale && setLoading(false));
    return () => {
      stale = true;
    };
  }, [conn.id, namespace, pod, container, request, again]);

  const path = dir?.path ?? request.path;
  const entries = dir?.entries ?? [];
  return (
    <div className="overflow-hidden rounded-lg border border-input/90">
      <div className="flex h-8 items-center gap-1 border-b border-border/70 bg-muted/25 px-1.5">
        <Tip label={t("object.transfer.parentFolder")}>
          <Button variant="ghost" size="icon-sm" className="size-6" aria-label={t("object.transfer.parentFolder")} disabled={props.disabled || !path || path === "/"} onClick={() => props.onOpen(parent(path))}>
            <CornerLeftUpIcon />
          </Button>
        </Tip>
        <span className="min-w-0 flex-1 truncate font-mono text-xs text-muted-foreground" title={path}>
          {path}
        </span>
        <Tip label={t("common.reload")}>
          <Button variant="ghost" size="icon-sm" className="size-6" aria-label={t("common.reload")} disabled={props.disabled || loading} onClick={() => setAgain((n) => n + 1)}>
            {loading ? <LoaderCircleIcon className="animate-spin" /> : <RefreshCwIcon />}
          </Button>
        </Tip>
      </div>
      <div className="h-44 overflow-y-auto p-1" aria-busy={loading}>
        {error && (
          <div className="px-2 py-1.5 text-xs">
            <p className="selectable break-words text-destructive">{error}</p>
            <p className="mt-1 text-muted-foreground">{t("object.transfer.typeInstead")}</p>
          </div>
        )}
        {dir && entries.length === 0 && <p className="px-2 py-1.5 text-xs text-muted-foreground">{t("object.transfer.emptyFolder")}</p>}
        {entries.map((e) => {
          const full = join(path, e.name);
          const Icon = e.kind === "dir" ? FolderIcon : e.kind === "file" ? FileIcon : FileQuestionIcon;
          return (
            <button
              key={e.name}
              type="button"
              disabled={props.disabled || e.kind === "other"}
              title={e.name}
              aria-pressed={e.kind === "file" ? full === props.selected : undefined}
              onClick={() => (e.kind === "dir" ? props.onOpen(full) : props.onPick(full))}
              className={cn(
                "flex w-full items-center gap-2 rounded-md px-2 py-1 text-left text-xs transition-colors hover:bg-accent disabled:pointer-events-none disabled:opacity-50",
                full === props.selected && "bg-primary/12 text-primary hover:bg-primary/18",
              )}
            >
              <Icon className={cn("size-3.5 shrink-0", e.kind === "dir" ? "text-primary/80" : "text-muted-foreground")} />
              <span className="min-w-0 flex-1 truncate font-mono">{e.name}</span>
              {e.kind === "file" && e.size >= 0 && <span className="shrink-0 text-muted-foreground tabular-nums">{formatBytes(e.size)}</span>}
            </button>
          );
        })}
        {dir?.more && <p className="px-2 py-1.5 text-xs text-warning">{t("object.transfer.moreEntries", { count: entries.length })}</p>}
      </div>
    </div>
  );
}
