// Left sidebar: search and the connection tree grouped by environment (DBX layout).
import { useMemo, useState } from "react";
import {
  ArrowDownUpIcon,
  ChevronDownIcon,
  ChevronRightIcon,
  ChevronsDownUpIcon,
  ChevronsLeftIcon,
  EllipsisIcon,
  FolderIcon,
  PencilIcon,
  PlugZapIcon,
  RefreshCwIcon,
  SearchIcon,
  Trash2Icon,
} from "lucide-react";
import type { ConnectionView } from "@/api";
import { ModeIcon, StatusDot } from "@/components/common";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Tip } from "@/components/ui/tooltip";
import type { ConnStatus } from "@/types";
import { cn, groupBy } from "@/utils";

const NO_ENV = "No environment";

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
}) {
  const [query, setQuery] = useState("");
  const [collapsed, setCollapsed] = useState<Set<string>>(new Set());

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
          <Button variant="ghost" size="icon-sm" onClick={() => setCollapsed(new Set(groups.map(([g]) => g)))}>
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
                items.map((c) => (
                  <div
                    key={c.id}
                    className={cn(
                      "group flex h-7 cursor-default items-center gap-1.5 rounded-md pr-1 pl-7 hover:bg-sidebar-accent",
                      props.selectedId === c.id && "bg-sidebar-accent",
                    )}
                    onClick={() => props.onSelect(c.id)}
                    onDoubleClick={() => props.onTest(c)}
                  >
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
                        <DropdownMenuItem onSelect={() => props.onEdit(c)}>
                          <PencilIcon /> Edit
                        </DropdownMenuItem>
                        <DropdownMenuSeparator />
                        <DropdownMenuItem variant="destructive" onSelect={() => props.onDelete(c)}>
                          <Trash2Icon /> Delete
                        </DropdownMenuItem>
                      </DropdownMenuContent>
                    </DropdownMenu>
                  </div>
                ))}
            </div>
          );
        })}
      </nav>
    </aside>
  );
}
