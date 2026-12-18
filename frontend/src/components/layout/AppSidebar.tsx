// Left sidebar: search and the connection tree grouped by environment (DBX
// layout); each connection opens into a Lens-style resource menu.
import { useMemo, useState, type ReactNode } from "react";
import {
  ArrowDownUpIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  ChevronsDownUpIcon,
  ChevronsLeftIcon,
  ChevronUpIcon,
  EllipsisIcon,
  FolderIcon,
  LoaderCircleIcon,
  PencilIcon,
  PlugZapIcon,
  RefreshCwIcon,
  SearchIcon,
  SquareTerminalIcon,
  Trash2Icon,
} from "lucide-react";
import type { ConnectionView, ResourceType } from "@/api";
import { ModeIcon, StatusDot } from "@/components/common";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Tip } from "@/components/ui/tooltip";
import type { ConnStatus } from "@/types";
import { cn, groupBy } from "@/utils";
import { inMenu, SIDEBAR_MENU, typeKey, MENU_TYPES, type MenuLeaf } from "@/utils/sidebarMenu";

const NO_ENV = "No environment";

/** Resource types of a connection as loaded for the tree. */
export interface TypesState {
  loading: boolean;
  error?: string;
  items?: ResourceType[];
}

export function AppSidebar(props: {
  connections: ConnectionView[];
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
  onExpand: (c: ConnectionView) => void;
  onOpenResource: (c: ConnectionView, rt: ResourceType) => void;
  onOpenOverview: (c: ConnectionView) => void;
  onOpenHelm: (c: ConnectionView, view: "releases" | "charts") => void;
  onOpenTerminal: (c: ConnectionView) => void;
}) {
  const [query, setQuery] = useState("");
  const [collapsed, setCollapsed] = useState<Set<string>>(new Set());
  const [expanded, setExpanded] = useState<Set<string>>(new Set()); // connection IDs
  const [openCats, setOpenCats] = useState<Set<string>>(new Set()); // connID/category
  const [showDenied, setShowDenied] = useState<Set<string>>(new Set()); // connIDs showing types they may not list

  const toggleConn = (c: ConnectionView) => {
    const open = !expanded.has(c.id);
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
    const items = props.connections.filter((c) => !q || [c.name, c.env, c.note, c.ssh?.host, c.tsh?.node, c.cluster?.server].some((s) => s?.toLowerCase().includes(q)));
    return groupBy(items, (c) => c.env || NO_ENV);
  }, [props.connections, query]);

  const toggle = (env: string) =>
    setCollapsed((s) => {
      const n = new Set(s);
      if (n.has(env)) n.delete(env);
      else n.add(env);
      return n;
    });

  return (
    <aside className="flex h-full w-64 shrink-0 flex-col border-r bg-sidebar text-sidebar-foreground">
      <div className="flex h-9 items-center gap-1 px-2">
        <Button variant="ghost" size="xs" className="text-muted-foreground" onClick={props.onImport}>
          <ArrowDownUpIcon /> Import
        </Button>
        <div className="flex-1" />
        <Tip label="Collapse all">
          <Button
            variant="ghost"
            size="icon-sm"
            onClick={() => {
              setCollapsed(new Set(groups.map(([g]) => g)));
              setExpanded(new Set());
            }}
          >
            <ChevronsDownUpIcon />
          </Button>
        </Tip>
        <Tip label="Reload">
          <Button variant="ghost" size="icon-sm" onClick={props.onRefresh}>
            <RefreshCwIcon />
          </Button>
        </Tip>
        <Tip label="Hide sidebar">
          <Button variant="ghost" size="icon-sm" onClick={props.onCollapse}>
            <ChevronsLeftIcon />
          </Button>
        </Tip>
      </div>
      <div className="px-2 pb-2">
        <div className="flex h-8 items-center gap-2 rounded-md border bg-background px-2">
          <SearchIcon className="size-3.5 text-muted-foreground" />
          <input value={query} onChange={(e) => setQuery(e.target.value)} placeholder="Search…" className="h-full w-full bg-transparent text-sm outline-none placeholder:text-muted-foreground" />
        </div>
      </div>
      <nav className="min-h-0 flex-1 overflow-y-auto px-1 pb-2">
        {groups.length === 0 && <p className="px-3 py-6 text-center text-xs text-muted-foreground">{query ? "No matches." : "No connections yet."}</p>}
        {groups.map(([env, items]) => {
          const open = !collapsed.has(env);
          return (
            <div key={env}>
              <button className="flex h-7 w-full items-center gap-1.5 rounded-md px-1.5 text-left hover:bg-sidebar-accent" onClick={() => toggle(env)}>
                {open ? <ChevronDownIcon className="size-3.5 text-muted-foreground" /> : <ChevronRightIcon className="size-3.5 text-muted-foreground" />}
                <FolderIcon className={cn("size-4", env === NO_ENV ? "text-muted-foreground" : "text-amber-500")} />
                <span className="truncate font-medium">{env}</span>
              </button>
              {open &&
                items.map((c) => {
                  const connOpen = expanded.has(c.id);
                  const ts = props.types[c.id];
                  return (
                    <div key={c.id}>
                      <div
                        className={cn(
                          "group flex h-7 cursor-default items-center gap-1 rounded-md pr-1 pl-4 hover:bg-sidebar-accent",
                          props.selectedId === c.id && "bg-sidebar-accent",
                        )}
                        onClick={() => props.onSelect(c.id)}
                        onDoubleClick={() => toggleConn(c)}
                      >
                        <button
                          className="rounded-sm p-0.5 text-muted-foreground hover:bg-accent"
                          onClick={(e) => {
                            e.stopPropagation();
                            toggleConn(c);
                          }}
                          aria-label={connOpen ? "Collapse" : "Expand"}
                        >
                          {connOpen ? <ChevronDownIcon className="size-3.5" /> : <ChevronRightIcon className="size-3.5" />}
                        </button>
                        <ModeIcon mode={c.mode} className="size-3.5" />
                        <span className="truncate">{c.name}</span>
                        {c.production && (
                          <Badge variant="destructive" className="px-1 py-0 text-[10px]">
                            prod
                          </Badge>
                        )}
                        <div className="flex-1" />
                        <StatusDot status={props.statuses[c.id]?.state} />
                        <DropdownMenu>
                          <DropdownMenuTrigger asChild>
                            <Button variant="ghost" size="icon-sm" className="size-6 opacity-0 group-hover:opacity-100 data-[state=open]:opacity-100" onClick={(e) => e.stopPropagation()}>
                              <EllipsisIcon />
                            </Button>
                          </DropdownMenuTrigger>
                          <DropdownMenuContent align="start">
                            <DropdownMenuItem onSelect={() => props.onTest(c)}>
                              <PlugZapIcon /> Test connection
                            </DropdownMenuItem>
                            <DropdownMenuItem onSelect={() => props.onOpenTerminal(c)}>
                              <SquareTerminalIcon /> Open terminal
                            </DropdownMenuItem>
                            <DropdownMenuItem onSelect={() => props.onEdit(c)}>
                              <PencilIcon /> Edit
                            </DropdownMenuItem>
                            <DropdownMenuItem onSelect={() => props.onExpand(c)}>
                              <RefreshCwIcon /> Reload resource types
                            </DropdownMenuItem>
                            <DropdownMenuSeparator />
                            <DropdownMenuItem variant="destructive" onSelect={() => props.onDelete(c)}>
                              <Trash2Icon /> Delete
                            </DropdownMenuItem>
                          </DropdownMenuContent>
                        </DropdownMenu>
                      </div>
                      {connOpen && (
                        <div className="pl-6">
                          {ts?.loading && (
                            <div className="flex h-7 items-center gap-1.5 pl-3 text-xs text-muted-foreground">
                              <LoaderCircleIcon className="size-3 animate-spin" /> connecting…
                            </div>
                          )}
                          {ts?.error && (
                            <div className="px-3 py-1 text-xs break-words text-destructive" title={ts.error}>
                              {ts.error.length > 160 ? ts.error.slice(0, 160) + "…" : ts.error}
                            </div>
                          )}
                          {ts?.items && (
                            <ConnectionMenu
                              items={ts.items.filter((rt) => rt.allowed || showDenied.has(c.id))}
                              isOpen={(k) => openCats.has(`${c.id}/${k}`)}
                              onToggle={(k) => toggleCat(`${c.id}/${k}`)}
                              onOpenResource={(rt) => props.onOpenResource(c, rt)}
                              onOpenOverview={() => props.onOpenOverview(c)}
                              onOpenHelm={(view) => props.onOpenHelm(c, view)}
                            />
                          )}
                          {ts?.items && ts.items.some((rt) => !rt.allowed && inMenu(rt)) && (
                            <button
                              className="flex h-6 w-full items-center pl-1 text-left text-[11px] text-muted-foreground hover:text-foreground"
                              title="Resource types this connection may not list"
                              onClick={() =>
                                setShowDenied((s) => {
                                  const n = new Set(s);
                                  if (n.has(c.id)) n.delete(c.id);
                                  else n.add(c.id);
                                  return n;
                                })
                              }
                            >
                              {showDenied.has(c.id) ? "Hide" : "Show"} {ts.items.filter((rt) => !rt.allowed && inMenu(rt)).length} types without list permission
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
    </aside>
  );
}

const rowClass = "flex h-7 w-full items-center gap-2 rounded-md px-1.5 text-left text-[13px] hover:bg-sidebar-accent";

/** The Lens-style menu of one connection; types it may not list are already filtered out of items. */
function ConnectionMenu(props: {
  items: ResourceType[];
  isOpen: (key: string) => boolean;
  onToggle: (key: string) => void;
  onOpenResource: (rt: ResourceType) => void;
  onOpenOverview: () => void;
  onOpenHelm: (view: "releases" | "charts") => void;
}) {
  const byKey = new Map(props.items.map((rt) => [typeKey(rt), rt]));
  // custom resources the fixed entries do not use, by API group
  const crdGroups = groupBy(
    props.items.filter((rt) => rt.category === "Custom Resources" && !MENU_TYPES.has(typeKey(rt))),
    (rt) => rt.group,
  );
  // the leaf's click handler, or null when the connection does not have that type
  const action = (l: MenuLeaf): (() => void) | null => {
    if ("page" in l) return l.page === "overview" ? props.onOpenOverview : () => props.onOpenHelm(l.view);
    const rt = byKey.get(l.type);
    return rt ? () => props.onOpenResource(rt) : null;
  };
  const titleOf = (l: MenuLeaf) => {
    const rt = "type" in l ? byKey.get(l.type) : undefined;
    return rt && `${rt.kind}${rt.group ? ` (${rt.group}/${rt.version})` : ` (${rt.version})`}`;
  };
  const group = (key: string, header: ReactNode, children: ReactNode, depth: number) => {
    const open = props.isOpen(key);
    return (
      <div key={key}>
        <button className={cn(rowClass, depth > 0 && "pl-8")} onClick={() => props.onToggle(key)}>
          {header}
          {open ? <ChevronUpIcon className="ml-auto size-3.5 text-muted-foreground" /> : <ChevronDownIcon className="ml-auto size-3.5 text-muted-foreground" />}
        </button>
        {open && children}
      </div>
    );
  };
  const leaf = (key: string, label: string, run: () => void, indent: string, title?: string) => (
    <button key={key} className={cn(rowClass, indent)} onClick={run} title={title}>
      <span className="truncate">{label}</span>
    </button>
  );

  return (
    <>
      {SIDEBAR_MENU.map((m) => {
        const Icon = m.icon;
        const header = (
          <>
            <Icon className="size-4 shrink-0 text-muted-foreground" />
            <span className="truncate">{m.label}</span>
          </>
        );
        if (!("items" in m)) {
          const run = action(m);
          return (
            run && (
              <button key={m.label} className={rowClass} onClick={run} title={titleOf(m)}>
                {header}
              </button>
            )
          );
        }
        const leaves = m.items.flatMap((l) => {
          const run = action(l);
          return run ? [leaf(l.label, l.label, run, "pl-8", titleOf(l))] : [];
        });
        const crds = m.crds
          ? crdGroups.map(([g, rts]) =>
              group(
                `crd/${g}`,
                <span className="truncate">{g}</span>,
                rts.map((rt) => leaf(rt.resource, rt.kind, () => props.onOpenResource(rt), "pl-11", `${rt.kind} (${rt.group}/${rt.version})`)),
                1,
              ),
            )
          : [];
        if (leaves.length === 0 && crds.length === 0) return null;
        return group(m.label, header, [...leaves, ...crds], 0);
      })}
    </>
  );
}
