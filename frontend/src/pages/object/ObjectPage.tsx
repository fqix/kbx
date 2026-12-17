// One object: YAML (editable), events and, for pods, logs with live follow;
// scale, restart and delete where they apply.
import { useEffect, useRef, useState } from "react";
import { EyeIcon, LoaderCircleIcon, PauseIcon, PencilIcon, PlayIcon, RefreshCwIcon, RotateCwIcon, ScalingIcon, Trash2Icon } from "lucide-react";
import { BrowseService, errorMessage, newOpId, onLog, type Change, type ConnectionView, type ContainerInfo, type EventView, type ObjectRef } from "@/api";
import { ChangeList, Notice } from "@/components/common";
import { ObjectActionDialog, type ObjectAction } from "@/components/dialogs/ObjectActionDialogs";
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

const SCALABLE = ["Deployment", "StatefulSet", "ReplicaSet", "ReplicationController"];
const RESTARTABLE = ["Deployment", "StatefulSet", "DaemonSet"];
const PRODUCTION_TIP = "Production connections are read-only";

export function ObjectPage(props: { conn: ConnectionView; resource: string; kind: string; namespace: string; name: string; onDeleted: () => void }) {
  const ref: ObjectRef = { conn_id: props.conn.id, resource: props.resource, namespace: props.namespace, name: props.name };
  const isPod = props.kind === "Pod";
  const readOnly = !!props.conn.production;
  const [tab, setTab] = useState("yaml");
  const [action, setAction] = useState<ObjectAction | null>(null);
  const [version, setVersion] = useState(0); // bumped after a write, to reload the YAML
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
        <Badge>{props.kind}</Badge>
        <span className="font-semibold">{props.name}</span>
        {props.namespace && <span className="text-xs text-muted-foreground">in {props.namespace}</span>}
        <div className="flex-1" />
        {SCALABLE.includes(props.kind) && actionButton("scale", "Scale", ScalingIcon)}
        {RESTARTABLE.includes(props.kind) && actionButton("restart", "Restart", RotateCwIcon)}
        {actionButton("delete", "Delete", Trash2Icon)}
      </div>
      {action && (
        <ObjectActionDialog
          action={action}
          objRef={ref}
          kind={props.kind}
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
            <TabsTrigger value="yaml">YAML</TabsTrigger>
            <TabsTrigger value="events">Events</TabsTrigger>
            {isPod && <TabsTrigger value="logs">Logs</TabsTrigger>}
          </TabsList>
        </div>
        <TabsContent value="yaml" className="min-h-0">
          <YamlView objRef={ref} kind={props.kind} readOnly={readOnly} version={version} />
        </TabsContent>
        <TabsContent value="events" className="min-h-0">
          <EventsView objRef={ref} />
        </TabsContent>
        {isPod && (
          <TabsContent value="logs" className="min-h-0">
            <LogsView conn={props.conn} namespace={props.namespace} pod={props.name} />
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

function LogsView({ conn, namespace, pod }: { conn: ConnectionView; namespace: string; pod: string }) {
  const [containers, setContainers] = useState<ContainerInfo[]>([]);
  const [container, setContainer] = useState("");
  const [previous, setPrevious] = useState(false);
  const [following, setFollowing] = useState(true);
  const [text, setText] = useState("");
  const [error, setError] = useState("");
  const [running, setRunning] = useState(false);
  const pre = useRef<HTMLPreElement>(null);
  const stick = useRef(true);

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
    BrowseService.FollowLogs(stream, { conn_id: conn.id, namespace, pod, container, previous, tail: 500 }).catch((e) => {
      setError(errorMessage(e));
      setRunning(false);
    });
    return () => {
      off();
      void BrowseService.StopStream(stream);
      setRunning(false);
    };
  }, [conn.id, namespace, pod, container, previous, following]);

  // keep scrolled to the bottom unless the user scrolled up
  useEffect(() => {
    const el = pre.current;
    if (el && stick.current) el.scrollTop = el.scrollHeight;
  }, [text]);

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 items-center gap-3 px-3 py-2">
        <Select value={container} onValueChange={setContainer}>
          <SelectTrigger className="h-8 w-56">
            <SelectValue placeholder="container" />
          </SelectTrigger>
          <SelectContent>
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
          Previous instance
        </Label>
        <Button variant="ghost" size="xs" onClick={() => setFollowing((f) => !f)}>
          {following ? <PauseIcon /> : <PlayIcon />} {following ? "Pause" : "Resume"}
        </Button>
        {running && (
          <span className="flex items-center gap-1 text-xs text-success">
            <LoaderCircleIcon className="size-3 animate-spin" /> following
          </span>
        )}
      </div>
      {error && <Notice kind="error" className="mx-3">{error}</Notice>}
      <pre
        ref={pre}
        onScroll={(e) => {
          const el = e.currentTarget;
          stick.current = el.scrollHeight - el.scrollTop - el.clientHeight < 40;
        }}
        className="selectable min-h-0 flex-1 overflow-auto border-t bg-neutral-950 px-4 py-3 font-mono text-xs leading-relaxed whitespace-pre-wrap text-neutral-100 [font-variant-ligatures:none]"
      >
        {text || (running ? "" : "(no log lines)")}
      </pre>
    </div>
  );
}
