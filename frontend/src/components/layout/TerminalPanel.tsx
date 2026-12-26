// The terminal panel docked below the main area, like Lens's dock: local
// terminals, pod / node shells, debug containers and Create resource editors as tabs. Its tab bar stays when the panel is
// collapsed; it can also take the whole main area. Sessions stay mounted while
// the panel is collapsed or another tab is shown, so shells keep running.
import { createContext, useContext, useEffect, useRef, useState, type PointerEvent as ReactPointerEvent } from "react";
import { BoxIcon, BugIcon, ChevronDownIcon, ChevronUpIcon, FilePlusIcon, Maximize2Icon, Minimize2Icon, PlusIcon, ServerIcon, SquareTerminalIcon, XIcon } from "lucide-react";
import { AppService, BrowseService, errorMessage, type ConnectionView } from "@/api";
import { DebugDialog } from "@/components/dialogs/DebugDialog";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { Tip } from "@/components/ui/tooltip";
import { t, useT } from "@/i18n";
import { DebugTerminal, NodeTerminal, TerminalSession, TerminalView, type DebugOptions } from "@/pages/object/TerminalView";
import { CreateResourceView } from "@/pages/resource/CreateResourceView";
import { cn } from "@/utils";
import { connLabel, isReadOnly } from "@/utils/connection";
import { forgetMissingNamespaces, useNamespaces } from "@/utils/namespaces";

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

const HEIGHT_KEY = "theseus.terminal.height";
const MIN_HEIGHT = 120;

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
  const terminals = useTerminals();
  const [debugging, setDebugging] = useState<{ namespace: string; pod: string } | null>(null); // the pod the debug dialog is for
  // the nodes of the connection the + menu acts on, and the images a node shell can run, loaded as the menu opens
  const [nodes, setNodes] = useState<{ names?: string[]; images: string[]; error?: string }>({ images: [] });
  const loadNodes = () => {
    const conn = props.newFor;
    if (!conn || readOnly) return;
    setNodes({ images: [] });
    Promise.all([BrowseService.List(conn.id, "nodes", "", "", { wide: false, labels: null }), AppService.Settings()])
      .then(([table, settings]) => setNodes({ names: (table.rows ?? []).map((r) => r.name), images: settings.shell_images ?? [] }))
      .catch((e) => setNodes({ images: [], error: errorMessage(e) }));
  };
  // Hide the empty dock strip when closed with zero sessions; the toolbar toggles it open.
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
      {debugging && props.newFor && <DebugDialog conn={props.newFor} namespace={debugging.namespace} pod={debugging.pod} onClose={() => setDebugging(null)} />}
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
          <DropdownMenu onOpenChange={(open) => open && loadNodes()}>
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
              <DropdownMenuSub>
                <DropdownMenuSubTrigger disabled={readOnly}>
                  <ServerIcon /> {t("shell.terminal.nodeShell")}
                  {readOnly && <span className="ml-auto pl-3 text-[10px] text-muted-foreground">{t("common.readOnly")}</span>}
                </DropdownMenuSubTrigger>
                <DropdownMenuSubContent className="max-h-80 overflow-y-auto">
                  {nodes.error ? (
                    <DropdownMenuItem disabled>{t("shell.terminal.nodesError", { error: nodes.error })}</DropdownMenuItem>
                  ) : !nodes.names ? (
                    <DropdownMenuItem disabled>{t("shell.terminal.nodesLoading")}</DropdownMenuItem>
                  ) : nodes.names.length === 0 ? (
                    <DropdownMenuItem disabled>{t("shell.terminal.noNodes")}</DropdownMenuItem>
                  ) : (
                    nodes.names.map((node) =>
                      nodes.images.length > 1 ? (
                        // with several images, each node asks which to run
                        <DropdownMenuSub key={node}>
                          <DropdownMenuSubTrigger>{node}</DropdownMenuSubTrigger>
                          <DropdownMenuSubContent>
                            {nodes.images.map((img, i) => (
                              <DropdownMenuItem key={img} onSelect={() => props.newFor && terminals.openNodeShell(props.newFor, node, i === 0 ? undefined : img)}>
                                <span className="font-mono text-xs">{img}</span>
                                {i === 0 && <span className="ml-auto pl-3 text-[10px] text-muted-foreground">{t("settings.general.defaultImage")}</span>}
                              </DropdownMenuItem>
                            ))}
                          </DropdownMenuSubContent>
                        </DropdownMenuSub>
                      ) : (
                        <DropdownMenuItem key={node} onSelect={() => props.newFor && terminals.openNodeShell(props.newFor, node)}>
                          {node}
                        </DropdownMenuItem>
                      ),
                    )
                  )}
                </DropdownMenuSubContent>
              </DropdownMenuSub>
              <DropdownMenuSub>
                <DropdownMenuSubTrigger disabled={readOnly}>
                  <BoxIcon /> {t("shell.terminal.podShell")}
                </DropdownMenuSubTrigger>
                <DropdownMenuSubContent className="max-h-80 overflow-y-auto">
                  {props.newFor && <NamespaceItems conn={props.newFor} onPick={(ns, pod) => props.newFor && terminals.openPodShell(props.newFor, ns, pod)} />}
                </DropdownMenuSubContent>
              </DropdownMenuSub>
              <DropdownMenuSub>
                <DropdownMenuSubTrigger disabled={readOnly}>
                  <BugIcon /> {t("shell.terminal.debugPod")}
                </DropdownMenuSubTrigger>
                <DropdownMenuSubContent className="max-h-80 overflow-y-auto">
                  {props.newFor && <NamespaceItems conn={props.newFor} onPick={(namespace, pod) => setDebugging({ namespace, pod })} />}
                </DropdownMenuSubContent>
              </DropdownMenuSub>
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
                <NodeTerminal conn={conn} node={entry.node} image={entry.image} reopen={entry.reopen} />
              )}
            </div>
          );
        })}
      </div>
    </div>
  );
}

