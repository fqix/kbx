// The terminals in the side panel: local terminals, pod / node shells, debug
// containers and Create resource editors as tabs. Sessions stay mounted while
// the panel is hidden or another tab is shown, so shells keep running.
import { createContext, useContext } from "react";
import { FilePlusIcon, PlusIcon, ServerIcon, SquareTerminalIcon, XIcon } from "lucide-react";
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
  | { id: string; kind: "node"; connId: string; node: string; image?: string /* empty: the default */; reopen: number };

/** Opens shells in the panel from anywhere below App (drawers, lists). */
export interface TerminalOpener {
  openPodShell: (conn: ConnectionView, namespace: string, pod: string) => void;
  openDebug: (conn: ConnectionView, namespace: string, pod: string, options: DebugOptions) => void;
  openNodeShell: (conn: ConnectionView, node: string, image?: string) => void;
}

export const TerminalContext = createContext<TerminalOpener | null>(null);

export function useTerminals(): TerminalOpener {
  const opener = useContext(TerminalContext);
  if (!opener) throw new Error("useTerminals outside TerminalContext");
  return opener;
}

export const TOGGLE_SHORTCUT = "Ctrl+`";

/** An image's name without its registry and path: netshoot:latest. */
export const shortImage = (image: string) => image.slice(image.lastIndexOf("/") + 1);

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
      return e.image ? t("shell.terminal.nodeImage", { node: e.node, conn, image: shortImage(e.image) }) : t("shell.terminal.node", { node: e.node, conn });
  }
}

export function TerminalPanel(props: {
  open: boolean; // shown in the side panel
  entries: TerminalEntry[];
  activeId: string | null;
  connections: ConnectionView[];
  newFor?: ConnectionView; // the connection the + menu acts on
  onActivate: (id: string) => void;
  onClose: (id: string) => void;
  onNewTerminal: () => void;
  onCreateResource: () => void;
}) {
  useT();
  const connById = (id: string) => props.connections.find((c) => c.id === id);
  const readOnly = !!props.newFor && isReadOnly(props.newFor);
  return (
    <div hidden={!props.open} className={cn("min-h-0 min-w-0 flex-1 flex-col", props.open && "flex")}>
      <div className="flex h-8.5 shrink-0 items-center gap-1 border-b border-border/75 bg-muted/25 px-1.5">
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
            <DropdownMenuContent align="start">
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
      </div>
      <div className="relative min-h-0 flex-1">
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
                <NodeTerminal conn={conn} node={entry.node} image={entry.image} reopen={entry.reopen} />
              )}
            </div>
          );
        })}
      </div>
    </div>
  );
}
