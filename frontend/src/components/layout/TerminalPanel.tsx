// The terminal panel docked below the main area, like Lens's dock: local
// terminals, pod / node shells and Create resource editors as tabs. Its tab bar stays when the panel is
// collapsed; it can also take the whole main area. Sessions stay mounted while
// the panel is collapsed or another tab is shown, so shells keep running.
import { createContext, useContext, useRef, useState, type PointerEvent as ReactPointerEvent } from "react";
import { ChevronDownIcon, ChevronUpIcon, FilePlusIcon, Maximize2Icon, Minimize2Icon, PlusIcon, ServerIcon, SquareTerminalIcon, XIcon } from "lucide-react";
import { BrowseService, type ConnectionView } from "@/api";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Tip } from "@/components/ui/tooltip";
import { NodeTerminal, TerminalSession, TerminalView } from "@/pages/object/TerminalView";
import { CreateResourceView } from "@/pages/resource/CreateResourceView";
import { cn } from "@/utils";

/** A tab in the panel. */
export type TerminalEntry =
  | { id: string; kind: "local"; connId: string; n: number }
  | { id: string; kind: "create"; connId: string; n: number }
  | { id: string; kind: "pod"; connId: string; namespace: string; pod: string; reopen: number }
  | { id: string; kind: "node"; connId: string; node: string; reopen: number };

/** Opens shells in the panel from anywhere below App (drawers, lists). */
export interface TerminalOpener {
  openPodShell: (conn: ConnectionView, namespace: string, pod: string) => void;
  openNodeShell: (conn: ConnectionView, node: string) => void;
}

export const TerminalContext = createContext<TerminalOpener | null>(null);

export function useTerminals(): TerminalOpener {
  const t = useContext(TerminalContext);
  if (!t) throw new Error("useTerminals outside TerminalContext");
  return t;
}

export const TOGGLE_SHORTCUT = "Ctrl+`";

const HEIGHT_KEY = "kbx.terminal.height";
const MIN_HEIGHT = 120;

function entryTitle(t: TerminalEntry, conn: string): string {
  switch (t.kind) {
    case "local":
      return `Terminal ${t.n} · ${conn}`;
    case "create":
      return `Create resource${t.n > 1 ? ` ${t.n}` : ""} · ${conn}`;
    case "pod":
      return `${t.pod} · ${conn}`;
    case "node":
      return `Node ${t.node} · ${conn}`;
  }
}

