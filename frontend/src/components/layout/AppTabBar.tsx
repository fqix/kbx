// Tabs above the main area, like DBX's editor tab bar.
import { LayoutDashboardIcon, PackageIcon, ServerIcon, XIcon } from "lucide-react";
import type { ConnectionView } from "@/api";
import { ContextMenu, ContextMenuContent, ContextMenuItem, ContextMenuSeparator, ContextMenuTrigger } from "@/components/ui/context-menu";
import { t, useT } from "@/i18n";
import type { Tab } from "@/types";
import { cn } from "@/utils";
import { connLabel } from "@/utils/connection";
import { resourceIconOf } from "@/utils/resourceIcons";

export function tabTitle(tab: Tab, conns: ConnectionView[]): string {
  const found = conns.find((c) => c.id === tab.connId);
  const conn = found ? connLabel(found) : "?";
  switch (tab.kind) {
    case "connection":
      return conn;
    case "list":
      return `${tab.title} · ${conn}`;
    case "overview":
      return t("shell.tabs.overview", { conn });
    case "helm":
      return t(tab.view === "charts" ? "shell.tabs.helmCharts" : "shell.tabs.helm", { conn });
  }
}

// onClose closes the given tabs; anchor is the tab the action came from.
export function AppTabBar(props: { tabs: Tab[]; activeId: string | null; connections: ConnectionView[]; onActivate: (id: string) => void; onClose: (ids: string[], anchor?: string) => void }) {
  useT();
  if (props.tabs.length === 0) return null;
  const ids = (keep: (tab: Tab, i: number) => boolean) => props.tabs.filter((tab, i) => keep(tab, i)).map((tab) => tab.id);
  return (
    <div className="flex h-9 shrink-0 items-end gap-px overflow-x-auto border-b bg-sidebar px-1">
      {props.tabs.map((tab, idx) => {
        const active = tab.id === props.activeId;
        const Icon = tab.kind === "connection" ? ServerIcon : tab.kind === "list" ? resourceIconOf(tab.resource) : tab.kind === "helm" ? PackageIcon : LayoutDashboardIcon;
        const conn = props.connections.find((c) => c.id === tab.connId);
        const others = ids((x) => x.id !== tab.id);
        const right = ids((_, i) => i > idx);
        const sameConn = ids((x) => x.connId === tab.connId);
        return (
          <ContextMenu key={tab.id}>
            <ContextMenuTrigger asChild>
              <div
                onClick={() => props.onActivate(tab.id)}
                onAuxClick={(e) => e.button === 1 && props.onClose([tab.id])}
                className={cn(
                  "group flex h-8 max-w-[240px] min-w-0 cursor-default items-center gap-1.5 rounded-t-md border border-b-0 px-2.5 text-xs",
                  active ? "bg-background text-foreground" : "border-transparent text-muted-foreground hover:bg-sidebar-accent",
                  conn?.production && "border-t-2 border-t-destructive",
                )}
              >
                <Icon className="size-3.5 shrink-0" />
                <span className="truncate">{tabTitle(tab, props.connections)}</span>
                <button
                  className={cn("rounded-sm p-0.5 hover:bg-accent", active ? "opacity-70" : "opacity-0 group-hover:opacity-70")}
                  onClick={(e) => {
                    e.stopPropagation();
                    props.onClose([tab.id]);
                  }}
                  aria-label={t("shell.tabs.closeTab")}
                >
                  <XIcon className="size-3" />
                </button>
              </div>
            </ContextMenuTrigger>
            <ContextMenuContent>
              <ContextMenuItem onSelect={() => props.onClose([tab.id])}>{t("common.close")}</ContextMenuItem>
              <ContextMenuItem disabled={others.length === 0} onSelect={() => props.onClose(others, tab.id)}>
                {t("shell.tabs.closeOthers")}
              </ContextMenuItem>
              <ContextMenuItem disabled={right.length === 0} onSelect={() => props.onClose(right, tab.id)}>
                {t("shell.tabs.closeRight")}
              </ContextMenuItem>
              <ContextMenuItem onSelect={() => props.onClose(sameConn, tab.id)}>{t("shell.tabs.closeOfConn", { name: conn ? connLabel(conn) : t("shell.tabs.thisConnection") })}</ContextMenuItem>
              <ContextMenuSeparator />
              <ContextMenuItem onSelect={() => props.onClose(ids(() => true))}>{t("shell.tabs.closeAll")}</ContextMenuItem>
            </ContextMenuContent>
          </ContextMenu>
        );
      })}
    </div>
  );
}
