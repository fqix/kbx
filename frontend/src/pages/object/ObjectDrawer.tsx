// The details drawer: slides in from the right over a list or the overview
// page and shows one object (overview, YAML, events and, for pods and workloads, logs) with
// scale, restart, port forward, file transfer, a shell in the terminal panel and delete where they apply. Links to other objects push them
// on a stack, so Back returns to the previous one.
import { useCallback, useEffect, useRef, useState, useSyncExternalStore, type PointerEvent as ReactPointerEvent, type ReactNode } from "react";
import { BugIcon, StethoscopeIcon, ChevronDownIcon, ArrowDownToLineIcon, ArrowLeftIcon, ArrowRightLeftIcon, SquareTerminalIcon, PuzzleIcon, DownloadIcon, FolderSyncIcon, SearchIcon, EyeIcon, LaptopIcon, LoaderCircleIcon, PauseIcon, PencilIcon, PinIcon, PlayIcon, RefreshCwIcon, RotateCwIcon, ScalingIcon, Trash2Icon, XIcon } from "lucide-react";
import { AppService, BrowseService, PluginService, errorMessage, newOpId, onLog, type PluginAction, type Change, type ConnectionView, type ContainerInfo, type EventView, type ObjectRef, type WorkloadLogStatus } from "@/api";
import { ChangeList, Notice } from "@/components/common";
import { CopyButton } from "@/components/common/Copy";
import { DrainDialog, ObjectActionDialog, PluginActionDialog, type ObjectAction } from "@/components/dialogs/ObjectActionDialogs";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { PortForwardDialog } from "@/components/dialogs/PortForwardDialog";
import { DebugDialog } from "@/components/dialogs/DebugDialog";
import { ShowSecretsDialog } from "@/components/dialogs/ShowSecretsDialog";
import { TransferDialog } from "@/components/dialogs/TransferDialog";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { YamlEditor } from "@/components/common/YamlEditor";
import { Tip } from "@/components/ui/tooltip";
import { useT } from "@/i18n";
import { useIntercepts } from "@/components/layout/Intercepts";
import { useTerminals } from "@/components/layout/TerminalPanel";
import { useAnnounceObject } from "@/utils/openObject";
import { cn } from "@/utils";
import { groupOfResource, targetKey, type ObjectTarget } from "@/utils/k8s";
import { ObjectDetails } from "./details";
import { RolloutView } from "./RolloutView";
import { DiagnoseDialog } from "./DiagnoseDialog";
import { isReadOnly, readOnlyReason } from "@/utils/connection";
import { interceptOf } from "@/utils/intercept";

export const SCALABLE = ["Deployment", "StatefulSet", "ReplicaSet", "ReplicationController"];
export const RESTARTABLE = ["Deployment", "StatefulSet", "DaemonSet"];
/** The API groups of the workloads whose pods' logs can be followed together. */
const LOG_WORKLOADS: Record<string, string> = { Deployment: "apps", StatefulSet: "apps", DaemonSet: "apps", ReplicaSet: "apps", ReplicationController: "", Job: "batch" };
/** Whether an object has logs. The group matters: Volcano has a Job of its own. */
export const hasLogs = (kind: string, resource: string) => kind === "Pod" || LOG_WORKLOADS[kind] === groupOfResource(resource);
/** The API groups of the kinds the backend diagnoses besides those with logs (kube.CanDiagnose). */
const DIAGNOSED: Record<string, string> = { CronJob: "batch", Service: "", Ingress: "networking.k8s.io", PersistentVolumeClaim: "" };
export const canDiagnose = (kind: string, resource: string) =>
  (hasLogs(kind, resource) && kind !== "ReplicationController") || DIAGNOSED[kind] === groupOfResource(resource);

const WIDTH_KEY = "theseus.drawer.width";
const MIN_WIDTH = 420;
const MIN_CONTENT = 240; // of the page beside the drawer

// Whether drawers stay open on a click elsewhere: one setting for all of them, remembered.
const PIN_KEY = "theseus.drawer.pinned";
const pinListeners = new Set<() => void>();
const isPinned = () => localStorage.getItem(PIN_KEY) === "1";