/** The namespaces of a connection, the chosen ones (or the default) first, each opening its running pods. */
function NamespaceItems({ conn, onPick }: { conn: ConnectionView; onPick: (namespace: string, pod: string) => void }) {
  const t = useT();
  const [list, setList] = useState<string[] | null>(null);
  const [chosen] = useNamespaces(conn);
  const first = chosen.length ? chosen : [conn.default_namespace || "default"];
  useEffect(() => {
    BrowseService.Namespaces(conn.id)
      .then((all) => {
        forgetMissingNamespaces(conn.id, all ?? []); // a chosen one that is gone: this runs again without it
        setList([...first, ...(all ?? []).filter((ns) => !first.includes(ns))]);
      })
      .catch(() => setList(first)); // namespaces that cannot be listed: these still work
  }, [conn.id, first.join()]); // eslint-disable-line react-hooks/exhaustive-deps
  if (!list) return <DropdownMenuItem disabled>{t("shell.terminal.loading")}</DropdownMenuItem>;
  return list.map((ns) => (
    <DropdownMenuSub key={ns}>
      <DropdownMenuSubTrigger>{ns}</DropdownMenuSubTrigger>
      <DropdownMenuSubContent className="max-h-80 overflow-y-auto">
        <PodItems conn={conn} namespace={ns} onPick={(pod) => onPick(ns, pod)} />
      </DropdownMenuSubContent>
    </DropdownMenuSub>
  ));
}

/** The running pods of a namespace, loaded when its submenu opens. */
function PodItems({ conn, namespace, onPick }: { conn: ConnectionView; namespace: string; onPick: (pod: string) => void }) {
  const t = useT();
  const [pods, setPods] = useState<{ names?: string[]; error?: string }>({});
  useEffect(() => {
    BrowseService.List(conn.id, "pods", namespace, "", { wide: false, labels: null })
      .then((table) => {
        const status = (table.columns ?? []).indexOf("Status");
        const rows = (table.rows ?? []).filter((r) => status < 0 || r.cells?.[status] === "Running");
        setPods({ names: rows.map((r) => r.name) });
      })
      .catch((e) => setPods({ error: errorMessage(e) }));
  }, [conn.id, namespace]);
  if (pods.error) return <DropdownMenuItem disabled>{t("shell.terminal.podsError", { error: pods.error })}</DropdownMenuItem>;
  if (!pods.names) return <DropdownMenuItem disabled>{t("shell.terminal.loading")}</DropdownMenuItem>;
  if (pods.names.length === 0) return <DropdownMenuItem disabled>{t("shell.terminal.noPods")}</DropdownMenuItem>;
  return pods.names.map((pod) => (
    <DropdownMenuItem key={pod} onSelect={() => onPick(pod)}>
      {pod}
    </DropdownMenuItem>
  ));
}
