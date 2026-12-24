// Left navigation rail in a Linear / Raycast layout: traffic-light-aware brand
// header, quick filter, environment-grouped cluster tree with active-view sync,
// and a compact bottom utility dock (MCP status, reload, theme, settings).
import { useMemo, useRef, useState, type PointerEvent as ReactPointerEvent, type ReactNode } from "react";
import { System } from "@wailsio/runtime";
import {
  ArrowDownIcon,
  ArrowUpIcon,
  BotIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  ChevronsDownUpIcon,
  FileDownIcon,
  FolderInputIcon,
  FolderPlusIcon,
  HeartPulseIcon,
  LoaderCircleIcon,
  MoonIcon,
  PanelLeftCloseIcon,
  PencilIcon,
  PlugIcon,
  PlugZapIcon,
  PlusIcon,
  PuzzleIcon,
  RefreshCwIcon,
  SearchIcon,
  SettingsIcon,
  SquareTerminalIcon,
  SunIcon,
  Trash2Icon,
  UnplugIcon,
  XIcon,
} from "lucide-react";
import type { ConnectionView, Environment, PluginPage, ResourceType } from "@/api";
import { ModeIcon, StatusDot } from "@/components/common";
import { Logo } from "@/components/common/Logo";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import {
  ContextMenu,
  ContextMenuContent,
  ContextMenuItem,
  ContextMenuSeparator,
  ContextMenuSub,
  ContextMenuSubContent,
  ContextMenuSubTrigger,
  ContextMenuTrigger,
} from "@/components/ui/context-menu";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Tip } from "@/components/ui/tooltip";
import { useDrag, type Dragging } from "@/hooks/drag";
import { useT, type MessageKey } from "@/i18n";
import type { ConnStatus, Tab } from "@/types";
import { cn, groupBy } from "@/utils";
import { connLabel } from "@/utils/connection";
import { DEFAULT_ENV, envDot, envOf, findEnv, reorder } from "@/utils/environment";
import { inMenu, MENU_TYPES, SIDEBAR_MENU, typeKey, type MenuLeaf } from "@/utils/sidebarMenu";

const isMac = System.IsMac();
const WIDTH_KEY = "theseus.sidebar.width";
const MIN_WIDTH = 216;
const MAX_WIDTH = 380;

// translated headers of the sidebar menu, by their label in SIDEBAR_MENU;
// other labels are resource type names and stay as they are
const MENU_LABELS: Record<string, MessageKey> = {
  Cluster: "shell.menu.cluster",
  Workloads: "shell.menu.workloads",
  Overview: "shell.menu.overview",
  Config: "shell.menu.config",
  Network: "shell.menu.network",
  Storage: "shell.menu.storage",
  "Dynamic Resources": "shell.menu.dynamicResources",
  Charts: "shell.menu.charts",
  Releases: "shell.menu.releases",
  Health: "shell.menu.health",
  "Access Control": "shell.menu.accessControl",
  "Admission Policies": "shell.menu.admissionPolicies",
  "Custom Resources": "shell.menu.customResources",
  Definitions: "shell.menu.definitions",
};

/** What can be dragged in the tree: a connection to another environment, or an environment to another place. */
type DragItem = { conn: ConnectionView } | { env: string };

/** The environment group under a dragged item, and whether the pointer is in its lower half. */
function dropTarget(d: Dragging<DragItem>): { env: string; after: boolean } | null {
  const group = document.elementFromPoint(d.x, d.y)?.closest<HTMLElement>("[data-env]");
  if (!group) return null;
  const env = group.dataset.env!;
  if (env === ("conn" in d.item ? envOf(d.item.conn) : d.item.env)) return null; // where it already is
  const r = group.getBoundingClientRect();
  return { env, after: d.y > r.top + r.height / 2 };
}

/** Resource types of a connection as loaded for the tree. */
export interface TypesState {
  loading: boolean;
  error?: string;
  items?: ResourceType[];
}

