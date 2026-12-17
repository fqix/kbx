// The details drawer: slides in from the right over a list or the overview
// page and shows one object (overview, YAML, events and, for pods, logs and a
// shell) with scale, restart, port forward and delete where they apply. Links to other objects push them
// on a stack, so Back returns to the previous one.
import { useCallback, useEffect, useRef, useState, type PointerEvent as ReactPointerEvent, type ReactNode } from "react";
import { ArrowDownToLineIcon, ArrowLeftIcon, ArrowRightLeftIcon, PuzzleIcon, DownloadIcon, SearchIcon, EyeIcon, LoaderCircleIcon, PauseIcon, PencilIcon, PlayIcon, RefreshCwIcon, RotateCwIcon, ScalingIcon, Trash2Icon, XIcon } from "lucide-react";
import { BrowseService, PluginService, errorMessage, newOpId, onLog, type PluginAction, type Change, type ConnectionView, type ContainerInfo, type EventView, type ObjectRef } from "@/api";
import { ChangeList, Notice } from "@/components/common";
import { DrainDialog, ObjectActionDialog, PluginActionDialog, type ObjectAction } from "@/components/dialogs/ObjectActionDialogs";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { PortForwardDialog } from "@/components/dialogs/PortForwardDialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { Tip } from "@/components/ui/tooltip";
import { cn } from "@/utils";
import { groupOfResource, targetKey, type ObjectTarget } from "@/utils/k8s";
import { ObjectDetails } from "./details";
import { NodeTerminal, TerminalView } from "./TerminalView";

export const SCALABLE = ["Deployment", "StatefulSet", "ReplicaSet", "ReplicationController"];
export const RESTARTABLE = ["Deployment", "StatefulSet", "DaemonSet"];
export const PRODUCTION_TIP = "Production connections are read-only";

const WIDTH_KEY = "kbx.drawer.width";
const MIN_WIDTH = 420;

/**
 * The drawer frame: docked to the right of its (relative) parent, resizable by
 * its left edge (the width is remembered), closed by Escape.
 */
