// The terminal panel docked below the main area, like Lens's dock: local
// terminals, pod / node shells, debug containers and Create resource editors as tabs. Its tab bar stays when the panel is
// collapsed; it can also take the whole main area. Sessions stay mounted while
// the panel is collapsed or another tab is shown, so shells keep running.
import { createContext, useContext, useRef, useState, type PointerEvent as ReactPointerEvent } from "react";
import { ChevronDownIcon, ChevronUpIcon, FilePlusIcon, Maximize2Icon, Minimize2Icon, PlusIcon, ServerIcon, SquareTerminalIcon, XIcon } from "lucide-react";
import { BrowseService, type ConnectionView } from "@/api";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Tip } from "@/components/ui/tooltip";
import { t, useT } from "@/i18n";
import { DebugTerminal, NodeTerminal, TerminalSession, TerminalView, type DebugOptions } from "@/pages/object/TerminalView";
import { CreateResourceView } from "@/pages/resource/CreateResourceView";
import { cn } from "@/utils";
import { connLabel, isReadOnly } from "@/utils/connection";

/** A tab in the panel. */
export type TerminalEntry =
  | { id: string; kind: "local"; connId: string; n: number }
  | { id: string; kind: "create"; connId: string; n: number; manifest?: string }
  | { id: string; kind: "pod"; connId: string; namespace: string; pod: string; reopen: number }
  | { id: string; kind: "debug"; connId: string; namespace: string; pod: string; options: DebugOptions }
  | { id: string; kind: "node"; connId: string; node: string; reopen: number };

/** Opens shells in the panel from anywhere below App (drawers, lists). */
export interface TerminalOpener {
  openPodShell: (conn: ConnectionView, namespace: string, pod: string) => void;
  openDebug: (conn: ConnectionView, namespace: string, pod: string, options: DebugOptions) => void;
  openNodeShell: (conn: ConnectionView, node: string) => void;
}

export const TerminalContext = createContext<TerminalOpener | null>(null);

export function useTerminals(): TerminalOpener {
  const opener = useContext(TerminalContext);
  if (!opener) throw new Error("useTerminals outside TerminalContext");
  return opener;
}

export const TOGGLE_SHORTCUT = "Ctrl+`";

const HEIGHT_KEY = "theseus.terminal.height";
const MIN_HEIGHT = 120;

