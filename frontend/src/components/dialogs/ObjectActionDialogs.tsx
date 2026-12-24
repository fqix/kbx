// Dialogs for the write actions on one object: scale, restart, delete, and
// for nodes and CronJobs cordon, uncordon, trigger, suspend and resume. Drain
// has its own dialog (DrainDialog).
import { useEffect, useRef, useState } from "react";
import { flushSync } from "react-dom";
import { BrowseService, PluginService, errorMessage, newOpId, onPluginProgress, onProgress, type ActionOption, type Change, type ObjectRef, type PluginAction } from "@/api";
import { ChangeList, Field, Notice } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { useT } from "@/i18n";
import { cn } from "@/utils";

export type ObjectAction = "scale" | "restart" | "delete" | "cordon" | "uncordon" | "trigger" | "suspend" | "resume";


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
  const t = useT();
  const { action, objRef } = props;
  const [replicas, setReplicas] = useState("");
  const [result, setResult] = useState<Change | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const n = Number(replicas);
  const valid = action !== "scale" || (replicas.trim() !== "" && Number.isInteger(n) && n >= 0);
  const replicasInput = useRef<HTMLInputElement>(null);

  // Starts from the current number, selected so that typing replaces it. What
  // is typed before it arrives stays, and the field stays empty if it cannot
  // be read.
  useEffect(() => {
    if (action !== "scale") return;
    BrowseService.Object(objRef).then(
      (obj) => {
        const input = replicasInput.current;
        if (!input || input.value !== "") return;
        flushSync(() => setReplicas(String(obj?.spec?.replicas ?? 1)));
        input.select();
      },
      () => {},
    );
  }, []); // eslint-disable-line react-hooks/exhaustive-deps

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
          <DialogTitle>{t(`object.dialog.${action}.title`, { kind: props.kind, name: objRef.name })}</DialogTitle>
          <DialogDescription>
            {t(`object.dialog.${action}.desc`)}
            {objRef.namespace ? ` ${t("object.dialog.inNamespace", { namespace: objRef.namespace })}` : ""}
          </DialogDescription>
        </DialogHeader>
        {action === "scale" && !result && (
          <Field label={t("object.dialog.replicas")}>
            <Input ref={replicasInput} autoFocus className="w-32" inputMode="numeric" value={replicas} onChange={(e) => setReplicas(e.target.value)} />
          </Field>
        )}
        {error && <Notice kind="error">{error}</Notice>}
        {result && <ChangeList changes={[result]} />}
        <DialogFooter>
          {result ? (
            <Button onClick={props.onClose}>{t("common.close")}</Button>
          ) : (
            <>
              <Button variant="outline" onClick={props.onClose}>
                {t("common.cancel")}
              </Button>
              <Button variant={action === "delete" ? "destructive" : "default"} disabled={busy || !valid} onClick={() => void run()}>
                {t(`object.dialog.${action}.button`)}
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
  const t = useT();
  const { objRef } = props;
  const [force, setForce] = useState(false);
  const [emptyDir, setEmptyDir] = useState(false);
  const [timeout, setTimeoutSec] = useState("300");
  const [steps, setSteps] = useState<string[]>([]);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [result, setResult] = useState<Change | null>(null);
  const secs = Number(timeout);
  const run = async () => {
    setBusy(true);
    setError("");
    setSteps([]);
    const op = newOpId("drain");
    const off = onProgress(op, (s) => setSteps((x) => [...x, s]));
    try {
      setResult(await BrowseService.Drain({ conn_id: objRef.conn_id, node: objRef.name, op, force, delete_empty_dir: emptyDir, timeout_seconds: secs }));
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
      <DialogContent showClose={false} className="sm:max-w-xl">
        <DialogHeader>
          <DialogTitle>{t("object.drain.title", { name: objRef.name })}</DialogTitle>
          <DialogDescription>{t("object.drain.desc")}</DialogDescription>
        </DialogHeader>
        {!result && (
          <div className="flex flex-col gap-2 text-sm">
            <Label className="font-normal">
              <Checkbox checked={force} onCheckedChange={(v) => setForce(v === true)} disabled={busy} />
              {t("object.drain.force")}
            </Label>
            <Label className="font-normal">
              <Checkbox checked={emptyDir} onCheckedChange={(v) => setEmptyDir(v === true)} disabled={busy} />
              {t("object.drain.emptyDir")}
            </Label>
            <Field label={t("object.drain.timeout")}>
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
            <Button onClick={props.onClose}>{t("common.close")}</Button>
          ) : (
            <>
              <Button variant="outline" disabled={busy} onClick={props.onClose}>
                {t("common.cancel")}
              </Button>
              <Button variant="destructive" disabled={busy || !(Number.isInteger(secs) && secs > 0)} onClick={() => void run()}>
                {busy ? t("object.drain.draining") : t("object.drain.drain")}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/**
 * Runs a plugin action on an object. One that writes is confirmed first, and
 * one that asks for a choice has the user choose; the result lists what
 * Theseus changed for the plugin.
 */
export function PluginActionDialog(props: { action: PluginAction; objRef: ObjectRef; kind: string; onClose: () => void; onDone: () => void }) {
  const t = useT();
  const { action, objRef } = props;
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const [steps, setSteps] = useState<string[]>([]);
  const [result, setResult] = useState<{ message: string; changes: Change[] } | null>(null);
  const [options, setOptions] = useState<ActionOption[] | null>(null);
  const [chosen, setChosen] = useState(""); // nothing at first: a rollback is not to be started by a hasty click
  const asks = action.write || !!action.choose;
  const run = async () => {
    setBusy(true);
    setError("");
    const off = onPluginProgress((p, text) => p === action.plugin && setSteps((s) => [...s, text]));
    try {
      const r = await PluginService.RunAction(action.plugin, action.id, chosen, objRef);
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
    if (!asks) void run();
    if (action.choose)
      PluginService.ActionOptions(action.plugin, action.id, objRef).then(
        (o) => setOptions(o ?? []),
        (e) => setError(errorMessage(e)),
      );
  }, []); // eslint-disable-line react-hooks/exhaustive-deps
  return (
    <Dialog open onOpenChange={(o) => !o && !busy && props.onClose()}>
      <DialogContent showClose={false}>
        <DialogHeader>
          <DialogTitle>
            {t(action.write && !result ? "object.pluginAction.confirmTitle" : "object.pluginAction.title", { title: action.title, kind: props.kind, name: objRef.name })}
          </DialogTitle>
          <DialogDescription>{t(action.write ? "object.pluginAction.fromWrite" : "object.pluginAction.from", { plugin: action.plugin })}</DialogDescription>
        </DialogHeader>
        {action.choose && !result && !error && (
          <div className="flex flex-col gap-1.5">
            <div className="text-sm font-medium">{action.choose}</div>
            {!options && <p className="text-sm text-muted-foreground">{t("common.loading")}</p>}
            <div role="radiogroup" aria-label={action.choose} className="flex max-h-64 flex-col gap-1.5 overflow-y-auto">
              {(options ?? []).map((o) => (
                <label
                  key={o.value}
                  className={cn("flex items-start gap-2.5 rounded-lg border px-3 py-2 text-sm transition-colors", chosen === o.value ? "border-primary/60 bg-primary/8" : "hover:bg-muted/50")}
                >
                  <input type="radio" name="plugin-option" className="mt-1 accent-primary" checked={chosen === o.value} disabled={busy} onChange={() => setChosen(o.value)} />
                  <span className="min-w-0">
                    <span className="font-medium wrap-anywhere">{o.label}</span>
                    {o.detail && <span className="block text-xs text-muted-foreground wrap-anywhere">{o.detail}</span>}
                  </span>
                </label>
              ))}
            </div>
          </div>
        )}
        {steps.length > 0 && <pre className="max-h-32 overflow-y-auto rounded-md bg-muted/40 px-3 py-2 font-mono text-xs">{steps.join("\n")}</pre>}
        {error && <Notice kind="error">{error}</Notice>}
        {result?.message && <Notice kind="success">{result.message}</Notice>}
        {result && result.changes.length > 0 && <ChangeList changes={result.changes} />}
        <DialogFooter>
          {result || error || !asks ? (
            <Button disabled={busy} onClick={props.onClose}>
              {t("common.close")}
            </Button>
          ) : (
            <>
              <Button variant="outline" disabled={busy} onClick={props.onClose}>
                {t("common.cancel")}
              </Button>
              <Button disabled={busy || (!!action.choose && !chosen)} onClick={() => void run()}>
                {busy ? t("object.pluginAction.running") : t("object.pluginAction.run")}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
