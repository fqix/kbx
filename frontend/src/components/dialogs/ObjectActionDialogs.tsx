// Dialogs for the write actions on one object: scale, restart, delete, and
// for nodes and CronJobs cordon, uncordon, trigger, suspend and resume. Drain
// has its own dialog (DrainDialog).
import { useEffect, useState } from "react";
import { BrowseService, PluginService, errorMessage, newOpId, onPluginProgress, onProgress, type Change, type ObjectRef, type PluginAction } from "@/api";
import { ChangeList, Field, Notice } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";

export type ObjectAction = "scale" | "restart" | "delete" | "cordon" | "uncordon" | "trigger" | "suspend" | "resume";

const TEXT: Record<ObjectAction, { title: string; desc: string; button: string }> = {
  scale: { title: "Scale", desc: "Sets the number of replicas.", button: "Scale" },
  restart: { title: "Restart", desc: "Replaces the pods one by one with a rolling update, like kubectl rollout restart.", button: "Restart" },
  delete: { title: "Delete", desc: "Deletes the object; objects it owns (such as a Deployment's pods) are deleted in the background. This cannot be undone.", button: "Delete" },
  cordon: { title: "Cordon", desc: "Marks the node unschedulable: new pods are not placed on it; running pods stay.", button: "Cordon" },
  uncordon: { title: "Uncordon", desc: "Marks the node schedulable again.", button: "Uncordon" },
  trigger: { title: "Trigger", desc: "Runs the CronJob now: creates a Job from its template, like kubectl create job --from=cronjob.", button: "Run now" },
  suspend: { title: "Suspend", desc: "Stops scheduling new runs; running Jobs continue.", button: "Suspend" },
  resume: { title: "Resume", desc: "Schedules runs again.", button: "Resume" },
};

function callFor(action: ObjectAction, objRef: ObjectRef, replicas: number): Promise<Change> {
  switch (action) {
    case "scale":
      return BrowseService.Scale(objRef, replicas, false);
    case "restart":
      return BrowseService.Restart(objRef);
    case "delete":
      return BrowseService.Delete(objRef);
    case "cordon":
    case "uncordon":
      return BrowseService.Cordon(objRef.conn_id, objRef.name, action === "cordon");
    case "trigger":
      return BrowseService.TriggerCronJob(objRef);
    case "suspend":
    case "resume":
      return BrowseService.SuspendCronJob(objRef, action === "suspend");
  }
}

