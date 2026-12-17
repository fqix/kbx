// Tabs above the main area, like DBX's editor tab bar.
import { LayoutDashboardIcon, PackageIcon, ServerIcon, SquareTerminalIcon, TableIcon, XIcon } from "lucide-react";
import type { ConnectionView } from "@/api";
import type { Tab } from "@/types";
import { cn } from "@/utils";

export function tabTitle(t: Tab, conns: ConnectionView[]): string {
  const conn = conns.find((c) => c.id === t.connId)?.name ?? "?";
  switch (t.kind) {
    case "connection":
      return conn;
    case "list":
      return `${t.title} · ${conn}`;
    case "overview":
      return `Overview · ${conn}`;
    case "helm":
      return `Helm · ${conn}`;
    case "terminal":
      return `Terminal ${t.n} · ${conn}`;
  }
}

export function AppTabBar(props: { tabs: Tab[]; activeId: string | null; connections: ConnectionView[]; onActivate: (id: string) => void; onClose: (id: string) => void }) {
  if (props.tabs.length === 0) return null;
  return (
    <div className="flex h-9 shrink-0 items-end gap-px overflow-x-auto border-b bg-sidebar px-1">
      {props.tabs.map((t) => {
        const active = t.id === props.activeId;
        const Icon = t.kind === "connection" ? ServerIcon : t.kind === "list" ? TableIcon : t.kind === "helm" ? PackageIcon : t.kind === "terminal" ? SquareTerminalIcon : LayoutDashboardIcon;
        const prod = props.connections.find((c) => c.id === t.connId)?.production;
        return (
          <div
            key={t.id}
            onClick={() => props.onActivate(t.id)}
            onAuxClick={(e) => e.button === 1 && props.onClose(t.id)}
            className={cn(
              "group flex h-8 max-w-[240px] min-w-0 cursor-default items-center gap-1.5 rounded-t-md border border-b-0 px-2.5 text-xs",
              active ? "bg-background text-foreground" : "border-transparent text-muted-foreground hover:bg-sidebar-accent",
              prod && "border-t-2 border-t-destructive",
            )}
          >
            <Icon className="size-3.5 shrink-0" />
            <span className="truncate">{tabTitle(t, props.connections)}</span>
            <button
              className={cn("rounded-sm p-0.5 hover:bg-accent", active ? "opacity-70" : "opacity-0 group-hover:opacity-70")}
              onClick={(e) => {
                e.stopPropagation();
                props.onClose(t.id);
              }}
              aria-label="Close tab"
            >
              <XIcon className="size-3" />
            </button>
          </div>
        );
      })}
    </div>
  );
}