export function DrawerShell(props: { onClose: () => void; children: ReactNode }) {
  const { onClose } = props;
  const [width, setWidth] = useState(() => Number(localStorage.getItem(WIDTH_KEY)) || 720);
  const aside = useRef<HTMLElement>(null);

  // Escape closes, unless a dialog or a text field has the key
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || e.defaultPrevented || document.querySelector("[role=dialog]")) return;
      const el = e.target as HTMLElement | null;
      if (el && (el.tagName === "INPUT" || el.tagName === "TEXTAREA" || el.isContentEditable || el.closest(".xterm"))) return;
      onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  const startResize = (e: ReactPointerEvent) => {
    e.preventDefault();
    const parent = aside.current?.parentElement;
    const right = parent?.getBoundingClientRect().right ?? window.innerWidth;
    const maxWidth = (parent?.clientWidth ?? window.innerWidth) - 160;
    let last = width;
    const move = (ev: PointerEvent) => {
      last = Math.round(Math.min(Math.max(right - ev.clientX, MIN_WIDTH), Math.max(maxWidth, MIN_WIDTH)));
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

  return (
    <aside ref={aside} className="absolute inset-y-0 right-0 z-20 flex max-w-[calc(100%-160px)] min-w-0 flex-col border-l bg-background shadow-2xl" style={{ width }}>
      <div className="absolute inset-y-0 -left-1 z-10 w-2 cursor-col-resize" onPointerDown={startResize} />
      {props.children}
    </aside>
  );
}

/**
 * Shows the last object of stack; onNavigate replaces the stack ([] closes the
 * drawer). version is bumped by the page when the list behind changed, so the
 * overview stays current.
 */
export function ObjectDrawer(props: { conn: ConnectionView; stack: ObjectTarget[]; version: number; onNavigate: (stack: ObjectTarget[]) => void }) {
  const { stack, onNavigate } = props;
  const target = stack[stack.length - 1];
  const close = useCallback(() => onNavigate([]), [onNavigate]);
  if (!target) return null;
  return (
    <DrawerShell onClose={close}>
      <DrawerBody
        key={targetKey(target)}
        conn={props.conn}
        target={target}
        version={props.version}
        onBack={stack.length > 1 ? () => onNavigate(stack.slice(0, -1)) : undefined}
        onClose={close}
        onOpen={(t) => targetKey(t) !== targetKey(target) && onNavigate([...stack, t])}
        onDeleted={() => onNavigate(stack.slice(0, -1))}
      />
    </DrawerShell>
  );
}

function DrawerBody(props: {
  conn: ConnectionView;
  target: ObjectTarget;
  version: number;
  onBack?: () => void;
  onClose: () => void;
  onOpen: (t: ObjectTarget) => void;
  onDeleted: () => void;
}) {
  const { target } = props;
  const ref: ObjectRef = { conn_id: props.conn.id, resource: target.resource, namespace: target.namespace, name: target.name };
  const isPod = target.kind === "Pod";
  const isNode = target.kind === "Node";
  const isCronJob = target.kind === "CronJob";
  const hasShell = isPod || isNode;
  const readOnly = !!props.conn.production;
  const unavailable = (target.tab === "logs" && !isPod) || (target.tab === "shell" && (!hasShell || readOnly));
  const [tab, setTab] = useState<string>(unavailable ? "overview" : (target.tab ?? "overview"));
  const [forwarding, setForwarding] = useState(false);
  const [shellOpened, setShellOpened] = useState(false);
  useEffect(() => {
    if (tab === "shell") setShellOpened(true);
  }, [tab]);
  const forwardable = target.kind === "Pod" || target.kind === "Service";
  const [action, setAction] = useState<ObjectAction | null>(null);
  const [draining, setDraining] = useState(false);
  const [pluginActions, setPluginActions] = useState<PluginAction[]>([]);
  const [pluginRun, setPluginRun] = useState<PluginAction | null>(null);
  useEffect(() => {
    PluginService.Actions(groupOfResource(target.resource), target.kind)
      .then((a) => setPluginActions(a ?? []))
      .catch(() => setPluginActions([]));
  }, [target.resource, target.kind]);
  const [version, setVersion] = useState(0); // bumped after a write, to reload
  // nodes and CronJobs offer actions by state: cordon or uncordon, suspend or resume
  const [toggled, setToggled] = useState<boolean | null>(null);
  useEffect(() => {
    if (!isNode && !isCronJob) return;
    BrowseService.Object(ref)
      .then((o) => setToggled(!!(o?.spec as Record<string, unknown> | undefined)?.[isNode ? "unschedulable" : "suspend"]))
      .catch(() => setToggled(null));
  }, [props.conn.id, target.resource, target.namespace, target.name, props.version, version]); // eslint-disable-line react-hooks/exhaustive-deps
  const actionButton = (a: ObjectAction, label: string, Icon: typeof RotateCwIcon) => (
    <Tip label={readOnly ? PRODUCTION_TIP : label}>
      <span>
        <Button variant="ghost" size="xs" disabled={readOnly} onClick={() => setAction(a)}>
          <Icon /> {label}
        </Button>
      </span>
    </Tip>
  );
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 items-center gap-2 border-b px-3 py-2">
        {props.onBack && (
          <Tip label="Back">
            <Button variant="ghost" size="icon-sm" onClick={props.onBack}>
              <ArrowLeftIcon />
            </Button>
          </Tip>
        )}
        <Badge>{target.kind}</Badge>
        <span className="selectable min-w-0 truncate font-semibold" title={target.name}>
          {target.name}
        </span>
        {target.namespace && <span className="shrink-0 text-xs text-muted-foreground">in {target.namespace}</span>}
        <div className="flex-1" />
        {SCALABLE.includes(target.kind) && actionButton("scale", "Scale", ScalingIcon)}
        {RESTARTABLE.includes(target.kind) && actionButton("restart", "Restart", RotateCwIcon)}
        {isNode && toggled !== null && (toggled ? actionButton("uncordon", "Uncordon", PlayIcon) : actionButton("cordon", "Cordon", PauseIcon))}
        {isNode && (
          <Tip label={readOnly ? PRODUCTION_TIP : "Cordon and evict its pods"}>
            <span>
              <Button variant="ghost" size="xs" disabled={readOnly} onClick={() => setDraining(true)}>
                <ArrowDownToLineIcon /> Drain
              </Button>
            </span>
          </Tip>
        )}
        {isCronJob && actionButton("trigger", "Run now", PlayIcon)}
        {isCronJob && toggled !== null && (toggled ? actionButton("resume", "Resume", PlayIcon) : actionButton("suspend", "Suspend", PauseIcon))}
        {forwardable && (
          <Tip label={readOnly ? PRODUCTION_TIP : "Forward a local port to it"}>
            <span>
              <Button variant="ghost" size="xs" disabled={readOnly} onClick={() => setForwarding(true)}>
                <ArrowRightLeftIcon /> Forward
              </Button>
            </span>
          </Tip>
        )}
        {pluginActions.length > 0 && (
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button variant="ghost" size="xs">
                <PuzzleIcon /> Plugins
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="end">
              {pluginActions.map((a) => (
                <DropdownMenuItem key={a.plugin + a.id} disabled={a.write && readOnly} onSelect={() => setPluginRun(a)}>
                  {a.title}
                  <span className="ml-auto pl-3 text-[10px] text-muted-foreground">{a.plugin}</span>
                </DropdownMenuItem>
              ))}
            </DropdownMenuContent>
          </DropdownMenu>
        )}
        {actionButton("delete", "Delete", Trash2Icon)}
        <Tip label="Close (Esc)">
          <Button variant="ghost" size="icon-sm" onClick={props.onClose}>
            <XIcon />
          </Button>
        </Tip>
      </div>
      {forwarding && (
        <PortForwardDialog
          conn={props.conn}
          kind={target.kind as "Pod" | "Service"}
          resource={target.resource}
          namespace={target.namespace}
          name={target.name}
          onClose={() => setForwarding(false)}
        />
      )}
      {pluginRun && <PluginActionDialog action={pluginRun} objRef={ref} kind={target.kind} onClose={() => setPluginRun(null)} onDone={() => setVersion((v) => v + 1)} />}
      {draining && <DrainDialog objRef={ref} onClose={() => setDraining(false)} onDone={() => setVersion((v) => v + 1)} />}
      {action && (
        <ObjectActionDialog
          action={action}
          objRef={ref}
          kind={target.kind}
          onClose={() => setAction(null)}
          onDone={(a) => {
            if (a === "delete") {
              setAction(null);
              props.onDeleted();
            } else setVersion((v) => v + 1);
          }}
        />
      )}
      <Tabs value={tab} onValueChange={setTab} className="min-h-0 flex-1 gap-0">
        <div className="shrink-0 px-3 pt-2">
          <TabsList>
            <TabsTrigger value="overview">Overview</TabsTrigger>
            <TabsTrigger value="yaml">YAML</TabsTrigger>
            <TabsTrigger value="events">Events</TabsTrigger>
            {isPod && <TabsTrigger value="logs">Logs</TabsTrigger>}
            {hasShell && (
              <TabsTrigger value="shell" disabled={readOnly} title={readOnly ? PRODUCTION_TIP : undefined}>
                Shell
              </TabsTrigger>
            )}
          </TabsList>
        </div>
        <TabsContent value="overview" className="min-h-0">
          <ObjectDetails objRef={ref} version={props.version + version} onOpen={props.onOpen} />
        </TabsContent>
        <TabsContent value="yaml" className="min-h-0">
          <YamlView objRef={ref} kind={target.kind} readOnly={readOnly} version={version} />
        </TabsContent>
        <TabsContent value="events" className="min-h-0">
          <EventsView objRef={ref} />
        </TabsContent>
        {isPod && (
          <TabsContent value="logs" className="min-h-0">
            <LogsView conn={props.conn} namespace={target.namespace} pod={target.name} />
          </TabsContent>
        )}
        {hasShell && !readOnly && (
          // mounted once opened and kept while switching tabs, so the session survives
          <TabsContent value="shell" forceMount hidden={tab !== "shell"} className="min-h-0 data-[state=inactive]:hidden">
            {(tab === "shell" || shellOpened) &&
              (isNode ? <NodeTerminal conn={props.conn} node={target.name} /> : <TerminalView conn={props.conn} namespace={target.namespace} pod={target.name} />)}
          </TabsContent>
        )}
      </Tabs>
    </div>
  );
}

