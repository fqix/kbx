// Dialogs for the write actions on one object: scale, restart, delete.
import { useState } from "react";
import { BrowseService, errorMessage, type Change, type ObjectRef } from "@/api";
import { ChangeList, Field, Notice } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";

export type ObjectAction = "scale" | "restart" | "delete";

const TEXT: Record<ObjectAction, { title: string; desc: string; button: string }> = {
  scale: { title: "Scale", desc: "Sets the number of replicas.", button: "Scale" },
  restart: { title: "Restart", desc: "Replaces the pods one by one with a rolling update, like kubectl rollout restart.", button: "Restart" },
  delete: { title: "Delete", desc: "Deletes the object; objects it owns (such as a Deployment's pods) are deleted in the background. This cannot be undone.", button: "Delete" },
};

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
      const ch =
        action === "scale" ? await BrowseService.Scale(objRef, n, false) : action === "restart" ? await BrowseService.Restart(objRef) : await BrowseService.Delete(objRef);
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