export function AppSidebar(props: {
  open: boolean; // hidden rather than unmounted when false, to keep the tree as it is
  connections: ConnectionView[];
  environments: Environment[]; // all of them, in order
  activeTab: Tab | null;
  dark: boolean;
  onToggleTheme: () => void;
  onMCP: () => void;
  onSettings: () => void;
  onNewConnection: (env?: string) => void;
  onNewEnvironment: () => void;
  onEditEnvironment: (env: Environment) => void;
  onDeleteEnvironment: (env: string) => void;
  onOrderEnvironments: (names: string[]) => void;
  onMoveConnection: (c: ConnectionView, env: string) => void;
  statuses: Record<string, ConnStatus>;
  selectedId: string | null;
  onSelect: (id: string) => void;
  onTest: (c: ConnectionView) => void;
  onEdit: (c: ConnectionView) => void;
  onDelete: (c: ConnectionView) => void;
  onImport: () => void;
  onRefresh: () => void;
  onCollapse: () => void;
  types: Record<string, TypesState>;
  connected: Set<string>; // IDs of the connections in use
  onExpand: (c: ConnectionView) => void;
  onDisconnect: (c: ConnectionView) => void;
  onOpenResource: (c: ConnectionView, rt: ResourceType) => void;
  onOpenOverview: (c: ConnectionView) => void;
  onOpenHealth: (c: ConnectionView) => void;
  onOpenEnvironmentHealth: (env: string) => void;
  pluginPages: PluginPage[];
  onOpenPluginPage: (c: ConnectionView, p: PluginPage) => void;
  onOpenHelm: (c: ConnectionView, view: "releases" | "charts") => void;
  onOpenTerminal: (c: ConnectionView) => void;
}) {
  const t = useT();
  const [width, setWidth] = useState(() => Number(localStorage.getItem(WIDTH_KEY)) || 252);
  const aside = useRef<HTMLElement>(null);
  const [query, setQuery] = useState("");
  const [collapsed, setCollapsed] = useState<Set<string>>(new Set());
  const [expanded, setExpanded] = useState<Set<string>>(new Set()); // connection IDs
  const [openCats, setOpenCats] = useState<Set<string>>(new Set()); // connID/category
  const [showDenied, setShowDenied] = useState<Set<string>>(new Set()); // connIDs showing types they may not list

  const startResize = (e: ReactPointerEvent) => {
    e.preventDefault();
    const left = aside.current?.getBoundingClientRect().left ?? 0;
    let last = width;
    const move = (ev: PointerEvent) => {
      last = Math.round(Math.min(Math.max(ev.clientX - left, MIN_WIDTH), MAX_WIDTH));
      setWidth(last);
    };
    const up = () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
      localStorage.setItem(WIDTH_KEY, String(last));
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
  };

  // without types (disconnected, or its settings changed) there is nothing to show
  const isOpen = (c: ConnectionView) => expanded.has(c.id) && !!props.types[c.id];
  const toggleConn = (c: ConnectionView) => {
    const open = !isOpen(c);
    setExpanded((s) => {
      const n = new Set(s);
      if (open) n.add(c.id);
      else n.delete(c.id);
      return n;
    });
    if (open) {
      if (!props.types[c.id]?.items) props.onExpand(c);
      setOpenCats((s) => new Set(s).add(`${c.id}/Workloads`));
    }
  };
  const toggleCat = (key: string) =>
    setOpenCats((s) => {
      const n = new Set(s);
      if (n.has(key)) n.delete(key);
      else n.add(key);
      return n;
    });

  const groups = useMemo(() => {
    const q = query.trim().toLowerCase();
    const items = props.connections.filter(
      (c) => !q || [c.name, c.alias, c.env, c.note, c.ssh?.host, c.cluster?.server].some((s) => s?.toLowerCase().includes(q)),
    );
    const used = new Map(groupBy(items, envOf));
    const names = new Set([...props.environments.map((e) => e.name), ...used.keys()]); // a connection may be loaded before its environment
    return [...names].filter((n) => used.has(n) || (!q && n !== DEFAULT_ENV)).map((n): [string, ConnectionView[]] => [n, used.get(n) ?? []]);
  }, [props.connections, props.environments, query]);

  const envNames = props.environments.map((e) => e.name);
  const moveEnv = (env: string, target: string, after: boolean) => props.onOrderEnvironments(reorder(envNames, env, target, after));
  const { dragging, start: startDrag } = useDrag<DragItem>((d) => {
    const to = dropTarget(d);
    if (!to) return;
    if ("conn" in d.item) props.onMoveConnection(d.item.conn, to.env);
    else moveEnv(d.item.env, to.env, to.after);
  });
  const over = dragging && dropTarget(dragging);

  const toggle = (env: string) =>
    setCollapsed((s) => {
      const n = new Set(s);
      if (n.has(env)) n.delete(env);
      else n.add(env);
      return n;
    });

  const exposedCount = useMemo(() => props.connections.filter((c) => c.exposed_to_mcp).length, [props.connections]);

  return (
    <aside
      ref={aside}
      data-closes-drawer
      style={{ width }}
      className={cn("relative flex h-full shrink-0 flex-col bg-sidebar text-sidebar-foreground select-none", !props.open && "hidden")}
    >
      <div
        data-keeps-drawer
        className="absolute inset-y-2 -right-1 z-20 w-1.5 cursor-col-resize rounded-full transition-colors hover:bg-primary/35"
        onPointerDown={startResize}
      />

      {/* Top sidebar chrome: leaves clean breathing room for macOS traffic lights */}
      <div
        className={cn(
          "drag-region flex shrink-0 items-center gap-1 pr-2.5",
          isMac ? "h-[46px] pt-0.5 pl-[92px]" : "h-[46px] pl-3",
        )}
      >
        {!isMac && (
          <div className="flex min-w-0 items-center gap-2">
            <span className="flex size-5 shrink-0 items-center justify-center rounded-md bg-primary/14 text-primary ring-1 ring-primary/25">
              <Logo className="size-3.5" />
            </span>
            <span className="truncate text-[13px] font-semibold tracking-tight">Theseus</span>
          </div>
        )}
        <div className="flex-1" />
        <Tip label={t("shell.sidebar.hide")}>
          <Button variant="ghost" size="icon-sm" className="text-muted-foreground hover:text-foreground" aria-label={t("shell.sidebar.hide")} onClick={props.onCollapse}>
            <PanelLeftCloseIcon />
          </Button>
        </Tip>
      </div>

      {/* New connection, at the top like a new chat */}
      <div className="px-2.5 pb-1.5">
        <DropdownMenu>
          <DropdownMenuTrigger asChild>
            <button className="flex h-8 w-full items-center gap-2 rounded-lg px-2 text-[13px] font-medium text-sidebar-foreground transition-colors hover:bg-sidebar-accent">
              <span className="flex size-5 items-center justify-center rounded-full bg-primary/14 text-primary">
                <PlusIcon className="size-3.5" />
              </span>
              {t("shell.toolbar.newConnection")}
            </button>
          </DropdownMenuTrigger>
          <DropdownMenuContent align="start">
            <DropdownMenuItem onSelect={() => props.onNewConnection()}>
              <PlusIcon /> {t("shell.toolbar.newConnection")}
            </DropdownMenuItem>
            <DropdownMenuItem onSelect={props.onImport}>
              <FileDownIcon /> {t("shell.toolbar.importKubeconfig")}
            </DropdownMenuItem>
            <DropdownMenuSeparator />
            <DropdownMenuItem onSelect={props.onNewEnvironment}>
              <FolderPlusIcon /> {t("shell.environment.create")}
            </DropdownMenuItem>
          </DropdownMenuContent>
        </DropdownMenu>
      </div>

      {/* Filter & collapse-all bar */}
      <div className="flex items-center gap-1 px-2.5 pb-2">
        <div className="flex h-7.5 flex-1 items-center gap-1.5 rounded-lg border border-sidebar-border/90 bg-background/65 px-2 transition-all focus-within:border-primary/50 focus-within:bg-background focus-within:ring-2 focus-within:ring-primary/15">
          <SearchIcon className="size-3.5 shrink-0 text-muted-foreground" />
          <input
            spellCheck={false}
            autoCorrect="off"
            autoCapitalize="off"
            value={query}
            onChange={(e) => setQuery(e.target.value)}
            placeholder={t("common.search")}
            className="h-full min-w-0 flex-1 bg-transparent text-xs outline-none placeholder:text-muted-foreground/80"
          />
          {query && (
            <button
              type="button"
              aria-label={t("resource.list.clear")}
              onClick={() => setQuery("")}
              className="rounded p-0.5 text-muted-foreground hover:bg-sidebar-accent hover:text-foreground"
            >
              <XIcon className="size-3" />
            </button>
          )}
        </div>
        <Tip label={t("shell.sidebar.collapseAll")}>
          <Button
            variant="ghost"
            size="icon-sm"
            className="text-muted-foreground hover:text-foreground"
            aria-label={t("shell.sidebar.collapseAll")}
            onClick={() => {
              setCollapsed(new Set(groups.map(([g]) => g)));
              setExpanded(new Set());
            }}
          >
            <ChevronsDownUpIcon className="size-3.5" />
          </Button>
        </Tip>
      </div>

      {/* Environment & connection tree */}
      <ContextMenu>
        <ContextMenuTrigger asChild>
          <nav className="min-h-0 flex-1 space-y-1.5 overflow-y-auto px-2 pb-2">
            {groups.length === 0 && (
              <p className="px-3 py-8 text-center text-xs text-muted-foreground">
                {query ? t("shell.sidebar.noMatches") : t("shell.sidebar.noConnections")}
              </p>
            )}
            {groups.map(([env, items], i) => {
              const open = !collapsed.has(env);
              const settings = findEnv(props.environments, env);
              const above = groups[i - 1]?.[0];
              const below = groups[i + 1]?.[0];
              const target = over?.env === env ? over : null;
              return (
                <div
                  key={env}
                  data-env={env}
                  className={cn(
                    "relative space-y-0.5 rounded-lg",
                    target && dragging && "conn" in dragging.item && "bg-primary/8 ring-1 ring-primary/45",
                    dragging && "env" in dragging.item && dragging.item.env === env && "opacity-50",
                  )}
                >
                  {target && dragging && "env" in dragging.item && (
                    <div className={cn("pointer-events-none absolute inset-x-1 h-0.5 rounded-full bg-primary", target.after ? "-bottom-1" : "-top-1")} />
                  )}
                  <ContextMenu>
                    <ContextMenuTrigger asChild>
                      <div
                        onPointerDown={(e) => startDrag(e, { env })}
                        className="group flex h-6.5 items-center gap-1 rounded-md px-1.5 text-muted-foreground/90 transition-colors hover:bg-sidebar-accent/60 hover:text-foreground"
                      >
                        <button type="button" className="flex min-w-0 flex-1 items-center gap-1.5 text-left" onClick={() => toggle(env)}>
                          {open ? <ChevronDownIcon className="size-3 shrink-0 opacity-70" /> : <ChevronRightIcon className="size-3 shrink-0 opacity-70" />}
                          <span
                            className={cn(
                              "size-1.5 shrink-0 rounded-full",
                              envDot(settings, env),
                            )}
                          />
                          <span className="truncate text-[11px] font-semibold tracking-wide uppercase">{env}</span>
                          <span className="ml-0.5 text-[10px] font-normal text-muted-foreground/70 tabular-nums">{items.length}</span>
                          {settings?.production && (
                            <Badge variant="destructive" className="px-1 py-0 text-[10px] leading-4">
                              {t("shell.sidebar.prod")}
                            </Badge>
                          )}
                        </button>
                        {items.length > 0 && (
                          <button
                            type="button"
                            title={t("shell.environment.health")}
                            onClick={() => props.onOpenEnvironmentHealth(env)}
                            className="rounded p-0.5 opacity-0 transition-opacity group-hover:opacity-100 hover:bg-sidebar-accent"
                          >
                            <HeartPulseIcon className="size-3" />
                          </button>
                        )}
                        <button
                          type="button"
                          title={t("shell.environment.newConnection")}
                          onClick={() => props.onNewConnection(env === DEFAULT_ENV ? "" : env)}
                          className="rounded p-0.5 opacity-0 transition-opacity group-hover:opacity-100 hover:bg-sidebar-accent"
                        >
                          <PlusIcon className="size-3" />
                        </button>
                      </div>
                    </ContextMenuTrigger>
                    <ContextMenuContent>
                      <ContextMenuItem onSelect={() => props.onNewConnection(env === DEFAULT_ENV ? "" : env)}>
                        <PlusIcon /> {t("shell.environment.newConnection")}
                      </ContextMenuItem>
                      <ContextMenuItem disabled={items.length === 0} onSelect={() => props.onOpenEnvironmentHealth(env)}>
                        <HeartPulseIcon /> {t("shell.environment.health")}
                      </ContextMenuItem>
                      {settings && env !== DEFAULT_ENV && (
                        <ContextMenuItem onSelect={() => props.onEditEnvironment(settings)}>
                          <PencilIcon /> {t("shell.environment.edit")}
                        </ContextMenuItem>
                      )}
                      <ContextMenuItem disabled={!above} onSelect={() => moveEnv(env, above, false)}>
                        <ArrowUpIcon /> {t("shell.environment.moveUp")}
                      </ContextMenuItem>
                      <ContextMenuItem disabled={!below} onSelect={() => moveEnv(env, below, true)}>
                        <ArrowDownIcon /> {t("shell.environment.moveDown")}
                      </ContextMenuItem>
                      {env !== DEFAULT_ENV && (
                        <>
                          <ContextMenuSeparator />
                          <ContextMenuItem
                            variant="destructive"
                            disabled={props.connections.some((c) => c.env === env)}
                            title={t("shell.environment.deleteTip")}
                            onSelect={() => props.onDeleteEnvironment(env)}
                          >
                            <Trash2Icon /> {t("shell.environment.delete")}
                          </ContextMenuItem>
                        </>
                      )}
                    </ContextMenuContent>
                  </ContextMenu>

                  {open &&
                    items.map((c) => {
                      const connOpen = isOpen(c);
                      const ts = props.types[c.id];
                      const isSelected = props.selectedId === c.id;
                      const isConnPageActive = props.activeTab?.kind === "connection" && props.activeTab.connId === c.id;
                      return (
                        <div key={c.id} className="space-y-0.5">
                          <ContextMenu>
                            <ContextMenuTrigger asChild>
                              <div
                                className={cn(
                                  "group flex h-7.5 cursor-default items-center gap-1.5 rounded-lg pr-2 pl-2 text-[13px] transition-all",
                                  isConnPageActive
                                    ? "bg-primary/12 font-medium text-foreground shadow-[inset_0_0_0_1px_color-mix(in_oklab,var(--primary)_22%,transparent)]"
                                    : isSelected
                                      ? "bg-sidebar-accent/85 font-medium text-foreground"
                                      : "text-sidebar-foreground/90 hover:bg-sidebar-accent/65 hover:text-foreground",
                                )}
                                onPointerDown={(e) => startDrag(e, { conn: c })}
                                onClick={() => props.onSelect(c.id)}
                                onDoubleClick={() => toggleConn(c)}
                              >
                                <button
                                  type="button"
                                  className="rounded-md p-0.5 text-muted-foreground transition-colors hover:bg-foreground/10 hover:text-foreground"
                                  onClick={(e) => {
                                    e.stopPropagation();
                                    toggleConn(c);
                                  }}
                                  aria-label={connOpen ? t("shell.sidebar.collapse") : t("shell.sidebar.expand")}
                                >
                                  {connOpen ? <ChevronDownIcon className="size-3.5" /> : <ChevronRightIcon className="size-3.5" />}
                                </button>
                                <ModeIcon mode={c.mode} className={cn("size-3.5 shrink-0", isSelected && "text-primary")} />
                                <span className="truncate" title={c.alias ? `${c.alias} (${c.name})` : c.name}>
                                  {connLabel(c)}
                                </span>
                                {c.production && (
                                  <Badge variant="destructive" className="px-1 py-0 text-[10px] leading-4">
                                    {t("shell.sidebar.prod")}
                                  </Badge>
                                )}
                                <div className="flex-1" />
                                <StatusDot status={props.statuses[c.id]?.state} />
                              </div>
                            </ContextMenuTrigger>
                            <ContextMenuContent>
                              {props.connected.has(c.id) ? (
                                <ContextMenuItem title={t("shell.sidebar.disconnectTip")} onSelect={() => props.onDisconnect(c)}>
                                  <UnplugIcon /> {t("shell.sidebar.disconnect")}
                                </ContextMenuItem>
                              ) : (
                                <ContextMenuItem onSelect={() => toggleConn(c)}>
                                  <PlugIcon /> {t("shell.sidebar.connect")}
                                </ContextMenuItem>
                              )}
                              <ContextMenuItem onSelect={() => props.onTest(c)}>
                                <PlugZapIcon /> {t("shell.sidebar.testConnection")}
                              </ContextMenuItem>
                              <ContextMenuItem onSelect={() => props.onOpenTerminal(c)}>
                                <SquareTerminalIcon /> {t("shell.sidebar.openTerminal")}
                              </ContextMenuItem>
                              <ContextMenuItem onSelect={() => props.onEdit(c)}>
                                <PencilIcon /> {t("common.edit")}
                              </ContextMenuItem>
                              {envNames.length > 1 && (
                                <ContextMenuSub>
                                  <ContextMenuSubTrigger>
                                    <FolderInputIcon /> {t("shell.environment.moveTo")}
                                  </ContextMenuSubTrigger>
                                  <ContextMenuSubContent>
                                    {envNames
                                      .filter((e) => e !== env)
                                      .map((e) => (
                                        <ContextMenuItem key={e} onSelect={() => props.onMoveConnection(c, e)}>
                                          {e}
                                        </ContextMenuItem>
                                      ))}
                                  </ContextMenuSubContent>
                                </ContextMenuSub>
                              )}
                              <ContextMenuItem onSelect={() => props.onExpand(c)}>
                                <RefreshCwIcon /> {t("shell.sidebar.reloadTypes")}
                              </ContextMenuItem>
                              <ContextMenuSeparator />
                              <ContextMenuItem variant="destructive" onSelect={() => props.onDelete(c)}>
                                <Trash2Icon /> {t("common.delete")}
                              </ContextMenuItem>
                            </ContextMenuContent>
                          </ContextMenu>

                          {connOpen && (
                            <div className="ml-4 border-l border-sidebar-border/80 pl-1.5" onContextMenu={(e) => e.preventDefault()}>
                              {ts?.loading && (
                                <div className="flex h-7 items-center gap-1.5 pl-2 text-xs text-muted-foreground">
                                  <LoaderCircleIcon className="size-3 animate-spin text-primary" /> {t("shell.sidebar.connecting")}
                                </div>
                              )}
                              {ts?.error && (
                                <div className="px-2 py-1 text-xs break-words text-destructive" title={ts.error}>
                                  {ts.error.length > 160 ? ts.error.slice(0, 160) + "…" : ts.error}
                                </div>
                              )}
                              {ts?.items && (
                                <ConnectionMenu
                                  connId={c.id}
                                  activeTab={props.activeTab}
                                  items={ts.items.filter((rt) => rt.allowed || showDenied.has(c.id))}
                                  isOpen={(k) => openCats.has(`${c.id}/${k}`)}
                                  onToggle={(k) => toggleCat(`${c.id}/${k}`)}
                                  onOpenResource={(rt) => props.onOpenResource(c, rt)}
                                  onOpenOverview={() => props.onOpenOverview(c)}
                                  onOpenHealth={() => props.onOpenHealth(c)}
                                  pluginPages={props.pluginPages}
                                  onOpenPluginPage={(p) => props.onOpenPluginPage(c, p)}
                                  onOpenHelm={(view) => props.onOpenHelm(c, view)}
                                />
                              )}
                              {ts?.items && ts.items.some((rt) => !rt.allowed && inMenu(rt)) && (
                                <button
                                  type="button"
                                  className="flex h-6 w-full items-center pl-2 text-left text-[11px] text-muted-foreground hover:text-foreground"
                                  title={t("shell.sidebar.deniedTitle")}
                                  onClick={() =>
                                    setShowDenied((s) => {
                                      const n = new Set(s);
                                      if (n.has(c.id)) n.delete(c.id);
                                      else n.add(c.id);
                                      return n;
                                    })
                                  }
                                >
                                  {t(showDenied.has(c.id) ? "shell.sidebar.hideDenied" : "shell.sidebar.showDenied", {
                                    count: ts.items.filter((rt) => !rt.allowed && inMenu(rt)).length,
                                  })}
                                </button>
                              )}
                            </div>
                          )}
                        </div>
                      );
                    })}
                </div>
              );
            })}
          </nav>
        </ContextMenuTrigger>
        <ContextMenuContent>
          <ContextMenuItem onSelect={props.onNewEnvironment}>
            <FolderPlusIcon /> {t("shell.environment.create")}
          </ContextMenuItem>
        </ContextMenuContent>
      </ContextMenu>

      {dragging && (
        <div
          className="pointer-events-none fixed z-50 max-w-48 truncate rounded-md border bg-popover px-2 py-1 text-xs text-popover-foreground shadow-lg"
          style={{ left: dragging.x + 12, top: dragging.y + 8 }}
        >
          {"conn" in dragging.item ? connLabel(dragging.item.conn) : dragging.item.env}
        </div>
      )}

      {/* Bottom utility dock */}
      <div className="flex shrink-0 items-center gap-1 border-t border-sidebar-border/75 px-2.5 py-1.5">
        <button
          type="button"
          onClick={props.onMCP}
          className="flex h-7 min-w-0 items-center gap-1.5 rounded-lg px-2 text-xs text-muted-foreground transition-colors hover:bg-sidebar-accent hover:text-foreground"
        >
          <BotIcon className="size-3.5 shrink-0 text-primary/85" />
          <span className="truncate font-medium">
            {exposedCount > 0 ? t("shell.sidebar.mcpExposed", { count: exposedCount }) : t("shell.sidebar.mcpOff")}
          </span>
          {exposedCount > 0 && (
            <span className="size-1.5 shrink-0 rounded-full bg-success shadow-[0_0_5px_var(--success)]" />
          )}
        </button>
        <div className="flex-1" />
        <Tip label={t("common.reload")}>
          <Button variant="ghost" size="icon-sm" className="text-muted-foreground hover:text-foreground" aria-label={t("common.reload")} onClick={props.onRefresh}>
            <RefreshCwIcon className="size-3.5" />
          </Button>
        </Tip>
        <Tip label={props.dark ? t("shell.toolbar.lightTheme") : t("shell.toolbar.darkTheme")}>
          <Button variant="ghost" size="icon-sm" className="text-muted-foreground hover:text-foreground" aria-label={props.dark ? t("shell.toolbar.lightTheme") : t("shell.toolbar.darkTheme")} onClick={props.onToggleTheme}>
            {props.dark ? <SunIcon className="size-3.5" /> : <MoonIcon className="size-3.5" />}
          </Button>
        </Tip>
        <Tip label={t("common.settings")}>
          <Button variant="ghost" size="icon-sm" className="text-muted-foreground hover:text-foreground" aria-label={t("common.settings")} onClick={props.onSettings}>
            <SettingsIcon className="size-3.5" />
          </Button>
        </Tip>
      </div>
    </aside>
  );
}

