// Create resource, as a tab of the terminal panel (like Lens's dock): write or
// pick a manifest, preview what would change, then apply. The editor keeps its
// text after applying, so the next object can start from it.
import { type ConnectionView } from "@/api";
import { ChangeList, Notice } from "@/components/common";
import { YamlEditor } from "@/components/common/YamlEditor";
import { MANIFEST_PLACEHOLDER, TemplatePicker, useApply } from "@/components/dialogs/ApplyDialog";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Tip } from "@/components/ui/tooltip";

export function CreateResourceView({ conn }: { conn: ConnectionView }) {
  const { manifest, setManifest, namespace, setNamespace, preview, done, busy, error, run } = useApply(conn, "");
  const changes = done ?? preview;
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 items-center gap-3 px-3 py-2">
        <TemplatePicker onPick={setManifest} />
        <Tip label="For objects that do not set one">
          <div className="flex items-center gap-2">
            <span className="text-sm whitespace-nowrap text-muted-foreground">Namespace</span>
            <Input className="h-8 w-44" value={namespace} onChange={(e) => setNamespace(e.target.value)} />
          </div>
        </Tip>
        <div className="flex-1" />
        <Button variant="outline" size="sm" disabled={busy || !manifest.trim()} onClick={() => void run(true)}>
          Preview
        </Button>
        <Button size="sm" disabled={busy || !preview || !!done} onClick={() => void run(false)}>
          Apply
        </Button>
      </div>
      <div className="flex min-h-0 flex-1 border-t">
        <YamlEditor className="min-w-0 flex-1" value={manifest} connId={conn.id} placeholder={MANIFEST_PLACEHOLDER} onChange={setManifest} />
        {(error || changes) && (
          <div className="flex w-[40%] max-w-xl min-w-72 flex-col gap-2 overflow-auto border-l p-3">
            {error && <Notice kind="error">{error}</Notice>}
            {done && <Notice kind="success">Applied.</Notice>}
            {!done && preview && <span className="text-xs text-muted-foreground">Preview: nothing is stored until you apply.</span>}
            {changes && <ChangeList changes={changes} />}
          </div>
        )}
      </div>
    </div>
  );
}