function YamlView({ objRef, kind, readOnly, version }: { objRef: ObjectRef; kind: string; readOnly: boolean; version: number }) {
  const [yaml, setYaml] = useState("");
  const [error, setError] = useState("");
  const [showSecrets, setShowSecrets] = useState(false);
  const [confirming, setConfirming] = useState(false);
  // editing: the YAML being edited and the one it started from
  const [draft, setDraft] = useState<{ original: string; text: string } | null>(null);
  const [preview, setPreview] = useState<Change | null>(null);
  const [saved, setSaved] = useState<Change | null>(null);
  const [busy, setBusy] = useState(false);
  const masked = kind === "Secret" && !showSecrets;
  const edit = async (dryRun: boolean) => {
    if (!draft) return;
    setBusy(true);
    setError("");
    try {
      const ch = await BrowseService.Edit(objRef, draft.original, draft.text, dryRun);
      if (dryRun) setPreview(ch);
      else {
        setDraft(null);
        setPreview(null);
        setSaved(ch);
        await load(showSecrets);
      }
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };
  const load = async (show: boolean) => {
    try {
      setYaml(await BrowseService.YAML(objRef, show));
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    }
  };
  useEffect(() => {
    if (!draft) void load(showSecrets);
  }, [objRef.conn_id, objRef.resource, objRef.namespace, objRef.name, showSecrets, version]); // eslint-disable-line react-hooks/exhaustive-deps

  if (draft) {
    return (
      <div className="flex h-full min-h-0 flex-col">
        <div className="flex shrink-0 items-center gap-2 px-3 py-2">
          <span className="text-xs text-muted-foreground">Editing. Only the fields you change are sent; preview shows the result.</span>
          <div className="flex-1" />
          <Button
            variant="ghost"
            size="xs"
            onClick={() => {
              setDraft(null);
              setPreview(null);
              setError("");
            }}
          >
            Cancel
          </Button>
          <Button variant="outline" size="xs" disabled={busy} onClick={() => void edit(true)}>
            Preview
          </Button>
          <Button size="xs" disabled={busy || !preview || preview.action === "unchanged"} onClick={() => void edit(false)}>
            Apply
          </Button>
        </div>
        {error && <Notice kind="error" className="mx-3 mb-2">{error}</Notice>}
        <div className="flex min-h-0 flex-1 border-t">
          <Textarea
            className="min-h-0 flex-1 resize-none rounded-none border-0 px-4 py-3 leading-relaxed shadow-none focus-visible:ring-0"
            value={draft.text}
            onChange={(e) => {
              setDraft({ ...draft, text: e.target.value });
              setPreview(null);
            }}
          />
          {preview && (
            <div className="w-1/2 shrink-0 overflow-auto border-l p-3">
              {preview.action === "unchanged" ? <p className="text-sm text-muted-foreground">No changes.</p> : <ChangeList changes={[preview]} />}
            </div>
          )}
        </div>
      </div>
    );
  }

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 items-center gap-2 px-3 py-2">
        <Button variant="ghost" size="xs" onClick={() => void load(showSecrets)}>
          <RefreshCwIcon /> Reload
        </Button>
        <Tip label={readOnly ? PRODUCTION_TIP : masked ? "Show the values to edit a Secret" : "Edit the YAML"}>
          <span>
            <Button
              variant="ghost"
              size="xs"
              disabled={readOnly || masked || !yaml}
              onClick={() => {
                setSaved(null);
                setDraft({ original: yaml, text: yaml });
              }}
            >
              <PencilIcon /> Edit
            </Button>
          </span>
        </Tip>
        {kind === "Secret" && !showSecrets && (
          <Button variant="ghost" size="xs" onClick={() => setConfirming(true)}>
            <EyeIcon /> Show values
          </Button>
        )}
        <span className="text-xs text-muted-foreground">managedFields hidden{kind === "Secret" && !showSecrets ? "; values masked" : ""}</span>
      </div>
      {error && <Notice kind="error" className="mx-3">{error}</Notice>}
      {saved && (
        <Notice kind="success" className="mx-3 mb-2">
          {saved.action === "unchanged" ? "Nothing changed." : "Saved."}
        </Notice>
      )}
      <pre className="selectable min-h-0 flex-1 overflow-auto border-t bg-muted/30 px-4 py-3 font-mono text-xs leading-relaxed [font-variant-ligatures:none]">{yaml}</pre>
      {confirming && (
        <Dialog open onOpenChange={(o) => !o && setConfirming(false)}>
          <DialogContent showClose={false}>
            <DialogHeader>
              <DialogTitle>Show Secret values?</DialogTitle>
              <DialogDescription>The decoded values will be on screen. Make sure nobody is looking over your shoulder or sharing your screen.</DialogDescription>
            </DialogHeader>
            <DialogFooter>
              <Button variant="outline" onClick={() => setConfirming(false)}>
                Cancel
              </Button>
              <Button
                onClick={() => {
                  setConfirming(false);
                  setShowSecrets(true);
                }}
              >
                Show values
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}
    </div>
  );
}

function EventsView({ objRef }: { objRef: ObjectRef }) {
  const [events, setEvents] = useState<EventView[] | null>(null);
  const [error, setError] = useState("");
  const load = async () => {
    try {
      setEvents((await BrowseService.Events(objRef)) ?? []);
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    }
  };
  useEffect(() => {
    void load();
  }, [objRef.conn_id, objRef.resource, objRef.namespace, objRef.name]); // eslint-disable-line react-hooks/exhaustive-deps

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 items-center px-3 py-2">
        <Button variant="ghost" size="xs" onClick={() => void load()}>
          <RefreshCwIcon /> Reload
        </Button>
      </div>
      {error && <Notice kind="error" className="mx-3">{error}</Notice>}
      <div className="min-h-0 flex-1 overflow-auto border-t">
        {events && events.length === 0 && <p className="p-6 text-center text-muted-foreground">No events.</p>}
        {events && events.length > 0 && (
          <table className="w-full text-sm">
            <thead className="sticky top-0 bg-background text-left text-xs text-muted-foreground shadow-[0_1px_0_var(--border)]">
              <tr>
                {["Last seen", "Type", "Reason", "Count", "From", "Message"].map((h) => (
                  <th key={h} className="px-3 py-2 font-medium whitespace-nowrap">
                    {h}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {events.map((e, i) => (
                <tr key={i} className="border-b border-border/60 align-top">
                  <td className="px-3 py-1.5 whitespace-nowrap text-muted-foreground">{e.age}</td>
                  <td className={cn("px-3 py-1.5", e.type === "Warning" && "text-warning")}>{e.type}</td>
                  <td className="px-3 py-1.5 font-medium whitespace-nowrap">{e.reason}</td>
                  <td className="px-3 py-1.5">{e.count}</td>
                  <td className="px-3 py-1.5 whitespace-nowrap text-muted-foreground">{e.source}</td>
                  <td className="selectable px-3 py-1.5">{e.message}</td>
                </tr>
              ))}
            </tbody>
          </table>
        )}
      </div>
    </div>
  );
}

const MAX_LOG_CHARS = 2_000_000; // keep the view responsive on chatty pods
const ALL_CONTAINERS = "__all__";

function LogsView({ conn, namespace, pod }: { conn: ConnectionView; namespace: string; pod: string }) {
  const [containers, setContainers] = useState<ContainerInfo[]>([]);
  const [container, setContainer] = useState("");
  const [previous, setPrevious] = useState(false);
  const [timestamps, setTimestamps] = useState(false);
  const [following, setFollowing] = useState(true);
  const [text, setText] = useState("");
  const [query, setQuery] = useState("");
  const [error, setError] = useState("");
  const [saved, setSaved] = useState("");
  const [running, setRunning] = useState(false);
  const pre = useRef<HTMLPreElement>(null);
  const stick = useRef(true);
  const all = container === ALL_CONTAINERS;
  const options = { conn_id: conn.id, namespace, pod, container: all ? "" : container, all_containers: all, previous, timestamps, tail: 500 };

  useEffect(() => {
    BrowseService.Containers(conn.id, namespace, pod)
      .then((list) => {
        const all = list ?? [];
        setContainers(all);
        // default to the first regular container, not an init container or a trailing sidecar
        setContainer((c) => c || all.find((x) => !x.init)?.name || all[0]?.name || "");
      })
      .catch((e) => setError(errorMessage(e)));
  }, [conn.id, namespace, pod]);

  useEffect(() => {
    if (!container || !following) return;
    const stream = newOpId("logs");
    setText("");
    setError("");
    setRunning(true);
    const off = onLog(stream, (e) => {
      if (e.text) setText((t) => (t + e.text).slice(-MAX_LOG_CHARS));
      if (e.error) setError(e.error);
      if (e.done) setRunning(false);
    });
    BrowseService.FollowLogs(stream, options).catch((e) => {
      setError(errorMessage(e));
      setRunning(false);
    });
    return () => {
      off();
      void BrowseService.StopStream(stream);
      setRunning(false);
    };
  }, [conn.id, namespace, pod, container, previous, timestamps, following]); // eslint-disable-line react-hooks/exhaustive-deps

  // the lines matching the search, or everything
  const q = query.trim().toLowerCase();
  const shown = q ? text.split("\n").filter((l) => l.toLowerCase().includes(q)) : null;

  // keep scrolled to the bottom unless the user scrolled up
  useEffect(() => {
    const el = pre.current;
    if (el && stick.current) el.scrollTop = el.scrollHeight;
  }, [text, query]);

  const save = async () => {
    setSaved("");
    try {
      const path = await BrowseService.SaveLogs(options);
      if (path) setSaved(path);
    } catch (e) {
      setError(errorMessage(e));
    }
  };

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 flex-wrap items-center gap-3 px-3 py-2">
        <Select value={container} onValueChange={setContainer}>
          <SelectTrigger className="h-8 w-48">
            <SelectValue placeholder="container" />
          </SelectTrigger>
          <SelectContent>
            {containers.length > 1 && <SelectItem value={ALL_CONTAINERS}>All containers</SelectItem>}
            {containers.map((c) => (
              <SelectItem key={c.name} value={c.name}>
                {c.name}
                {c.init ? " (init)" : ""}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <Label className="font-normal">
          <Checkbox checked={previous} onCheckedChange={(v) => setPrevious(v === true)} />
          Previous
        </Label>
        <Label className="font-normal">
          <Checkbox checked={timestamps} onCheckedChange={(v) => setTimestamps(v === true)} />
          Timestamps
        </Label>
        <div className="flex h-8 items-center gap-1.5 rounded-md border px-2">
          <SearchIcon className="size-3.5 text-muted-foreground" />
          <input className="w-32 bg-transparent text-sm outline-none" placeholder="Search" value={query} onChange={(e) => setQuery(e.target.value)} />
          {shown && <span className="text-xs whitespace-nowrap text-muted-foreground">{shown.length} lines</span>}
        </div>
        <Button variant="ghost" size="xs" onClick={() => setFollowing((f) => !f)}>
          {following ? <PauseIcon /> : <PlayIcon />} {following ? "Pause" : "Resume"}
        </Button>
        <Tip label="Save the whole log to a file">
          <Button variant="ghost" size="xs" onClick={() => void save()}>
            <DownloadIcon /> Save
          </Button>
        </Tip>
        {running && (
          <span className="flex items-center gap-1 text-xs text-success">
            <LoaderCircleIcon className="size-3 animate-spin" /> following
          </span>
        )}
      </div>
      {error && <Notice kind="error" className="mx-3">{error}</Notice>}
      {saved && <Notice kind="success" className="mx-3 mb-2">Saved to {saved}</Notice>}
      <pre
        ref={pre}
        onScroll={(e) => {
          const el = e.currentTarget;
          stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 40;
        }}
        className="selectable min-h-0 flex-1 overflow-auto border-t bg-terminal px-4 py-3 font-mono text-xs leading-relaxed whitespace-pre-wrap text-terminal-foreground [font-variant-ligatures:none]"
      >
        {shown ? <Highlighted lines={shown} query={q} /> : text || (running ? "" : "(no log lines)")}
      </pre>
    </div>
  );
}

/** Lines with the matches of query marked. */
function Highlighted({ lines, query }: { lines: string[]; query: string }) {
  return (
    <>
      {lines.map((line, i) => {
        const parts: ReactNode[] = [];
        const lower = line.toLowerCase();
        let at = 0;
        for (let j = lower.indexOf(query); j >= 0; j = lower.indexOf(query, j + query.length)) {
          parts.push(line.slice(at, j), <mark key={j} className="rounded-sm bg-warning/60 text-background">{line.slice(j, j + query.length)}</mark>);
          at = j + query.length;
        }
        parts.push(line.slice(at));
        return <div key={i}>{parts}</div>;
      })}
    </>
  );
}
