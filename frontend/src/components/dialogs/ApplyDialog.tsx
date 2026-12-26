// Creates or updates objects from pasted YAML, or from a template: preview
// the changes, then apply. useApply and TemplatePicker are shared with the
// terminal panel's Create resource tab.
import { useEffect, useRef, useState } from "react";
import { BrowseService, errorMessage, type Change, type ConnectionView } from "@/api";
import { ChangeList, Field, Notice } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { YamlEditor } from "@/components/common/YamlEditor";
import { useT } from "@/i18n";
import { TEMPLATES, templateLabel } from "@/utils/templates";
import { connLabel } from "@/utils/connection";
import { namespaceOf } from "@/utils/namespaces";

/** The manifest and default namespace being applied to conn; editing either drops the preview. */
export function useApply(conn: ConnectionView, initialNamespace: string, initialManifest = "") {
  const [manifest, setManifestRaw] = useState(initialManifest);
  const [namespace, setNamespaceRaw] = useState(initialNamespace || namespaceOf(conn));
  const [preview, setPreview] = useState<Change[] | null>(null);
  const [done, setDone] = useState<Change[] | null>(null);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");

  const run = async (dryRun: boolean) => {
    setBusy(true);
    setError("");
    try {
      const changes = (await BrowseService.Apply(conn.id, manifest, namespace, dryRun)) ?? [];
      if (dryRun) setPreview(changes);
      else setDone(changes);
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };
  const setManifest = (text: string) => {
    setManifestRaw(text);
    setPreview(null);
    setDone(null);
  };
  const setNamespace = (ns: string) => {
    setNamespaceRaw(ns);
    setPreview(null);
    setDone(null);
  };
  return { manifest, setManifest, namespace, setNamespace, preview, done, busy, error, run };
}

/** Picks a template to start from; it replaces the manifest. */
export function TemplatePicker(props: { onPick: (yaml: string) => void }) {
  const t = useT();
  return (
    <div className="flex items-center gap-2">
      <span className="text-sm whitespace-nowrap text-muted-foreground">{t("resource.apply.startFrom")}</span>
      <Select
        value=""
        onValueChange={(v) => {
          const tpl = TEMPLATES.find((x) => x.name === v);
          if (tpl) props.onPick(tpl.yaml);
        }}
      >
        <SelectTrigger className="h-8 w-60">
          <SelectValue placeholder={t("resource.apply.templatePlaceholder")} />
        </SelectTrigger>
        <SelectContent>
          {TEMPLATES.map((tpl) => (
            <SelectItem key={tpl.name} value={tpl.name}>
              {templateLabel(tpl.name)}
            </SelectItem>
          ))}
        </SelectContent>
      </Select>
    </div>
  );
}

export const MANIFEST_PLACEHOLDER = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: example\ndata:\n  key: value";

export function ApplyDialog(props: { conn: ConnectionView; namespace: string; onClose: () => void }) {
  const t = useT();
  const { manifest, setManifest, namespace, setNamespace, preview, done, busy, error, run } = useApply(props.conn, props.namespace);
  // the preview (or the error) is below the editor: bring it into view
  const result = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (preview || error) result.current?.scrollIntoView({ block: "nearest", behavior: "smooth" });
  }, [preview, error]);

  return (
    <Dialog open onOpenChange={(o) => !o && props.onClose()}>
      <DialogContent className="sm:max-w-3xl">
        <DialogHeader>
          <DialogTitle>{t("resource.apply.title", { name: connLabel(props.conn) })}</DialogTitle>
          <DialogDescription>{t("resource.apply.description")}</DialogDescription>
        </DialogHeader>
        {done ? (
          <div className="flex max-h-[60vh] flex-col gap-3 overflow-auto">
            <Notice kind="success">{t("common.applied")}</Notice>
            <ChangeList changes={done} />
          </div>
        ) : (
          <div className="flex max-h-[60vh] flex-col gap-3 overflow-auto">
            <TemplatePicker onPick={setManifest} />
            <Field label={t("resource.apply.manifest")} hint={t("resource.apply.manifestHint")}>
              <YamlEditor
                className="h-72 rounded-lg border border-border/85"
                value={manifest}
                connId={props.conn.id}
                placeholder={MANIFEST_PLACEHOLDER}
                onChange={setManifest}
              />
            </Field>
            <Field label={t("resource.apply.defaultNamespace")} hint={t("resource.apply.defaultNamespaceHint")}>
              <Input
                className="w-60"
                value={namespace}
                onChange={(e) => setNamespace(e.target.value)}
              />
            </Field>
            <div ref={result} className="flex flex-col gap-3 empty:hidden">
              {error && <Notice kind="error">{error}</Notice>}
              {preview && <ChangeList changes={preview} />}
            </div>
          </div>
        )}
        <DialogFooter>
          {done ? (
            <Button onClick={props.onClose}>{t("common.close")}</Button>
          ) : (
            <>
              <Button variant="outline" onClick={props.onClose}>
                {t("common.cancel")}
              </Button>
              <Button variant="outline" disabled={busy || !manifest.trim()} onClick={() => void run(true)}>
                {t("common.preview")}
              </Button>
              <Button disabled={busy || !preview} onClick={() => void run(false)}>
                {t("common.apply")}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