function setPinned(on: boolean) {
  localStorage.setItem(PIN_KEY, on ? "1" : "0");
  pinListeners.forEach((l) => l());
}

function usePinned(): boolean {
  return useSyncExternalStore((l) => {
    pinListeners.add(l);
    return () => pinListeners.delete(l);
  }, isPinned);
}

/** The pin in a drawer's header. */
export function DrawerPin() {
  const t = useT();
  const pinned = usePinned();
  return (
    <Tip label={pinned ? t("object.unpin") : t("object.pin")}>
      <Button
        variant="ghost"
        size="icon-sm"
        aria-label={t("object.pin")}
        aria-pressed={pinned}
        className={cn(pinned && "bg-primary/12 text-primary hover:bg-primary/18 hover:text-primary")}
        onClick={() => setPinned(!pinned)}
      >
        <PinIcon />
      </Button>
    </Tip>
  );
}

/** Whether a click there closes an unpinned drawer: in the page or the sidebar, but not on what opens another object. */
function closesDrawer(target: EventTarget | null): boolean {
  return target instanceof Element && !!target.closest("[data-closes-drawer]") && !target.closest("[data-keeps-drawer]");
}

/**
 * The drawer frame: beside the page's content, at the right of its (flex row)
 * parent, or over it with overlay (over another drawer) or when the page is too
 * narrow for both. Resizable by its left edge (the width is remembered), closed
 * by Escape and, unless pinned, by a click elsewhere in the page or the sidebar.
 */
export function DrawerShell(props: { onClose: () => void; overlay?: boolean; children: ReactNode }) {
  const { onClose } = props;
  const [width, setWidth] = useState(() => Number(localStorage.getItem(WIDTH_KEY)) || 560);
  const aside = useRef<HTMLElement>(null);
  // the parent's width: below room for both, the drawer covers the content
  const [room, setRoom] = useState(Infinity);
  useEffect(() => {
    const parent = aside.current?.parentElement;
    if (!parent) return;
    const ro = new ResizeObserver(() => setRoom(parent.clientWidth));
    ro.observe(parent);
    return () => ro.disconnect();
  }, []);
  const over = props.overlay || room < MIN_WIDTH + MIN_CONTENT;
  const shown = Math.max(Math.min(width, over ? room : room - MIN_CONTENT), Math.min(MIN_WIDTH, room));

  // Escape closes, unless a dialog or a text field has the key
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== "Escape" || e.defaultPrevented || document.querySelector("[role=dialog]")) return;
      const el = e.target as HTMLElement | null;
      if (el && (el.tagName === "INPUT" || el.tagName === "TEXTAREA" || el.isContentEditable || el.closest(".xterm, .monaco-editor"))) return;
      onClose();
    };
    window.addEventListener("keydown", onKey);
    return () => window.removeEventListener("keydown", onKey);
  }, [onClose]);

  // A click elsewhere closes, unless pinned or an edit would be lost. The press
  // counts too: selecting text out of the drawer ends in a click on the page.
  const pinned = usePinned();
  const pressed = useRef(false);
  useEffect(() => {
    if (pinned) return;
    const onDown = (e: PointerEvent) => {
      pressed.current = e.button === 0 && closesDrawer(e.target);
    };
    const onClick = (e: MouseEvent) => {
      if (pressed.current && closesDrawer(e.target) && !aside.current?.querySelector("[data-unsaved]")) onClose();
      pressed.current = false;
    };
    window.addEventListener("pointerdown", onDown, true);
    window.addEventListener("click", onClick, true);
    return () => {
      window.removeEventListener("pointerdown", onDown, true);
      window.removeEventListener("click", onClick, true);
    };
  }, [onClose, pinned]);

  const startResize = (e: ReactPointerEvent) => {
    e.preventDefault();
    const parent = aside.current?.parentElement;
    const right = parent?.getBoundingClientRect().right ?? window.innerWidth;
    const maxWidth = (parent?.clientWidth ?? window.innerWidth) - MIN_CONTENT;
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
    <aside
      ref={aside}
      data-keeps-drawer
      className={cn(
        "z-20 flex min-w-0 shrink-0 flex-col border-l border-border/85 bg-background",
        over ? "absolute inset-y-0 right-0 shadow-[-20px_0_48px_-16px_rgb(0_0_0/0.26)]" : "relative",
      )}
      style={{ width: shown }}
    >
      <div
        className="absolute inset-y-0 -left-0.5 z-10 w-1.5 cursor-col-resize transition-colors hover:bg-primary/35"
        onPointerDown={startResize}
      />
      {props.children}
    </aside>
  );
}

