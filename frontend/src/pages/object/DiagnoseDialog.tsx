// The diagnosis of an object and the pods behind it: the likely causes of what
// is wrong, each with its evidence and the next thing to check. It can be handed to the
// AI chat as an attachment.
import { useCallback, useEffect, useState } from "react";
import { BotMessageSquareIcon, CircleAlertIcon, CircleCheckIcon, InfoIcon, LoaderCircleIcon, RefreshCwIcon, TriangleAlertIcon } from "lucide-react";
import { BrowseService, errorMessage, type ConnectionView, type Diagnosis, type Finding, type ObjectRef } from "@/api";
import { Notice } from "@/components/common";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Tip } from "@/components/ui/tooltip";
import { useT, type MessageKey } from "@/i18n";
import { askAI } from "@/utils/askAI";

export function DiagnoseDialog(props: { conn: ConnectionView; objRef: ObjectRef; kind: string; onClose: () => void }) {
  const t = useT();
  const { objRef, kind } = props;
  const [d, setD] = useState<Diagnosis | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);

  const run = useCallback(async () => {
    setLoading(true);
    setError("");
    try {
      setD(await BrowseService.Diagnose(objRef));
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoading(false);
    }
  }, [objRef.conn_id, objRef.resource, objRef.namespace, objRef.name]); // eslint-disable-line react-hooks/exhaustive-deps -- a new ref object each render
  useEffect(() => void run(), [run]);

  const ask = () => {
    if (!d) return;
    askAI({
      connId: props.conn.id,
      text: t("object.diagnose.askText", { kind, name: objRef.name, namespace: objRef.namespace }),
      attachment: { name: `diagnosis-${kind.toLowerCase()}-${objRef.name}.md`, data: report(d) },
    });
    props.onClose();
  };

  return (
    <Dialog open onOpenChange={(o) => !o && props.onClose()}>
      <DialogContent className="flex max-h-[calc(100vh-4rem)] flex-col sm:max-w-3xl" aria-describedby={undefined}>
        <DialogHeader>
          <DialogTitle>{t("object.diagnose.title", { kind, name: objRef.name })}</DialogTitle>
          {d && d.kind !== "Pod" && d.total > 0 && (
            <p className="text-sm text-muted-foreground">{t("object.diagnose.podsUnhealthy", { count: d.unhealthy, total: d.total })}</p>
          )}
        </DialogHeader>
        <div className="min-h-0 flex-1 overflow-y-auto pr-1">
          {error && <Notice kind="error">{error}</Notice>}
          {!d && !error && (
            <p className="flex items-center gap-2 text-sm text-muted-foreground">
              <LoaderCircleIcon className="size-4 animate-spin" /> {t("object.diagnose.running")}
            </p>
          )}
          {d && (
            <div className="flex flex-col gap-4">
              {d.healthy && <Notice kind="success">{t("object.diagnose.healthy")}</Notice>}
              {(d.findings ?? []).length > 0 && (
                <section>
                  <h3 className="mb-2 text-xs font-semibold tracking-wide text-muted-foreground uppercase">{t("object.diagnose.workload", { kind: d.kind })}</h3>
                  <Findings findings={d.findings ?? []} />
                </section>
              )}
              {(d.pods ?? []).map((p) => (
                <section key={p.name}>
                  <h3 className="mb-2 flex flex-wrap items-baseline gap-x-2 text-sm">
                    <span className="font-semibold">Pod {p.name}</span>
                    <span className="text-xs text-muted-foreground">
                      {p.status}
                      {p.node && ` · ${p.node}`}
                    </span>
                  </h3>
                  <Findings findings={p.findings ?? []} />
                </section>
              ))}
              {(d.notes ?? []).map((n) => (
                <Notice key={n} kind="info">
                  {n}
                </Notice>
              ))}
              <p className="text-xs text-muted-foreground">{t("object.diagnose.note")}</p>
            </div>
          )}
        </div>
        <DialogFooter>
          <Button variant="ghost" size="sm" disabled={loading} onClick={() => void run()}>
            {loading ? <LoaderCircleIcon className="animate-spin" /> : <RefreshCwIcon />} {t("object.diagnose.again")}
          </Button>
          <Tip label={t("object.diagnose.askAITip")}>
            <span>
              <Button size="sm" disabled={!d} onClick={ask}>
                <BotMessageSquareIcon /> {t("object.diagnose.askAI")}
              </Button>
            </span>
          </Tip>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** A finding's text in the user's language, by its code; the backend's English otherwise. */
function useWords() {
  const t = useT();
  return (f: Finding, part: "title" | "hint") => {
    const key = `object.diagnose.codes.${f.code}.${part}` as MessageKey;
    const s = t(key, f.params ?? {});
    return s === key ? (part === "title" ? f.title : (f.hint ?? "")) : s || (part === "hint" ? (f.hint ?? "") : f.title);
  };
}

function Findings({ findings }: { findings: Finding[] }) {
  const t = useT();
  const words = useWords();
  return (
    <div className="flex flex-col gap-2">
      {findings.map((f, i) => {
        const hint = words(f, "hint");
        return (
          <div key={i} className="rounded-lg border border-border/80 bg-card p-3">
            <div className="flex items-start gap-2">
              <SeverityIcon severity={f.severity} />
              <div className="min-w-0 flex-1">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-sm font-medium">{words(f, "title")}</span>
                  {f.container && <Badge variant="secondary">{t("object.diagnose.container", { name: f.container })}</Badge>}
                </div>
                {f.detail && <p className="selectable mt-1 text-xs wrap-anywhere text-muted-foreground">{f.detail}</p>}
                {(f.evidence ?? []).length > 0 && (
                  <pre className="selectable mt-2 max-h-48 overflow-auto rounded-md bg-muted/40 px-2 py-1.5 font-mono text-[11px] leading-relaxed whitespace-pre-wrap [font-variant-ligatures:none]">
                    {(f.evidence ?? []).join("\n")}
                  </pre>
                )}
                {hint && (
                  <p className="mt-2 text-xs">
                    <span className="font-medium">{t("object.diagnose.next")}</span>
                    {hint}
                  </p>
                )}
              </div>
            </div>
          </div>
        );
      })}
    </div>
  );
}

function SeverityIcon({ severity }: { severity: string }) {
  const t = useT();
  const label = t(`object.diagnose.severity.${severity}` as MessageKey);
  if (severity === "error") return <CircleAlertIcon aria-label={label} className="mt-0.5 size-4 shrink-0 text-destructive" />;
  if (severity === "warning") return <TriangleAlertIcon aria-label={label} className="mt-0.5 size-4 shrink-0 text-warning" />;
  if (severity === "info") return <InfoIcon aria-label={label} className="mt-0.5 size-4 shrink-0 text-info" />;
  return <CircleCheckIcon className="mt-0.5 size-4 shrink-0 text-success" />;
}

/** The diagnosis as Markdown for the AI, in the backend's English. */
function report(d: Diagnosis): string {
  const lines = [`# Diagnosis of ${d.kind} ${d.namespace}/${d.name}`, ""];
  if (d.kind !== "Pod" && d.total > 0) lines.push(`${d.unhealthy} of ${d.total} pods unhealthy.`, "");
  const findings = (fs: Finding[]) => {
    for (const f of fs) {
      lines.push(`- [${f.severity}] ${f.title}${f.container ? ` (container ${f.container})` : ""}`);
      if (f.detail) lines.push(`  ${f.detail}`);
      for (const e of f.evidence ?? []) lines.push(`  > ${e}`);
      if (f.hint) lines.push(`  Next: ${f.hint}`);
    }
  };
  findings(d.findings ?? []);
  for (const p of d.pods ?? []) {
    lines.push("", `## Pod ${p.name} (${p.status}${p.node ? `, node ${p.node}` : ""})`, "");
    findings(p.findings ?? []);
  }
  for (const n of d.notes ?? []) lines.push("", `Note: ${n}`);
  return lines.join("\n");
}
