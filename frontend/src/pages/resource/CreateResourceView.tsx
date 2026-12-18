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
import { useT } from "@/i18n";

export function CreateResourceView({ conn, initial }: { conn: ConnectionView; initial?: string }) {
  const t = useT();
  const { manifest, setManifest, namespace, setNamespace, preview, done, busy, error, run } = useApply(conn, "", initial);
  const changes = done ?? preview;
  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 items-center gap-3 px-3 py-2">
        <TemplatePicker onPick={setManifest} />
        <Tip label={t("resource.apply.defaultNamespaceTip")}>
          <div className="flex items-center gap-2">
            <span className="text-sm whitespace-nowrap text-muted-foreground">{t("common.namespace")}</span>
            <Input className="h-8 w-44" value={namespace} onChange={(e) => setNamespace(e.target.value)} />
          </div>
        </Tip>
        <div className="flex-1" />
        <Button variant="outline" size="sm" disabled={busy || !manifest.trim()} onClick={() => void run(true)}>
          {t("common.preview")}
        </Button>
        <Button size="sm" disabled={busy || !preview || !!done} onClick={() => void run(false)}>
          {t("common.apply")}
        </Button>
      </div>
      <div className="flex min-h-0 flex-1 border-t">
        <YamlEditor className="min-w-0 flex-1" value={manifest} connId={conn.id} placeholder={MANIFEST_PLACEHOLDER} onChange={setManifest} />
        {(error || changes) && (
          <div className="flex w-[40%] max-w-xl min-w-72 flex-col gap-2 overflow-auto border-l p-3">
            {error && <Notice kind="error">{error}</Notice>}
            {done && <Notice kind="success">{t("common.applied")}</Notice>}
            {!done && preview && <span className="text-xs text-muted-foreground">{t("resource.apply.previewHint")}</span>}
            {changes && <ChangeList changes={changes} />}
          </div>
        )}
      </div>
    </div>
  );
}