/**
 * Shows the last object of stack; onNavigate replaces the stack ([] closes the
 * drawer). version is bumped by the page when the list behind changed, so the
 * overview stays current.
 */
export function ObjectDrawer(props: { conn: ConnectionView; stack: ObjectTarget[]; version: number; overlay?: boolean; onNavigate: (stack: ObjectTarget[]) => void }) {
  const { stack, onNavigate } = props;
  const target = stack[stack.length - 1];
  const close = useCallback(() => onNavigate([]), [onNavigate]);
  useAnnounceObject(props.conn.id, target);
  if (!target) return null;
  return (
    <DrawerShell onClose={close} overlay={props.overlay}>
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
  const t = useT();
  const { target } = props;
  const ref: ObjectRef = { conn_id: props.conn.id, resource: target.resource, namespace: target.namespace, name: target.name };
  const isPod = target.kind === "Pod";
  const isNode = target.kind === "Node";
  const isCronJob = target.kind === "CronJob";
  const hasShell = isPod || isNode;
  const readOnly = isReadOnly(props.conn);
  const logs = hasLogs(target.kind, target.resource);
  const rollable = RESTARTABLE.includes(target.kind); // the kinds with a rollout history
  const unavailable = target.tab === "logs" && !logs;
  const [tab, setTab] = useState<string>(unavailable ? "overview" : (target.tab ?? "overview"));
  const [forwarding, setForwarding] = useState(false);
  const [transferring, setTransferring] = useState(false);
  const [debugging, setDebugging] = useState(false);
  const [diagnosing, setDiagnosing] = useState(false);
  const terminals = useTerminals();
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
  // a node shell can run any of the images in the settings
  const [shellImages, setShellImages] = useState<string[]>([]);
  useEffect(() => {
    if (isNode)
      AppService.Settings()
        .then((s) => setShellImages(s.shell_images ?? []))
        .catch(() => setShellImages([]));
  }, [isNode]);
  // nodes and CronJobs offer actions by state: cordon or uncordon, suspend or resume
  const [toggled, setToggled] = useState<boolean | null>(null);
  useEffect(() => {
    if (!isNode && !isCronJob) return;
    BrowseService.Object(ref)
      .then((o) => setToggled(!!(o?.spec as Record<string, unknown> | undefined)?.[isNode ? "unschedulable" : "suspend"]))
      .catch(() => setToggled(null));
  }, [props.conn.id, target.resource, target.namespace, target.name, props.version, version]); // eslint-disable-line react-hooks/exhaustive-deps
  const actionButton = (a: ObjectAction, label: string, Icon: typeof RotateCwIcon) => (
    <Tip label={readOnly ? readOnlyReason(props.conn) : label}>
      <span>
        <Button variant="ghost" size="xs" disabled={readOnly} onClick={() => setAction(a)}>
          <Icon /> {label}
        </Button>
      </span>
    </Tip>
  );
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 items-start gap-2 border-b border-border/75 bg-muted/20 px-3.5 py-2">
        {/* the actions wrap below the name when narrow; Close stays in the corner */}
        <div className="flex min-h-7 min-w-0 flex-1 flex-wrap items-center gap-2">
          {props.onBack && (
            <Tip label={t("object.back")}>
              <Button variant="ghost" size="icon-sm" aria-label={t("object.back")} onClick={props.onBack}>
                <ArrowLeftIcon />
              </Button>
            </Tip>
          )}
          <Badge variant="primary">{target.kind}</Badge>
          <span className="flex min-w-0 items-center gap-1">
            <span className="selectable min-w-0 truncate text-[13.5px] font-semibold tracking-tight" title={target.name}>
              {target.name}
            </span>
            <CopyButton value={target.name} />
          </span>
          {target.namespace && <span className="shrink-0 text-xs text-muted-foreground">{t("object.inNamespace", { namespace: target.namespace })}</span>}
          <div className="flex-1" />
          {SCALABLE.includes(target.kind) && actionButton("scale", t("object.actions.scale"), ScalingIcon)}
          {RESTARTABLE.includes(target.kind) && actionButton("restart", t("object.actions.restart"), RotateCwIcon)}
          {isNode && toggled !== null && (toggled ? actionButton("uncordon", t("object.actions.uncordon"), PlayIcon) : actionButton("cordon", t("object.actions.cordon"), PauseIcon))}
          {isNode && (
            <Tip label={readOnly ? readOnlyReason(props.conn) : t("object.actions.drainTip")}>
              <span>
                <Button variant="ghost" size="xs" disabled={readOnly} onClick={() => setDraining(true)}>
                  <ArrowDownToLineIcon /> {t("object.actions.drain")}
                </Button>
              </span>
            </Tip>
          )}
          {canDiagnose(target.kind, target.resource) && (
            <Button variant="ghost" size="xs" onClick={() => setDiagnosing(true)}>
              <StethoscopeIcon /> {t("object.diagnose.button")}
            </Button>
          )}
          {isCronJob && actionButton("trigger", t("object.actions.runNow"), PlayIcon)}
          {isCronJob && toggled !== null && (toggled ? actionButton("resume", t("object.actions.resume"), PlayIcon) : actionButton("suspend", t("object.actions.suspend"), PauseIcon))}
          {hasShell && (
            <Tip label={readOnly ? readOnlyReason(props.conn) : isNode ? t("object.actions.nodeShellTip") : t("object.actions.podShellTip")}>
              <span>
                {isNode && shellImages.length > 1 ? (
                  // with several images, the button asks which to run
                  <DropdownMenu>
                    <DropdownMenuTrigger asChild>
                      <Button variant="ghost" size="xs" disabled={readOnly}>
                        <SquareTerminalIcon /> {t("object.actions.shell")}
                        <ChevronDownIcon className="text-muted-foreground" />
                      </Button>
                    </DropdownMenuTrigger>
                    <DropdownMenuContent align="end">
                      {shellImages.map((img, i) => (
                        <DropdownMenuItem key={img} onSelect={() => terminals.openNodeShell(props.conn, target.name, i === 0 ? undefined : img)}>
                          <span className="font-mono text-xs">{img}</span>
                          {i === 0 && <span className="ml-auto pl-3 text-[10px] text-muted-foreground">{t("settings.general.defaultImage")}</span>}
                        </DropdownMenuItem>
                      ))}
                    </DropdownMenuContent>
                  </DropdownMenu>
                ) : (
                  <Button
                    variant="ghost"
                    size="xs"
                    disabled={readOnly}
                    onClick={() => (isNode ? terminals.openNodeShell(props.conn, target.name) : terminals.openPodShell(props.conn, target.namespace, target.name))}
                  >
                    <SquareTerminalIcon /> {t("object.actions.shell")}
                  </Button>
                )}
              </span>
            </Tip>
          )}
          {isPod && (
            <Tip label={readOnly ? readOnlyReason(props.conn) : t("object.actions.debugTip")}>
              <span>
                <Button variant="ghost" size="xs" disabled={readOnly} onClick={() => setDebugging(true)}>
                  <BugIcon /> {t("object.actions.debug")}
                </Button>
              </span>
            </Tip>
          )}
          {isPod && (
            <Tip label={readOnly ? readOnlyReason(props.conn) : t("object.actions.filesTip")}>
              <span>
                <Button variant="ghost" size="xs" disabled={readOnly} onClick={() => setTransferring(true)}>
                  <FolderSyncIcon /> {t("object.actions.files")}
                </Button>
              </span>
            </Tip>
          )}
          {forwardable && (
            <Tip label={readOnly ? readOnlyReason(props.conn) : t("object.actions.forwardTip")}>
              <span>
                <Button variant="ghost" size="xs" disabled={readOnly} onClick={() => setForwarding(true)}>
                  <ArrowRightLeftIcon /> {t("object.actions.forward")}
                </Button>
              </span>
            </Tip>
          )}
          {target.kind === "Service" && <InterceptButton conn={props.conn} namespace={target.namespace} service={target.name} />}
          {pluginActions.length > 0 && (
            <DropdownMenu>
              <DropdownMenuTrigger asChild>
                <Button variant="ghost" size="xs">
                  <PuzzleIcon /> {t("object.plugins")}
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
          {actionButton("delete", t("common.delete"), Trash2Icon)}
        </div>
        <DrawerPin />
        <Tip label={t("object.closeEsc")}>
          <Button variant="ghost" size="icon-sm" aria-label={t("common.close")} onClick={props.onClose}>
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
      {diagnosing && <DiagnoseDialog conn={props.conn} objRef={ref} kind={target.kind} onClose={() => setDiagnosing(false)} />}
      {debugging && <DebugDialog conn={props.conn} namespace={target.namespace} pod={target.name} onClose={() => setDebugging(false)} />}
      {transferring && <TransferDialog conn={props.conn} namespace={target.namespace} pod={target.name} onClose={() => setTransferring(false)} />}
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
            <TabsTrigger value="overview">{t("object.tabs.overview")}</TabsTrigger>
            <TabsTrigger value="yaml">{t("object.tabs.yaml")}</TabsTrigger>
            <TabsTrigger value="events">{t("object.tabs.events")}</TabsTrigger>
            {logs && <TabsTrigger value="logs">{t("object.tabs.logs")}</TabsTrigger>}
            {rollable && <TabsTrigger value="history">{t("object.tabs.history")}</TabsTrigger>}
          </TabsList>
        </div>
        <TabsContent value="overview" className="min-h-0">
          <ObjectDetails objRef={ref} version={props.version + version} onOpen={props.onOpen} />
        </TabsContent>
        <TabsContent value="yaml" className="min-h-0">
          <YamlView objRef={ref} kind={target.kind} readOnly={readOnly ? readOnlyReason(props.conn) : ""} version={version} />
        </TabsContent>
        <TabsContent value="events" className="min-h-0">
          <EventsView objRef={ref} />
        </TabsContent>
        {logs && (
          <TabsContent value="logs" className="min-h-0">
            <LogsView conn={props.conn} target={target} />
          </TabsContent>
        )}
        {rollable && (
          <TabsContent value="history" className="min-h-0">
            <RolloutView objRef={ref} kind={target.kind} readOnly={readOnly ? readOnlyReason(props.conn) : ""} version={props.version + version} onDone={() => setVersion((v) => v + 1)} />
          </TabsContent>
        )}
      </Tabs>
    </div>
  );
}

/** Sends the requests to a Service to this computer, or stops that. */
function InterceptButton({ conn, namespace, service }: { conn: ConnectionView; namespace: string; service: string }) {
  const t = useT();
  const { list, start, stop } = useIntercepts();
  const mine = interceptOf(list, conn.id, namespace, service);
  const readOnly = isReadOnly(conn);
  return (
    <Tip label={readOnly ? readOnlyReason(conn) : t(mine ? "intercept.stopAction" : "intercept.actionTip")}>
      <span>
        <Button variant="ghost" size="xs" disabled={(readOnly && !mine) || mine?.state === "stopping"} onClick={() => (mine ? stop(mine.id) : start(conn, namespace, service))}>
          <LaptopIcon /> {t(mine ? "intercept.panel.stop" : "intercept.actionShort")}
        </Button>
      </span>
    </Tip>
  );
}

function YamlView({ objRef, kind, readOnly, version }: { objRef: ObjectRef; kind: string; readOnly: string /* why, or "" */; version: number }) {
  const t = useT();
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
      <div className="flex h-full min-h-0 flex-col" data-unsaved={draft.text !== draft.original || undefined}>
        <div className="flex shrink-0 items-center gap-2 px-3 py-2">
          <span className="text-xs text-muted-foreground">{t("object.yaml.editingHint")}</span>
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
            {t("common.cancel")}
          </Button>
          <Button variant="outline" size="xs" disabled={busy} onClick={() => void edit(true)}>
            {t("common.preview")}
          </Button>
          <Button size="xs" disabled={busy || !preview || preview.action === "unchanged"} onClick={() => void edit(false)}>
            {t("common.apply")}
          </Button>
        </div>
        {error && <Notice kind="error" className="mx-3 mb-2">{error}</Notice>}
        <div className="flex min-h-0 flex-1 border-t">
          <YamlEditor
            className="flex-1"
            value={draft.text}
            connId={objRef.conn_id}
            onChange={(text) => {
              setDraft((d) => d && { ...d, text });
              setPreview(null);
            }}
          />
          {preview && (
            <div className="w-1/2 shrink-0 overflow-auto border-l p-3">
              {preview.action === "unchanged" ? <p className="text-sm text-muted-foreground">{t("object.yaml.noChanges")}</p> : <ChangeList changes={[preview]} />}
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
          <RefreshCwIcon /> {t("common.reload")}
        </Button>
        <Tip label={readOnly ? readOnly : masked ? t("object.yaml.showToEdit") : t("object.yaml.editTip")}>
          <span>
            <Button
              variant="ghost"
              size="xs"
              disabled={!!readOnly || masked || !yaml}
              onClick={() => {
                setSaved(null);
                setDraft({ original: yaml, text: yaml });
              }}
            >
              <PencilIcon /> {t("common.edit")}
            </Button>
          </span>
        </Tip>
        {kind === "Secret" && !showSecrets && (
          <Button variant="ghost" size="xs" onClick={() => setConfirming(true)}>
            <EyeIcon /> {t("object.yaml.showValues")}
          </Button>
        )}
        <span className="text-xs text-muted-foreground">{kind === "Secret" && !showSecrets ? t("object.yaml.managedFieldsHiddenMasked") : t("object.yaml.managedFieldsHidden")}</span>
      </div>
      {error && <Notice kind="error" className="mx-3">{error}</Notice>}
      {saved && (
        <Notice kind="success" className="mx-3 mb-2">
          {saved.action === "unchanged" ? t("object.yaml.nothingChanged") : t("common.saved")}
        </Notice>
      )}
      <YamlEditor className="flex-1 border-t" value={yaml} connId={objRef.conn_id} />
      {confirming && (
        <ShowSecretsDialog
          onClose={() => setConfirming(false)}
          onConfirm={() => {
            setConfirming(false);
            setShowSecrets(true);
          }}
        />
      )}
    </div>
  );
}

function EventsView({ objRef }: { objRef: ObjectRef }) {
  const t = useT();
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
          <RefreshCwIcon /> {t("common.reload")}
        </Button>
      </div>
      {error && <Notice kind="error" className="mx-3">{error}</Notice>}
      <div className="min-h-0 flex-1 overflow-auto border-t">
        {events && events.length === 0 && <p className="p-6 text-center text-muted-foreground">{t("object.events.none")}</p>}
        {events && events.length > 0 && (
          <table className="w-full text-[13px]">
            <thead className="sticky top-0 bg-muted/45 text-left text-[11px] font-semibold tracking-wider text-muted-foreground uppercase backdrop-blur-md shadow-[0_1px_0_var(--border)]">
              <tr>
                {[t("object.events.lastSeen"), t("common.type"), t("common.reason"), t("object.events.count"), t("object.events.from"), t("common.message")].map((h) => (
                  <th key={h} className="px-3 py-2 font-semibold whitespace-nowrap">
                    {h}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {events.map((e, i) => (
                <tr key={i} className="border-b border-border/50 align-top transition-colors hover:bg-primary/[0.04] dark:hover:bg-white/[0.03]">
                  <td className="px-3 py-2 whitespace-nowrap text-muted-foreground">{e.age}</td>
                  <td className="px-3 py-2">
                    {e.type === "Warning" ? <Badge variant="warning">{e.type}</Badge> : <Badge variant="secondary">{e.type}</Badge>}
                  </td>
                  <td className="px-3 py-2 font-medium whitespace-nowrap">{e.reason}</td>
                  <td className="px-3 py-2 tabular-nums">{e.count}</td>
                  <td className="px-3 py-2 whitespace-nowrap text-muted-foreground">{e.source}</td>
                  <td className="selectable px-3 py-2 text-xs leading-relaxed">{e.message}</td>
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
const LOG_WRAP_KEY = "theseus.logs.wrap";
const ALL_CONTAINERS = "__all__";

/** The log of a pod, or of all pods of a workload. */
function LogsView({ conn, target }: { conn: ConnectionView; target: ObjectTarget }) {
  const { resource, namespace, name } = target;
  const isPod = target.kind === "Pod";
  const t = useT();
  const [containers, setContainers] = useState<ContainerInfo[]>([]);
  const [container, setContainer] = useState("");
  const [previous, setPrevious] = useState(false);
  const [timestamps, setTimestamps] = useState(false);
  const [wrap, setWrap] = useState(() => localStorage.getItem(LOG_WRAP_KEY) !== "0");
  const [following, setFollowing] = useState(true);
  const [text, setText] = useState("");
  const [query, setQuery] = useState("");
  const [error, setError] = useState("");
  const [saved, setSaved] = useState("");
  const [running, setRunning] = useState(false);
  const [workload, setWorkload] = useState<WorkloadLogStatus | null>(null);
  const pre = useRef<HTMLPreElement>(null);
  const stick = useRef(true);
  const all = container === ALL_CONTAINERS;
  const common = { conn_id: conn.id, namespace, container: all ? "" : container, all_containers: all, timestamps };
  const podOptions = { ...common, pod: name, previous, tail: 500 };
  const workloadOptions = { ...common, resource, name };

  useEffect(() => {
    const load = isPod ? BrowseService.Containers(conn.id, namespace, name) : templateContainers({ conn_id: conn.id, resource, namespace, name });
    load
      .then((list) => {
        const all = list ?? [];
        setContainers(all);
        // default to the first regular container, not an init container or a trailing sidecar
        setContainer((c) => c || all.find((x) => !x.init)?.name || all[0]?.name || "");
      })
      .catch((e) => setError(errorMessage(e)));
  }, [conn.id, isPod, resource, namespace, name]);

  useEffect(() => {
    if (!container || !following) return;
    const stream = newOpId("logs");
    let stopped = false;
    setText("");
    setError("");
    setWorkload(null);
    setRunning(true);
    const off = onLog(stream, (e) => {
      if (e.text) setText((prev) => (prev + e.text).slice(-MAX_LOG_CHARS));
      if (e.workload) setWorkload(e.workload);
      if (e.error) setError(e.error);
      if (e.done) setRunning(false);
    });
    const follow = isPod ? BrowseService.FollowLogs(stream, podOptions) : BrowseService.FollowWorkloadLogs(stream, workloadOptions);
    follow.catch((e) => {
      if (stopped) return; // the error belongs to a log that is no longer shown
      setError(errorMessage(e));
      setRunning(false);
    });
    return () => {
      stopped = true;
      off();
      void BrowseService.StopStream(stream);
      setRunning(false);
    };
  }, [conn.id, isPod, resource, namespace, name, container, previous, timestamps, following]); // eslint-disable-line react-hooks/exhaustive-deps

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
      const path = await (isPod ? BrowseService.SaveLogs(podOptions) : BrowseService.SaveWorkloadLogs(workloadOptions));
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
            <SelectValue placeholder={t("object.logs.container")} />
          </SelectTrigger>
          <SelectContent>
            {/* a workload's pods may have injected sidecars that its template does not list */}
            {(containers.filter((c) => !c.debug).length > 1 || !isPod) && <SelectItem value={ALL_CONTAINERS}>{t("object.logs.allContainers")}</SelectItem>}
            {containers.map((c) => (
              <SelectItem key={c.name} value={c.name}>
                {c.init ? t("object.logs.initContainer", { name: c.name }) : c.debug ? t("object.logs.debugContainer", { name: c.name }) : c.name}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        {isPod && (
          <Label className="font-normal">
            <Checkbox checked={previous} onCheckedChange={(v) => setPrevious(v === true)} />
            {t("object.logs.previous")}
          </Label>
        )}
        <Label className="font-normal">
          <Checkbox checked={timestamps} onCheckedChange={(v) => setTimestamps(v === true)} />
          {t("object.logs.timestamps")}
        </Label>
        <Label className="font-normal">
          <Checkbox
            checked={wrap}
            onCheckedChange={(v) => {
              setWrap(v === true);
              localStorage.setItem(LOG_WRAP_KEY, v === true ? "1" : "0");
            }}
          />
          {t("object.logs.wrap")}
        </Label>
        <div className="flex h-8 items-center gap-1.5 rounded-lg border border-input/90 bg-background/60 px-2.5 shadow-2xs transition-all focus-within:border-primary/60 focus-within:ring-[3px] focus-within:ring-primary/18">
          <SearchIcon className="size-3.5 shrink-0 text-muted-foreground" />
          <input spellCheck={false} autoCorrect="off" autoCapitalize="off" className="w-32 bg-transparent text-[13px] outline-none placeholder:text-muted-foreground/80" placeholder={t("object.logs.search")} value={query} onChange={(e) => setQuery(e.target.value)} />
          {shown && <span className="text-xs whitespace-nowrap text-muted-foreground">{t("object.logs.lines", { count: shown.length })}</span>}
        </div>
        <Button variant="ghost" size="xs" onClick={() => setFollowing((f) => !f)}>
          {following ? <PauseIcon /> : <PlayIcon />} {following ? t("object.logs.pause") : t("object.logs.resume")}
        </Button>
        <Tip label={t(isPod ? "object.logs.saveTip" : "object.logs.saveAllTip")}>
          <Button variant="ghost" size="xs" onClick={() => void save()}>
            <DownloadIcon /> {t("common.save")}
          </Button>
        </Tip>
        {running && (
          <span className="flex items-center gap-1.5 rounded-full border border-success/25 bg-success/10 px-2 py-0.5 text-[11px] font-medium text-success">
            <LoaderCircleIcon className="size-3 animate-spin" /> {workload ? t("object.logs.followingCount", { count: workload.following }) : t("object.logs.following")}
          </span>
        )}
      </div>
      {error && <Notice kind="error" className="mx-3">{error}</Notice>}
      {running && workload?.error && <Notice kind="warning" className="mx-3 mb-2">{t("object.logs.retrying", { error: workload.error })}</Notice>}
      {running && !!workload?.waiting && (
        <Notice kind="info" className="mx-3 mb-2">{t("object.logs.limited", { following: workload.following, total: workload.following + workload.waiting })}</Notice>
      )}
      {saved && <Notice kind="success" className="mx-3 mb-2">{t("object.logs.savedTo", { path: saved })}</Notice>}
      <pre
        ref={pre}
        onScroll={(e) => {
          const el = e.currentTarget;
          stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 40;
        }}
        className={cn(
          "selectable min-h-0 flex-1 overflow-auto border-t bg-terminal px-4 py-3 font-mono text-xs leading-relaxed text-terminal-foreground [font-variant-ligatures:none]",
          wrap ? "break-words whitespace-pre-wrap" : "whitespace-pre",
        )}
      >
        {shown ? <Highlighted lines={shown} query={q} /> : text || (!running ? t("object.logs.noLines") : workload?.following === 0 ? t("object.logs.noPods") : "")}
      </pre>
    </div>
  );
}

/** The containers in a workload's pod template, init containers first. */
async function templateContainers(ref: ObjectRef): Promise<ContainerInfo[]> {
  const obj = await BrowseService.Object(ref);
  const spec = obj?.spec?.template?.spec ?? {};
  const names = (list: { name: string }[] | undefined, init: boolean) => (list ?? []).map((c) => ({ name: c.name, init, debug: false }));
  return [...names(spec.initContainers, true), ...names(spec.containers, false)];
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
          parts.push(line.slice(at, j), <mark key={j} className="rounded-sm bg-warning/10 text-terminal-foreground ring-1 ring-warning">{line.slice(j, j + query.length)}</mark>);
          at = j + query.length;
        }
        parts.push(line.slice(at));
        return <div key={i}>{parts}</div>;
      })}
    </>
  );
}