const rowBase = "flex h-7 w-full items-center gap-2 rounded-md px-2 text-left text-[12.5px] transition-colors";

/** The Lens-style menu of one connection; types it may not list are already filtered out of items. */
function ConnectionMenu(props: {
  connId: string;
  activeTab: Tab | null;
  items: ResourceType[];
  isOpen: (key: string) => boolean;
  onToggle: (key: string) => void;
  onOpenResource: (rt: ResourceType) => void;
  onOpenOverview: () => void;
  onOpenHealth: () => void;
  pluginPages: PluginPage[];
  onOpenPluginPage: (p: PluginPage) => void;
  onOpenHelm: (view: "releases" | "charts") => void;
}) {
  const t = useT();
  const label = (l: string) => (MENU_LABELS[l] ? t(MENU_LABELS[l]) : l);
  const byKey = new Map(props.items.map((rt) => [typeKey(rt), rt]));
  // custom resources the fixed entries do not use, by API group
  const crdGroups = groupBy(
    props.items.filter((rt) => rt.category === "Custom Resources" && !MENU_TYPES.has(typeKey(rt))),
    (rt) => rt.group,
  );
  // the leaf's click handler, or null when the connection does not have that
  // type (or the user may not list it, unless those are shown)
  const action = (l: MenuLeaf): (() => void) | null => {
    if ("page" in l) {
      if (l.page === "overview") return props.onOpenOverview;
      if (l.page === "health") return props.onOpenHealth;
      // Helm's release records are Secrets: without them there is only an error to show
      if (l.view === "releases" && !byKey.has("secrets")) return null;
      return () => props.onOpenHelm(l.view);
    }
    const rt = byKey.get(l.type);
    return rt ? () => props.onOpenResource(rt) : null;
  };
  const isLeafActive = (l: MenuLeaf): boolean => {
    const tab = props.activeTab;
    if (!tab || tab.connId !== props.connId) return false;
    if ("page" in l) {
      // two entries open the overview page; only the top-level one (with an icon) is marked
      if (l.page === "overview") return tab.kind === "overview" && "icon" in l;
      if (l.page === "health") return tab.kind === "health";
      return tab.kind === "helm" && (tab.view ?? "releases") === l.view;
    }
    const rt = byKey.get(l.type);
    return !!rt && tab.kind === "list" && tab.resource === rt.resource;
  };
  const isRtActive = (rt: ResourceType): boolean =>
    !!props.activeTab && props.activeTab.connId === props.connId && props.activeTab.kind === "list" && props.activeTab.resource === rt.resource;

  const titleOf = (l: MenuLeaf) => {
    const rt = "type" in l ? byKey.get(l.type) : undefined;
    return rt && `${rt.kind}${rt.group ? ` (${rt.group}/${rt.version})` : ` (${rt.version})`}`;
  };
  const group = (key: string, header: ReactNode, children: ReactNode, depth: number) => {
    const open = props.isOpen(key);
    return (
      <div key={key} className="space-y-0.5">
        <button
          type="button"
          className={cn(rowBase, "text-sidebar-foreground/85 hover:bg-sidebar-accent/65 hover:text-foreground", depth > 0 && "pl-6")}
          onClick={() => props.onToggle(key)}
        >
          {header}
          {open ? (
            <ChevronDownIcon className="ml-auto size-3.5 text-muted-foreground/70" />
          ) : (
            <ChevronRightIcon className="ml-auto size-3.5 text-muted-foreground/70" />
          )}
        </button>
        {open && children}
      </div>
    );
  };
  const leaf = (key: string, text: string, run: () => void, indent: string, active: boolean, title?: string) => (
    <button
      key={key}
      type="button"
      className={cn(
        rowBase,
        indent,
        active
          ? "bg-primary/12 font-medium text-primary"
          : "text-muted-foreground hover:bg-sidebar-accent/65 hover:text-foreground",
      )}
      onClick={run}
      title={title}
    >
      <span className="truncate">{text}</span>
    </button>
  );

  return (
    <div className="space-y-0.5 py-0.5">
      {SIDEBAR_MENU.map((m) => {
        const Icon = m.icon;
        if (!("items" in m)) {
          const run = action(m);
          const active = isLeafActive(m);
          return (
            run && (
              <button
                key={m.label}
                type="button"
                className={cn(
                  rowBase,
                  active
                    ? "bg-primary/12 font-medium text-primary"
                    : "text-sidebar-foreground/85 hover:bg-sidebar-accent/65 hover:text-foreground",
                )}
                onClick={run}
                title={titleOf(m)}
              >
                <Icon className={cn("size-3.5 shrink-0", active ? "text-primary" : "text-muted-foreground")} />
                <span className="truncate">{label(m.label)}</span>
              </button>
            )
          );
        }
        const header = (
          <>
            <Icon className="size-3.5 shrink-0 text-muted-foreground" />
            <span className="truncate">{label(m.label)}</span>
          </>
        );
        const leaves = m.items.flatMap((l) => {
          if ("items" in l) {
            // a subgroup, hidden when the connection has none of its types
            const sub = l.items.flatMap((s) => {
              const run = action(s);
              return run ? [leaf(s.label, label(s.label), run, "pl-9", isLeafActive(s), titleOf(s))] : [];
            });
            return sub.length > 0 ? [group(`${m.label}/${l.label}`, <span className="truncate">{label(l.label)}</span>, sub, 1)] : [];
          }
          const run = action(l);
          return run ? [leaf(l.label, label(l.label), run, "pl-7", isLeafActive(l), titleOf(l))] : [];
        });
        const crds = m.crds
          ? crdGroups.map(([g, rts]) =>
              group(
                `crd/${g}`,
                <span className="truncate text-xs">{g}</span>,
                rts.map((rt) =>
                  leaf(rt.resource, rt.kind, () => props.onOpenResource(rt), "pl-9", isRtActive(rt), `${rt.kind} (${rt.group}/${rt.version})`),
                ),
                1,
              ),
            )
          : [];
        if (leaves.length === 0 && crds.length === 0) return null;
        return group(m.label, header, [...leaves, ...crds], 0);
      })}
      {/* pages of plugins, for what this connection has */}
      {props.pluginPages
        .filter((p) => props.items.some((rt) => rt.name === p.resource && rt.group === p.group))
        .map((p) => {
          const tab = props.activeTab;
          const active = tab?.kind === "plugin" && tab.connId === props.connId && tab.plugin === p.plugin && tab.page === p.id;
          return (
            <button
              key={`plugin/${p.plugin}/${p.id}`}
              type="button"
              className={cn(rowBase, active ? "bg-primary/12 font-medium text-primary" : "text-sidebar-foreground/85 hover:bg-sidebar-accent/65 hover:text-foreground")}
              onClick={() => props.onOpenPluginPage(p)}
              title={t("shell.pluginPage.from", { name: p.plugin })}
            >
              <PuzzleIcon className={cn("size-3.5 shrink-0", active ? "text-primary" : "text-muted-foreground")} />
              <span className="truncate">{p.title}</span>
            </button>
          );
        })}
    </div>
  );
}
