// Tabs above the main area, like DBX's editor tab bar.
import { LayoutDashboardIcon, PackageIcon, ServerIcon, XIcon } from "lucide-react";
import type { ConnectionView } from "@/api";
import { ContextMenu, ContextMenuContent, ContextMenuItem, ContextMenuSeparator, ContextMenuTrigger } from "@/components/ui/context-menu";
import type { Tab } from "@/types";
import { cn } from "@/utils";
import { resourceIconOf } from "@/utils/resourceIcons";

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
      return `${t.view === "charts" ? "Helm Charts" : "Helm"} · ${conn}`;
  }
}

// onClose closes the given tabs; anchor is the tab the action came from.
export function AppTabBar(props: { tabs: Tab[]; activeId: string | null; connections: ConnectionView[]; onActivate: (id: string) => void; onClose: (ids: string[], anchor?: string) => void }) {
  if (props.tabs.length === 0) return null;
  const ids = (keep: (t: Tab, i: number) => boolean) => props.tabs.filter((t, i) => keep(t, i)).map((t) => t.id);
  return (
    <div className="flex h-9 shrink-0 items-end gap-px overflow-x-auto border-b bg-sidebar px-1">
      {props.tabs.map((t, idx) => {
        const active = t.id === props.activeId;
        const Icon = t.kind === "connection" ? ServerIcon : t.kind === "list" ? resourceIconOf(t.resource) : t.kind === "helm" ? PackageIcon : LayoutDashboardIcon;
        const conn = props.connections.find((c) => c.id === t.connId);
        const others = ids((x) => x.id !== t.id);
        const right = ids((_, i) => i > idx);
        const sameConn = ids((x) => x.connId === t.connId);
        return (
          <ContextMenu key={t.id}>
            <ContextMenuTrigger asChild>
              <div
                onClick={() => props.onActivate(t.id)}
                onAuxClick={(e) => e.button === 1 && props.onClose([t.id])}
                className={cn(
                  "group flex h-8 max-w-[240px] min-w-0 cursor-default items-center gap-1.5 rounded-t-md border border-b-0 px-2.5 text-xs",
                  active ? "bg-background text-foreground" : "border-transparent text-muted-foreground hover:bg-sidebar-accent",
                  conn?.production && "border-t-2 border-t-destructive",
                )}
              >
                <Icon className="size-3.5 shrink-0" />
                <span className="truncate">{tabTitle(t, props.connections)}</span>
                <button
                  className={cn("rounded-sm p-0.5 hover:bg-accent", active ? "opacity-70" : "opacity-0 group-hover:opacity-70")}
                  onClick={(e) => {
                    e.stopPropagation();
                    props.onClose([t.id]);
                  }}
                  aria-label="Close tab"
                >
                  <XIcon className="size-3" />
                </button>
              </div>
            </ContextMenuTrigger>
            <ContextMenuContent>
              <ContextMenuItem onSelect={() => props.onClose([t.id])}>Close</ContextMenuItem>
              <ContextMenuItem disabled={others.length === 0} onSelect={() => props.onClose(others, t.id)}>
                Close Others
              </ContextMenuItem>
              <ContextMenuItem disabled={right.length === 0} onSelect={() => props.onClose(right, t.id)}>
                Close Tabs to the Right
              </ContextMenuItem>
              <ContextMenuItem onSelect={() => props.onClose(sameConn, t.id)}>Close Tabs of {conn?.name ?? "This Connection"}</ContextMenuItem>
              <ContextMenuSeparator />
              <ContextMenuItem onSelect={() => props.onClose(ids(() => true))}>Close All</ContextMenuItem>
            </ContextMenuContent>
          </ContextMenu>
        );
      })}
    </div>
  );
}
