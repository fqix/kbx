// The History tab of Deployments, StatefulSets and DaemonSets: their revisions,
// a revision's pod template, the change between two, and a rollback that
// shows the server's dry run before it is confirmed.
import { useCallback, useEffect, useState } from "react";
import { EyeIcon, RefreshCwIcon, Undo2Icon } from "lucide-react";
import { BrowseService, errorMessage, type Change, type ObjectRef, type Revision } from "@/api";
import { ChangeList, DiffView, Notice } from "@/components/common";
import { YamlEditor } from "@/components/common/YamlEditor";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Tip } from "@/components/ui/tooltip";
import { useT } from "@/i18n";
import { age } from "@/utils/k8s";
import { MiniTable, Mono, Section } from "./details/parts";

export function RolloutView(props: { objRef: ObjectRef; kind: string; readOnly: string /* why, or "" */; version: number; onDone: () => void }) {
  const t = useT();
  const { objRef } = props;
  const [revisions, setRevisions] = useState<Revision[] | null>(null); // newest first
  const [error, setError] = useState("");
  const [shown, setShown] = useState<{ revision: number; yaml: string } | null>(null);
  const [rollback, setRollback] = useState<number | null>(null);
  const load = useCallback(() => {
    setError("");
    BrowseService.RolloutHistory(objRef)
      .then((list) => {
        setRevisions([...(list ?? [])].reverse());
        setShown(null);
      })
      .catch((e) => setError(errorMessage(e)));
  }, [objRef.conn_id, objRef.resource, objRef.namespace, objRef.name]); // eslint-disable-line react-hooks/exhaustive-deps
  useEffect(load, [load, props.version]);
  const view = async (revision: number) => {
    try {
      setShown({ revision, yaml: await BrowseService.RolloutRevision(objRef, revision) });
    } catch (e) {
      setError(errorMessage(e));
    }
  };
  if (!revisions) return <div className="p-3">{error ? <Notice kind="error">{error}</Notice> : null}</div>;
  return (
    <div className="h-full overflow-auto p-3">
      {error && <Notice kind="error">{error}</Notice>}
      <Section
        title={t("object.rollout.revisions", { count: revisions.length })}
        aside={
          <Tip label={t("object.rollout.refresh")}>
            <Button variant="ghost" size="icon-sm" aria-label={t("object.rollout.refresh")} onClick={load}>
              <RefreshCwIcon />
            </Button>
          </Tip>
        }
      >
        {revisions.length === 0 ? (
          <p className="text-sm text-muted-foreground">{t("object.rollout.none")}</p>
        ) : (
          <MiniTable
            head={[t("object.rollout.columns.revision"), t("object.rollout.columns.created"), t("object.rollout.columns.images"), ...(props.kind === "Deployment" ? [t("object.rollout.columns.pods")] : []), t("object.rollout.columns.changeCause"), ""]}
            rows={revisions.map((r) => [
              <span className="flex items-center gap-1.5">
                {r.revision}
                {r.current && <Badge variant="primary">{t("object.rollout.current")}</Badge>}
              </span>,
              <span title={r.created}>{age(r.created)}</span>,
              <span className="flex flex-col">
                {(r.images ?? []).map((img, i) => (
                  <Mono key={i} className="break-all">
                    {img}
                  </Mono>
                ))}
              </span>,
              ...(props.kind === "Deployment" ? [`${r.ready ?? 0}/${r.replicas ?? 0}`] : []),
              <span className="text-xs">{r.change_cause}</span>,
              <span className="flex justify-end">
                <Tip label={t("object.rollout.view")}>
                  <Button variant="ghost" size="icon-sm" aria-label={t("object.rollout.view")} onClick={() => void view(r.revision)}>
                    <EyeIcon />
                  </Button>
                </Tip>
                {!r.current && (
                  <Tip label={props.readOnly || t("object.rollout.rollBackTip")}>
                    <span>
                      <Button variant="ghost" size="icon-sm" aria-label={t("object.rollout.rollBack")} disabled={!!props.readOnly} onClick={() => setRollback(r.revision)}>
                        <Undo2Icon />
                      </Button>
                    </span>
                  </Tip>
                )}
              </span>,
            ])}
          />
        )}
      </Section>
      {shown && (
        <Section title={t("object.rollout.template", { revision: shown.revision })}>
          <YamlEditor className="h-96 rounded-lg border border-border/85" value={shown.yaml} />
        </Section>
      )}
      {/* a rollback renumbers revisions: start the comparison afresh */}
      {revisions.length > 1 && <Compare key={revisions.map((r) => r.revision).join()} objRef={objRef} revisions={revisions} />}
      {rollback !== null && (
        <RollbackDialog
          objRef={objRef}
          kind={props.kind}
          revision={rollback}
          onClose={() => setRollback(null)}
          onDone={props.onDone} // bumps the version, which reloads the history
        />
      )}
    </div>
  );
}

