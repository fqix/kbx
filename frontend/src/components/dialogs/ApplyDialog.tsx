// Creates or updates objects from pasted YAML, or from a template: preview
// the changes, then apply.
import { useState } from "react";
import { BrowseService, errorMessage, type Change, type ConnectionView } from "@/api";
import { ChangeList, Field, Notice } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { YamlEditor } from "@/components/common/YamlEditor";
import { TEMPLATES } from "@/utils/templates";

export function ApplyDialog(props: { conn: ConnectionView; namespace: string; onClose: () => void }) {
  const [manifest, setManifest] = useState("");
  const [namespace, setNamespace] = useState(props.namespace || props.conn.default_namespace || "default");
  const [preview, setPreview] = useState<Change[] | null>(null);
  const [done, setDone] = useState<Change[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const run = async (dryRun: boolean) => {
    setBusy(true);
    setError("");
    try {
      const changes = (await BrowseService.Apply(props.conn.id, manifest, namespace, dryRun)) ?? [];
      if (dryRun) setPreview(changes);
      else setDone(changes);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };

  return (
    <Dialog open onOpenChange={(o) => !o && props.onClose()}>
      <DialogContent className="max-w-3xl">
        <DialogHeader>
          <DialogTitle>Apply YAML to {props.conn.name}</DialogTitle>
          <DialogDescription>Creates or updates the objects with server-side apply. Preview shows what would change; nothing is stored until you apply.</DialogDescription>
        </DialogHeader>
        {done ? (
          <div className="flex max-h-[60vh] flex-col gap-3 overflow-auto">
            <Notice kind="success">Applied.</Notice>
            <ChangeList changes={done} />
          </div>
        ) : (
          <div className="flex max-h-[60vh] flex-col gap-3 overflow-auto">
            <div className="flex items-center gap-2">
              <span className="text-sm text-muted-foreground">Start from</span>
              <Select
                value=""
                onValueChange={(v) => {
                  const t = TEMPLATES.find((x) => x.name === v);
                  if (t) {
                    setManifest(t.yaml);
                    setPreview(null);
                  }
                }}
              >
                <SelectTrigger className="h-8 w-60">
                  <SelectValue placeholder="a template…" />
                </SelectTrigger>
                <SelectContent>
                  {TEMPLATES.map((t) => (
                    <SelectItem key={t.name} value={t.name}>
                      {t.name}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            </div>
            <Field label="Manifest" hint="YAML or JSON; separate several objects with ---.">
              <YamlEditor
                className="h-72 rounded-md border"
                value={manifest}
                connId={props.conn.id}
                placeholder={"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: example\ndata:\n  key: value"}
                onChange={(text) => {
                  setManifest(text);
                  setPreview(null);
                }}
              />
            </Field>
            <Field label="Default namespace" hint="For objects that do not set one.">
              <Input
                className="w-60"
                value={namespace}
                onChange={(e) => {
                  setNamespace(e.target.value);
                  setPreview(null);
                }}
              />
            </Field>
            {error && <Notice kind="error">{error}</Notice>}
            {preview && <ChangeList changes={preview} />}
          </div>
        )}
        <DialogFooter>
          {done ? (
            <Button onClick={props.onClose}>Close</Button>
          ) : (
            <>
              <Button variant="outline" onClick={props.onClose}>
                Cancel
              </Button>
              <Button variant="outline" disabled={busy || !manifest.trim()} onClick={() => void run(true)}>
                Preview
              </Button>
              <Button disabled={busy || !preview} onClick={() => void run(false)}>
                Apply
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
