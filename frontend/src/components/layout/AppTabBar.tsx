// Workspace tabs rendered inline inside the unified top chrome.
import { useEffect, useRef } from "react";
import { CpuIcon, HeartPulseIcon, LayoutDashboardIcon, LayoutGridIcon, PackageIcon, PuzzleIcon, ServerIcon, XIcon } from "lucide-react";
import type { ConnectionView, Environment } from "@/api";
import { ContextMenu, ContextMenuContent, ContextMenuItem, ContextMenuSeparator, ContextMenuTrigger } from "@/components/ui/context-menu";
import { t, useT } from "@/i18n";
import type { Tab } from "@/types";
import { cn } from "@/utils";
import { connLabel } from "@/utils/connection";
import { ENV_COLORS, envOf, findEnv } from "@/utils/environment";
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
    case "gpu":
      return t("shell.tabs.gpu", { conn });
    case "health":
      return t("shell.tabs.health", { name: conn });
    case "environment":
      return t("shell.tabs.health", { name: tab.env });
    case "plugin":
      return t("shell.tabs.plugin", { title: tab.title, conn });
    case "helm":
      return t(tab.view === "charts" ? "shell.tabs.helmCharts" : "shell.tabs.helm", { conn });
  }
}

// onClose closes the given tabs; anchor is the tab the action came from.
export function AppTabBar(props: {
  tabs: Tab[];
  home?: string; // the entered cluster, whose tabs these are: its connection page stays when it is the only one
  activeId: string | null;
  connections: ConnectionView[];
  environments: Environment[];
  onActivate: (id: string) => void;
  onClose: (ids: string[], anchor?: string) => void;
}) {
  useT();
  const strip = useRef<HTMLDivElement>(null);
  // keep the active tab in view when it changes, and when the strip gets narrower
  useEffect(() => {
    const el = strip.current;
    if (!el) return;
    const reveal = () => el.querySelector("[role=tab][aria-selected=true]")?.scrollIntoView({ block: "nearest", inline: "nearest" });
    reveal();
    const ro = new ResizeObserver(reveal);
    ro.observe(el);
    return () => ro.disconnect();
  }, [props.activeId, props.tabs.length]);
  if (props.tabs.length === 0) {
    return (
      <div className="flex min-w-0 flex-1 items-center gap-1.5 px-1 text-xs font-medium text-muted-foreground">
        <LayoutGridIcon className="size-3.5 text-primary/80" />
        <span className="truncate">{t("shell.toolbar.workspace")}</span>
      </div>
    );
  }
  const fixed = !!props.home && props.tabs.length === 1 && props.tabs[0].kind === "connection";
  const ids = (keep: (tab: Tab, i: number) => boolean) => props.tabs.filter((tab, i) => keep(tab, i)).map((tab) => tab.id);
  return (
    <div ref={strip} className="flex min-w-0 flex-1 items-center gap-1 overflow-x-auto py-1">
      {props.tabs.map((tab, idx) => {
        const active = tab.id === props.activeId;
        const Icon =
          tab.kind === "connection"
            ? ServerIcon
            : tab.kind === "list"
              ? resourceIconOf(tab.resource)
              : tab.kind === "helm"
                ? PackageIcon
                : tab.kind === "gpu"
                  ? CpuIcon
                  : tab.kind === "health" || tab.kind === "environment"
                    ? HeartPulseIcon
                    : tab.kind === "plugin"
                      ? PuzzleIcon
                      : LayoutDashboardIcon;
        const conn = props.connections.find((c) => c.id === tab.connId);
        const envColor = conn && ENV_COLORS[findEnv(props.environments, envOf(conn))?.color ?? ""];
        const others = ids((x) => x.id !== tab.id);
        const right = ids((_, i) => i > idx);
        const sameConn = ids((x) => x.connId === tab.connId);
        return (
          <ContextMenu key={tab.id}>
            <ContextMenuTrigger asChild>
              <div
                role="tab"
                aria-selected={active}
                onClick={() => props.onActivate(tab.id)}
                onAuxClick={(e) => e.button === 1 && !fixed && props.onClose([tab.id])}
                className={cn(
                  "group relative flex h-7 max-w-[230px] min-w-[140px] cursor-default items-center gap-1.5 rounded-lg px-2.5 text-xs transition-all",
                  active
                    ? "bg-secondary/95 font-medium text-foreground shadow-2xs ring-1 ring-border/85"
                    : "text-muted-foreground hover:bg-accent/65 hover:text-foreground",
                )}
              >
                {conn?.production ? (
                  <span className="size-1.5 shrink-0 rounded-full bg-destructive" title={t("shell.sidebar.prod")} />
                ) : (
                  envColor && <span className={cn("size-1.5 shrink-0 rounded-full", envColor)} title={conn.env} />
                )}
                <Icon className={cn("size-3.5 shrink-0", active ? "text-primary" : "text-muted-foreground group-hover:text-foreground/80")} />
                <span className="min-w-0 flex-1 truncate" title={tabTitle(tab, props.connections)}>
                  {tabTitle(tab, props.connections)}
                </span>
                {!fixed && (
                  <button
                    className={cn(
                      "ml-0.5 shrink-0 rounded-md p-0.5 text-muted-foreground transition-opacity hover:bg-foreground/10 hover:text-foreground",
                      active ? "opacity-75" : "opacity-0 group-hover:opacity-75",
                    )}
                    onClick={(e) => {
                      e.stopPropagation();
                      props.onClose([tab.id]);
                    }}
                    aria-label={t("shell.tabs.closeTab")}
                  >
                    <XIcon className="size-3" />
                  </button>
                )}
              </div>
            </ContextMenuTrigger>
            <ContextMenuContent>
              <ContextMenuItem disabled={fixed} onSelect={() => props.onClose([tab.id])}>{t("common.close")}</ContextMenuItem>
              <ContextMenuItem disabled={others.length === 0} onSelect={() => props.onClose(others, tab.id)}>
                {t("shell.tabs.closeOthers")}
              </ContextMenuItem>
              <ContextMenuItem disabled={right.length === 0} onSelect={() => props.onClose(right, tab.id)}>
                {t("shell.tabs.closeRight")}
              </ContextMenuItem>
              {tab.kind !== "environment" && !props.home && (
                <ContextMenuItem onSelect={() => props.onClose(sameConn, tab.id)}>
                  {t("shell.tabs.closeOfConn", { name: conn ? connLabel(conn) : t("shell.tabs.thisConnection") })}
                </ContextMenuItem>
              )}
              <ContextMenuSeparator />
              <ContextMenuItem disabled={fixed} onSelect={() => props.onClose(ids(() => true))}>{t("shell.tabs.closeAll")}</ContextMenuItem>
            </ContextMenuContent>
          </ContextMenu>
        );
      })}
    </div>
  );
}