function Compare(props: { objRef: ObjectRef; revisions: Revision[] }) {
  const t = useT();
  const { revisions } = props;
  const [from, setFrom] = useState(revisions[1].revision);
  const [to, setTo] = useState(revisions[0].revision);
  const [diff, setDiff] = useState<string | null>(null);
  const [error, setError] = useState("");
  const compare = async () => {
    setError("");
    try {
      setDiff(await BrowseService.RolloutDiff(props.objRef, from, to));
    } catch (e) {
      setError(errorMessage(e));
    }
  };
  const revSelect = (value: number, set: (n: number) => void) => (
    <Select
      value={String(value)}
      onValueChange={(v) => {
        set(Number(v));
        setDiff(null);
      }}
    >
      <SelectTrigger className="h-7 w-32 text-xs">
        <SelectValue />
      </SelectTrigger>
      <SelectContent>
        {revisions.map((r) => (
          <SelectItem key={r.revision} value={String(r.revision)}>
            {t("object.rollout.revision", { revision: r.revision })}
          </SelectItem>
        ))}
      </SelectContent>
    </Select>
  );
  return (
    <Section title={t("object.rollout.compare")}>
      <div className="mb-2 flex items-center gap-2 text-sm">
        {revSelect(from, setFrom)}
        <span className="text-muted-foreground">{t("object.rollout.to")}</span>
        {revSelect(to, setTo)}
        <Button variant="outline" size="xs" disabled={from === to} onClick={() => void compare()}>
          {t("object.rollout.compareButton")}
        </Button>
      </div>
      {error && <Notice kind="error">{error}</Notice>}
      {diff !== null && (diff ? <DiffView diff={diff} /> : <p className="text-sm text-muted-foreground">{t("object.rollout.noDiff")}</p>)}
    </Section>
  );
}

/** Previews a rollback with a server dry run, then does it once confirmed. */
function RollbackDialog(props: { objRef: ObjectRef; kind: string; revision: number; onClose: () => void; onDone: () => void }) {
  const t = useT();
  const { objRef, revision } = props;
  const [preview, setPreview] = useState<Change | null>(null);
  const [result, setResult] = useState<Change | null>(null);
  const [busy, setBusy] = useState(true);
  const [error, setError] = useState("");
  useEffect(() => {
    BrowseService.Rollback(objRef, revision, true)
      .then(setPreview)
      .catch((e) => setError(errorMessage(e)))
      .finally(() => setBusy(false));
  }, []); // eslint-disable-line react-hooks/exhaustive-deps
  const run = async () => {
    setBusy(true);
    setError("");
    try {
      setResult(await BrowseService.Rollback(objRef, revision, false));
      props.onDone();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy(false);
    }
  };
  const unchanged = preview?.action === "unchanged";
  return (
    <Dialog open onOpenChange={(o) => !o && !busy && props.onClose()}>
      <DialogContent showClose={false} className="sm:max-w-2xl">
        <DialogHeader>
          <DialogTitle>{t("object.rollout.confirmTitle", { kind: props.kind, name: objRef.name, revision })}</DialogTitle>
          <DialogDescription>{t("object.rollout.confirmDesc", { revision })}</DialogDescription>
        </DialogHeader>
        {busy && !preview && !error && <p className="text-sm text-muted-foreground">{t("object.rollout.previewing")}</p>}
        {error && <Notice kind="error">{error}</Notice>}
        {result ? (
          <ChangeList changes={[result]} />
        ) : unchanged ? (
          <Notice kind="info">{t("object.rollout.unchanged", { revision })}</Notice>
        ) : (
          preview && (
            <>
              <DiffView diff={preview.diff ?? ""} className="max-h-80" />
              <p className="text-xs text-muted-foreground">{t("object.rollout.managedHint")}</p>
            </>
          )
        )}
        <DialogFooter>
          {result || unchanged ? (
            <Button onClick={props.onClose}>{t("common.close")}</Button>
          ) : (
            <>
              <Button variant="outline" disabled={busy && !!preview} onClick={props.onClose}>
                {t("common.cancel")}
              </Button>
              <Button disabled={busy || !preview} onClick={() => void run()}>
                {t("object.rollout.button")}
              </Button>
            </>
          )}
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}