function entryTitle(e: TerminalEntry, conn: string): string {
  switch (e.kind) {
    case "local":
      return t("shell.terminal.local", { n: e.n, conn });
    case "create":
      return e.n > 1 ? t("shell.terminal.createN", { n: e.n, conn }) : t("shell.terminal.create", { conn });
    case "pod":
      return `${e.pod} · ${conn}`;
    case "debug":
      return t("shell.terminal.debug", { pod: e.pod, conn });
    case "node":
      return t("shell.terminal.node", { node: e.node, conn });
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
  useT();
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
  const readOnly = !!props.newFor && isReadOnly(props.newFor);
  // Hide the empty dock strip when closed with zero sessions; toolbar & status bar toggle it open.
  if (!props.open && props.entries.length === 0) return null;
  return (
    <div
      ref={panel}
      className={cn(
        "relative flex flex-col overflow-hidden border-t border-border/80 bg-background",
        full ? "min-h-0 flex-1" : "max-h-[calc(100%-6rem)] shrink-0",
      )}
      style={props.open && !full ? { height } : undefined}
    >
      {props.open && !full && (
        <div
          className="absolute inset-x-0 top-0 z-10 h-1 cursor-row-resize transition-colors hover:bg-primary/40"
          onPointerDown={startResize}
        />
      )}
      <div className={cn("flex h-8.5 shrink-0 items-center gap-1 bg-muted/35 px-1.5", props.open && "border-b border-border/75")}>
        <div className="flex min-w-0 flex-1 items-center gap-1 overflow-x-auto">
          {props.entries.map((entry) => {
            const conn = connById(entry.connId);
            const active = entry.id === props.activeId;
            const Icon = entry.kind === "local" ? SquareTerminalIcon : entry.kind === "create" ? FilePlusIcon : ServerIcon;
            return (
              <div
                key={entry.id}
                onClick={() => props.onActivate(entry.id)}
                onAuxClick={(e) => e.button === 1 && props.onClose(entry.id)}
                className={cn(
                  "group flex h-6.5 max-w-[260px] min-w-0 shrink-0 cursor-default items-center gap-1.5 rounded-lg px-2 text-xs transition-all",
                  active
                    ? "bg-background font-medium text-foreground shadow-2xs ring-1 ring-border/85"
                    : "text-muted-foreground hover:bg-accent/65 hover:text-foreground",
                )}
              >
                {conn?.production && <span className="size-1.5 shrink-0 rounded-full bg-destructive" />}
                <Icon className={cn("size-3.5 shrink-0", active ? "text-primary" : "text-muted-foreground")} />
                <span className="truncate">{entryTitle(entry, conn ? connLabel(conn) : "?")}</span>
                <button
                  className={cn(
                    "rounded-md p-0.5 text-muted-foreground transition-opacity hover:bg-foreground/10 hover:text-foreground",
                    active ? "opacity-75" : "opacity-0 group-hover:opacity-75",
                  )}
                  onClick={(e) => {
                    e.stopPropagation();
                    props.onClose(entry.id);
                  }}
                  aria-label={t("shell.terminal.closeTab")}
                >
                  <XIcon className="size-3" />
                </button>
              </div>
            );
          })}
          <DropdownMenu>
            <Tip label={props.newFor ? t("shell.terminal.newIn", { name: props.newFor.name }) : t("shell.terminal.selectFirst")}>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="icon-sm" disabled={!props.newFor} aria-label={t("shell.terminal.new")}>
                  <PlusIcon />
                </Button>
              </DropdownMenuTrigger>
            </Tip>
            <DropdownMenuContent align="start" side="top">
              <DropdownMenuItem onSelect={props.onNewTerminal}>
                <SquareTerminalIcon /> {t("shell.terminal.session")}
              </DropdownMenuItem>
              <DropdownMenuItem disabled={readOnly} onSelect={props.onCreateResource}>
                <FilePlusIcon /> {t("shell.terminal.createResource")}
                {readOnly && <span className="ml-auto pl-3 text-[10px] text-muted-foreground">{t("common.readOnly")}</span>}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
        </div>
        {props.open && (
          <Tip label={props.maximized ? t("shell.terminal.restore") : t("shell.terminal.maximize")}>
            <Button variant="ghost" size="icon-sm" onClick={props.onToggleMaximized} aria-label={props.maximized ? t("shell.terminal.restore") : t("shell.terminal.maximize")}>
              {props.maximized ? <Minimize2Icon /> : <Maximize2Icon />}
            </Button>
          </Tip>
        )}
        <Tip label={t(props.open ? "shell.terminal.collapse" : "shell.terminal.expand", { shortcut: TOGGLE_SHORTCUT })}>
          <Button variant="ghost" size="icon-sm" onClick={props.onToggle} aria-label={props.open ? t("shell.terminal.collapseAria") : t("shell.terminal.expandAria")}>
            {props.open ? <ChevronDownIcon /> : <ChevronUpIcon />}
          </Button>
        </Tip>
      </div>
      <div hidden={!props.open} className="relative min-h-0 flex-1">
        {props.entries.length === 0 && (
          <div className="flex h-full items-center justify-center text-xs text-muted-foreground">
            {t("shell.terminal.empty")}
          </div>
        )}
        {props.entries.map((entry) => {
          const conn = connById(entry.connId);
          if (!conn) return null;
          return (
            <div key={entry.id} className={cn("absolute inset-0", entry.id !== props.activeId && "invisible")}>
              {entry.kind === "local" ? (
                <TerminalSession
                  sessionKey={entry.id}
                  start={(stream, cols, rows) => BrowseService.StartLocalTerminal(stream, conn.id, cols, rows)}
                  hint={t("shell.terminal.localHint")}
                />
              ) : entry.kind === "create" ? (
                <CreateResourceView conn={conn} initial={entry.manifest} />
              ) : entry.kind === "pod" ? (
                <TerminalView conn={conn} namespace={entry.namespace} pod={entry.pod} reopen={entry.reopen} />
              ) : entry.kind === "debug" ? (
                <DebugTerminal conn={conn} namespace={entry.namespace} pod={entry.pod} options={entry.options} id={entry.id} />
              ) : (
                <NodeTerminal conn={conn} node={entry.node} reopen={entry.reopen} />
              )}
            </div>
          );
        })}
      </div>
    </div>
  );
}
