// The running port forwards, in the status bar: a count that opens a list
// with open, copy and stop.
import { useEffect, useState } from "react";
import { Browser } from "@wailsio/runtime";
import { ArrowRightLeftIcon, CopyIcon, ExternalLinkIcon, SquareIcon } from "lucide-react";
import { BrowseService, onForwards, type ConnectionView, type PortForwardView } from "@/api";
import { forwardURL } from "@/components/dialogs/PortForwardDialog";
import { DropdownMenu, DropdownMenuContent, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Tip } from "@/components/ui/tooltip";
import { useT } from "@/i18n";
import { connLabel } from "@/utils/connection";

export function PortForwards({ connections }: { connections: ConnectionView[] }) {
  const t = useT();
  const [list, setList] = useState<PortForwardView[]>([]);
  useEffect(() => {
    const load = () =>
      BrowseService.PortForwards()
        .then((l) => setList(l ?? []))
        .catch(() => {});
    void load();
    return onForwards(load);
  }, []);
  if (list.length === 0) return null;
  const connName = (id: string) => {
    const c = connections.find((c) => c.id === id);
    return c ? connLabel(c) : "?";
  };
  return (
    <DropdownMenu>
      <DropdownMenuTrigger asChild>
        <button className="flex items-center gap-1 rounded px-1.5 hover:bg-accent hover:text-foreground">
          <ArrowRightLeftIcon className="size-3" />
          {t("shell.portForwards.count", { count: list.length })}
          {list.some((f) => f.last_error) && <span className="text-warning">!</span>}
        </button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" side="top" className="w-[28rem] p-0 font-sans">
        <ul className="max-h-80 overflow-y-auto text-sm">
          {list.map((f) => (
            <li key={f.id} className="flex items-start gap-2 border-b px-3 py-2 last:border-b-0">
              <div className="min-w-0 flex-1">
                <div className="font-mono text-xs">
                  {f.address} → {f.kind.toLowerCase()}/{f.name}:{f.port}
                </div>
                <div className="text-xs text-muted-foreground">
                  {connName(f.conn_id)}, {f.namespace}
                  {f.connections > 0 && t("shell.portForwards.openConnections", { count: f.connections })}
                </div>
                {f.last_error && <div className="text-xs break-words text-warning">{f.last_error}</div>}
              </div>
              <Tip label={t("shell.portForwards.openInBrowser")}>
                <button className="rounded p-1 hover:bg-accent" onClick={() => void Browser.OpenURL(forwardURL(f))}>
                  <ExternalLinkIcon className="size-3.5" />
                </button>
              </Tip>
              <Tip label={t("shell.portForwards.copyAddress")}>
                <button className="rounded p-1 hover:bg-accent" onClick={() => void navigator.clipboard.writeText(f.address)}>
                  <CopyIcon className="size-3.5" />
                </button>
              </Tip>
              <Tip label={t("shell.portForwards.stop")}>
                <button className="rounded p-1 text-destructive hover:bg-accent" onClick={() => void BrowseService.StopPortForward(f.id)}>
                  <SquareIcon className="size-3.5" />
                </button>
              </Tip>
            </li>
          ))}
        </ul>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}