export function TerminalPanel(props: {
  open: boolean; // false: only the tab bar shows
  maximized: boolean; // takes the whole main area while open
  entries: TerminalEntry[];
  activeId: string | null;
  connections: ConnectionView[];
  newFor?: ConnectionView; // the connection the + menu acts on
  onActivate: (id: string) => void;
  onClose: (id: string) => void;
  onNewTerminal: () => void;
  onCreateResource: () => void;
  onToggle: () => void;
  onToggleMaximized: () => void;
}) {
  const [height, setHeight] = useState(() => Number(localStorage.getItem(HEIGHT_KEY)) || 280);
  const panel = useRef<HTMLDivElement>(null);
  const connById = (id: string) => props.connections.find((c) => c.id === id);

  const startResize = (e: ReactPointerEvent) => {
    e.preventDefault();
    const bottom = panel.current?.getBoundingClientRect().bottom ?? window.innerHeight;
    // leave room for the tab bar and some of the page above
    const max = Math.max((panel.current?.parentElement?.clientHeight ?? window.innerHeight) - 120, MIN_HEIGHT);
    let last = height;
    const move = (ev: PointerEvent) => {
      last = Math.round(Math.min(Math.max(bottom - ev.clientY, MIN_HEIGHT), max));
      setHeight(last);
    };
    const up = () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
      localStorage.setItem(HEIGHT_KEY, String(last));
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
  };

  const full = props.open && props.maximized;
  const readOnly = !!props.newFor?.production;
  return (
    <div
      ref={panel}
      className={cn("relative flex flex-col overflow-hidden border-t bg-background", full ? "min-h-0 flex-1" : "max-h-[calc(100%-6rem)] shrink-0")}
      style={props.open && !full ? { height } : undefined}
    >
      {props.open && !full && <div className="absolute inset-x-0 top-0 z-10 h-1.5 cursor-row-resize" onPointerDown={startResize} />}
      <div className={cn("flex h-8 shrink-0 items-center gap-px bg-sidebar px-1", props.open && "border-b")}>
        <div className="flex min-w-0 flex-1 items-center gap-px overflow-x-auto">
          {props.entries.map((t) => {
            const conn = connById(t.connId);
            const active = t.id === props.activeId;
            const Icon = t.kind === "local" ? SquareTerminalIcon : t.kind === "create" ? FilePlusIcon : ServerIcon;
            return (
              <div
                key={t.id}
                onClick={() => props.onActivate(t.id)}
                onAuxClick={(e) => e.button === 1 && props.onClose(t.id)}
                className={cn(
                  "group flex h-7 max-w-[260px] min-w-0 shrink-0 cursor-default items-center gap-1.5 rounded-md px-2 text-xs",
                  active ? "bg-background text-foreground shadow-xs" : "text-muted-foreground hover:bg-sidebar-accent",
                  conn?.production && "border-t-2 border-t-destructive",
                )}
              >
                <Icon className="size-3.5 shrink-0" />
                <span className="truncate">{entryTitle(t, conn?.name ?? "?")}</span>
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
          <DropdownMenu>
            <Tip label={props.newFor ? `New in ${props.newFor.name}` : "Select a connection first"}>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon-sm" disabled={!props.newFor} aria-label="New">
                  <PlusIcon />
                </Button>
              </DropdownMenuTrigger>
            </Tip>
            <DropdownMenuContent align="start" side="top">
              <DropdownMenuItem onSelect={props.onNewTerminal}>
                <SquareTerminalIcon /> Terminal Session
              </DropdownMenuItem>
              <DropdownMenuItem disabled={readOnly} onSelect={props.onCreateResource}>
                <FilePlusIcon /> Create resource
                {readOnly && <span className="ml-auto pl-3 text-[10px] text-muted-foreground">read-only</span>}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
        {props.open && (
          <Tip label={props.maximized ? "Restore panel size" : "Maximize panel"}>
            <Button variant="ghost" size="icon-sm" onClick={props.onToggleMaximized} aria-label={props.maximized ? "Restore panel size" : "Maximize panel"}>
              {props.maximized ? <Minimize2Icon /> : <Maximize2Icon />}
            </Button>
          </Tip>
        )}
        <Tip label={`${props.open ? "Collapse" : "Expand"} panel (${TOGGLE_SHORTCUT})`}>
          <Button variant="ghost" size="icon-sm" onClick={props.onToggle} aria-label={props.open ? "Collapse terminal panel" : "Expand terminal panel"}>
            {props.open ? <ChevronDownIcon /> : <ChevronUpIcon />}
          </Button>
        </Tip>
      </div>
      <div hidden={!props.open} className="relative min-h-0 flex-1">
        {props.entries.length === 0 && (
          <div className="flex h-full items-center justify-center text-xs text-muted-foreground">
            No terminals. Use + for a terminal session, or Shell on a pod or node.
          </div>
        )}
        {props.entries.map((t) => {
          const conn = connById(t.connId);
          if (!conn) return null;
          return (
            <div key={t.id} className={cn("absolute inset-0", t.id !== props.activeId && "invisible")}>
              {t.kind === "local" ? (
                <TerminalSession
                  sessionKey={t.id}
                  start={(stream, cols, rows) => BrowseService.StartLocalTerminal(stream, conn.id, cols, rows)}
                  hint="your shell, with KUBECONFIG pointing at this connection through kbx"
                />
              ) : t.kind === "create" ? (
                <CreateResourceView conn={conn} />
              ) : t.kind === "pod" ? (
                <TerminalView conn={conn} namespace={t.namespace} pod={t.pod} reopen={t.reopen} />
              ) : (
                <NodeTerminal conn={conn} node={t.node} reopen={t.reopen} />
              )}
            </div>
          );
        })}
      </div>
    </div>
  );
}