export function ObjectActionDialog(props: { action: ObjectAction; objRef: ObjectRef; kind: string; onClose: () => void; onDone: (action: ObjectAction) => void }) {
  const { action, objRef } = props;
  const [replicas, setReplicas] = useState("");
  const [result, setResult] = useState<Change | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const text = TEXT[action];
  const n = Number(replicas);
  const valid = action !== "scale" || (replicas.trim() !== "" && Number.isInteger(n) && n >= 0);

  const run = async () => {
    setBusy(true);
    setError("");
    try {
      const ch = await callFor(action, objRef, n);
      setResult(ch);
      props.onDone(action);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open onOpenChange={(o) => !o && props.onClose()}>
      <DialogContent showClose={false}>
        <DialogHeader>
          <DialogTitle>
            {text.title} {props.kind} {objRef.name}?
          </DialogTitle>
          <DialogDescription>
            {text.desc}
            {objRef.namespace ? ` Namespace: ${objRef.namespace}.` : ""}
          </DialogDescription>
        </DialogHeader>
        {action === "scale" && !result && (
          <Field label="Replicas">
            <Input autoFocus className="w-32" inputMode="numeric" value={replicas} onChange={(e) => setReplicas(e.target.value)} />
          </Field>
        )}
        {error && <Notice kind="error">{error}</Notice>}
        {result && <ChangeList changes={[result]} />}
        <DialogFooter>
          {result ? (
            <Button onClick={props.onClose}>Close</Button>
          ) : (
            <>
              <Button variant="outline" onClick={props.onClose}>
                Cancel
              </Button>
              <Button variant={action === "delete" ? "destructive" : "default"} disabled={busy || !valid} onClick={() => void run()}>
                {text.button}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** Drains a node: cordons it and evicts its pods, showing each step. */
export function DrainDialog(props: { objRef: ObjectRef; onClose: () => void; onDone: () => void }) {
  const { objRef } = props;
  const [force, setForce] = useState(false);
  const [emptyDir, setEmptyDir] = useState(false);
  const [timeout, setTimeoutSec] = useState("300");
  const [steps, setSteps] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [result, setResult] = useState<Change | null>(null);
  const t = Number(timeout);
  const run = async () => {
    setBusy(true);
    setError("");
    setSteps([]);
    const op = newOpId("drain");
    const off = onProgress(op, (s) => setSteps((x) => [...x, s]));
    try {
      setResult(await BrowseService.Drain({ conn_id: objRef.conn_id, node: objRef.name, op, force, delete_empty_dir: emptyDir, timeout_seconds: t }));
      props.onDone();
    } catch (e) {
      setError(errorMessage(e));
      props.onDone(); // the node may be cordoned even when the drain failed
    } finally {
      off();
      setBusy(false);
    }
  };
  return (
    <Dialog open onOpenChange={(o) => !o && !busy && props.onClose()}>
      <DialogContent showClose={false} className="max-w-xl">
        <DialogHeader>
          <DialogTitle>Drain node {objRef.name}?</DialogTitle>
          <DialogDescription>
            Cordons the node and evicts its pods through the Eviction API, so disruption budgets are respected. DaemonSet and static pods stay, like kubectl drain --ignore-daemonsets.
          </DialogDescription>
        </DialogHeader>
        {!result && (
          <div className="flex flex-col gap-2 text-sm">
            <Label className="font-normal">
              <Checkbox checked={force} onCheckedChange={(v) => setForce(v === true)} disabled={busy} />
              Also delete pods no controller manages (they are not recreated)
            </Label>
            <Label className="font-normal">
              <Checkbox checked={emptyDir} onCheckedChange={(v) => setEmptyDir(v === true)} disabled={busy} />
              Also evict pods with emptyDir volumes (their data is lost)
            </Label>
            <Field label="Timeout (seconds)">
              <Input className="w-32" inputMode="numeric" value={timeout} onChange={(e) => setTimeoutSec(e.target.value)} disabled={busy} />
            </Field>
          </div>
        )}
        {steps.length > 0 && (
          <pre className="max-h-48 overflow-y-auto rounded-md bg-muted/40 px-3 py-2 font-mono text-xs">{steps.join("\n")}</pre>
        )}
        {error && <Notice kind="error">{error}</Notice>}
        {result && <ChangeList changes={[result]} />}
        <DialogFooter>
          {result ? (
            <Button onClick={props.onClose}>Close</Button>
          ) : (
            <>
              <Button variant="outline" disabled={busy} onClick={props.onClose}>
                Cancel
              </Button>
              <Button variant="destructive" disabled={busy || !(Number.isInteger(t) && t > 0)} onClick={() => void run()}>
                {busy ? "Draining…" : "Drain"}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/**
 * Runs a plugin action on an object. One that writes is confirmed first; the
 * result lists what kbx changed for the plugin.
 */
export function PluginActionDialog(props: { action: PluginAction; objRef: ObjectRef; kind: string; onClose: () => void; onDone: () => void }) {
  const { action, objRef } = props;
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [steps, setSteps] = useState<string[]>([]);
  const [result, setResult] = useState<{ message: string; changes: Change[] } | null>(null);
  const run = async () => {
    setBusy(true);
    setError("");
    const off = onPluginProgress((p, text) => p === action.plugin && setSteps((s) => [...s, text]));
    try {
      const r = await PluginService.RunAction(action.plugin, action.id, objRef);
      setResult({ message: r.message, changes: r.changes ?? [] });
      props.onDone();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      off();
      setBusy(false);
    }
  };
  // actions that only read run at once
  useEffect(() => {
    if (!action.write) void run();
  }, []); // eslint-disable-line react-hooks/exhaustive-deps
  return (
    <Dialog open onOpenChange={(o) => !o && !busy && props.onClose()}>
      <DialogContent showClose={false}>
        <DialogHeader>
          <DialogTitle>
            {action.title} {props.kind} {objRef.name}
            {action.write && !result ? "?" : ""}
          </DialogTitle>
          <DialogDescription>
            From plugin {action.plugin}.
            {action.write ? " It changes the cluster, within the permissions you approved for the plugin." : ""}
          </DialogDescription>
        </DialogHeader>
        {steps.length > 0 && <pre className="max-h-32 overflow-y-auto rounded-md bg-muted/40 px-3 py-2 font-mono text-xs">{steps.join("\n")}</pre>}
        {error && <Notice kind="error">{error}</Notice>}
        {result?.message && <Notice kind="success">{result.message}</Notice>}
        {result && result.changes.length > 0 && <ChangeList changes={result.changes} />}
        <DialogFooter>
          {result || error || !action.write ? (
            <Button disabled={busy} onClick={props.onClose}>
              Close
            </Button>
          ) : (
            <>
              <Button variant="outline" disabled={busy} onClick={props.onClose}>
                Cancel
              </Button>
              <Button disabled={busy} onClick={() => void run()}>
                {busy ? "Running…" : "Run"}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
