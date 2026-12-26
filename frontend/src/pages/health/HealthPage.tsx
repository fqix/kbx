// The health check of a cluster, or of one namespace: what is not healthy, the
// certificates that end soon, the alerts that fire and the Warning events of
// the last hour. It runs when opened and on request, as it reads a lot;
// objects open in the details drawer and can be diagnosed.
import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { LoaderCircleIcon, RefreshCwIcon, StethoscopeIcon } from "lucide-react";
import { BrowseService, errorMessage, type ConnectionView, type Health, type HealthCheck, type HealthProblem } from "@/api";
import { Notice } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Tip } from "@/components/ui/tooltip";
import { useT } from "@/i18n";
import { DiagnoseDialog } from "@/pages/object/DiagnoseDialog";
import { canDiagnose, ObjectDrawer } from "@/pages/object/ObjectDrawer";
import { Status } from "@/pages/object/details/parts";
import { TableCard } from "@/pages/overview/OverviewPage";
import { cn } from "@/utils";
import { statusTone, TONE_TEXT, type ObjectTarget, type Tone } from "@/utils/k8s";
import { ALERTS, EVENTS, useCheckLabel, verdict } from "./checks";
import { forgetMissingNamespaces, useNamespace } from "@/utils/namespaces";

const ALL = "__all__";

export function HealthPage({ conn }: { conn: ConnectionView }) {
  const t = useT();
  const label = useCheckLabel();
  const [namespaces, setNamespaces] = useState<string[]>([]);
  const [namespace, setNamespace] = useNamespace(conn); // the same on every page of the connection; "" is all
  const [health, setHealth] = useState<Health | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [drawer, setDrawer] = useState<ObjectTarget[]>([]);
  const [version, setVersion] = useState(0);
  const [diagnose, setDiagnose] = useState<HealthProblem | null>(null);
  const page = useRef<HTMLDivElement>(null);
  const request = useRef(0);

  useEffect(() => {
    BrowseService.Namespaces(conn.id)
      .then((l) => {
        setNamespaces(l ?? []);
        forgetMissingNamespaces(conn.id, l ?? []);
      })
      .catch(() => setNamespaces([conn.default_namespace || "default"])); // may not list them: the one it is meant for
  }, [conn.id, conn.default_namespace]);

  const load = useCallback(async () => {
    const id = ++request.current;
    setLoading(true);
    setError("");
    try {
      const h = await BrowseService.Health(conn.id, namespace);
      if (id !== request.current) return;
      setHealth(h);
      setVersion((v) => v + 1);
    } catch (e) {
      if (id === request.current) setError(errorMessage(e));
    } finally {
      if (id === request.current) setLoading(false);
    }
  }, [conn.id, namespace]);
  useEffect(() => void load(), [load]);

  const shown = health && health.namespace === namespace ? health : null; // hide a result for another namespace while loading
  const checks = shown?.checks ?? [];
  const alerts = shown?.alerts;
  const firing = alerts?.firing ?? [];
  const show = (kind: string) => page.current?.querySelector(`[data-check="${kind}"]`)?.scrollIntoView({ block: "start", behavior: "smooth" });

  const objectCells = (p: HealthProblem): ReactNode[] => [
    <div className="flex min-w-40 items-start gap-1">
      {p.resource ? (
        <button data-keeps-drawer className="text-left font-medium wrap-anywhere text-primary hover:underline" onClick={() => setDrawer([{ resource: p.resource, kind: p.kind, namespace: p.namespace, name: p.name }])}>
          {p.name}
        </button>
      ) : (
        <span className="wrap-anywhere">{p.name}</span>
      )}
      {p.resource && canDiagnose(p.kind, p.resource) && (
        <Tip label={t("health.diagnose")}>
          <Button variant="ghost" size="icon-sm" className="-my-1 size-6 shrink-0 text-muted-foreground" aria-label={`${t("health.diagnose")} ${p.name}`} onClick={() => setDiagnose(p)}>
            <StethoscopeIcon className="size-3.5" />
          </Button>
        </Tip>
      )}
    </div>,
    ...(namespace ? [] : [p.namespace || "-"]),
  ];
  const detail = (text: string) => <div className="selectable min-w-[210px] text-xs wrap-anywhere text-muted-foreground">{text || "-"}</div>;
  const table = (c: HealthCheck) => {
    const problems = c.problems ?? [];
    const events = c.kind === EVENTS;
    const nsHead = namespace ? [] : [t("common.namespace")];
    return (
      <div key={c.kind} data-check={c.kind} className="scroll-mt-4">
        <TableCard
          title={`${label(c.kind)} (${c.found})`}
          note={c.found > problems.length ? t("health.more", { shown: problems.length, count: c.found }) : undefined}
          head={events ? [t("health.kind"), t("common.name"), ...nsHead, t("common.reason"), t("health.count"), t("common.message")] : [t("common.name"), ...nsHead, t("common.reason"), t("health.detail")]}
          rows={problems.map((p) => [
            ...(events ? [p.kind] : []),
            ...objectCells(p),
            <Reason value={p.reason} />,
            ...(events ? [p.count] : []),
            detail(p.detail),
          ])}
        />
      </div>
    );
  };

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 items-center gap-2.5 border-b border-border/75 bg-muted/20 px-4 py-2">
        <span className="text-[13.5px] font-semibold tracking-tight">{t("health.title")}</span>
        <Select value={namespace || ALL} onValueChange={(ns) => setNamespace(ns === ALL ? "" : ns)}>
          <SelectTrigger className="h-8 w-52">
            <SelectValue />
          </SelectTrigger>
          <SelectContent>
            <SelectItem value={ALL}>{t("common.allNamespaces")}</SelectItem>
            {(!namespace || namespaces.includes(namespace) ? namespaces : [namespace, ...namespaces]).map((n) => (
              <SelectItem key={n} value={n}>
                {n}
              </SelectItem>
            ))}
          </SelectContent>
        </Select>
        <div className="flex-1" />
        <Button variant="outline" size="sm" disabled={loading} onClick={() => void load()}>
          {loading ? <LoaderCircleIcon className="animate-spin text-primary" /> : <RefreshCwIcon />} {t("health.again")}
        </Button>
      </div>
      <div className="relative flex min-h-0 flex-1">
        <div ref={page} className="h-full min-w-0 flex-1 overflow-y-auto p-4">
          {error && <Notice kind="error" className="mb-3">{error}</Notice>}
          {!shown && !error && (
            <div className="flex items-center gap-2 text-sm text-muted-foreground">
              <LoaderCircleIcon className="size-4 animate-spin" /> {t("health.checking")}
            </div>
          )}
          {shown && (
            <div className="flex flex-col gap-4">
              <Verdict health={shown} />
              <div className="grid grid-cols-[repeat(auto-fill,minmax(180px,1fr))] gap-2.5">
                {checks.map((c) => (
                  <Tile key={c.kind} title={label(c.kind)} found={c.found} hint={c.kind === EVENTS} total={c.total} totalLabel={c.kind === EVENTS ? t("health.eventsTotal", { count: c.total }) : undefined} note={c.note} onClick={() => show(c.kind)} />
                ))}
                {alerts && (
                  <Tile
                    title={label(ALERTS)}
                    found={alerts.found}
                    total={alerts.rules}
                    totalLabel={t("health.rules", { count: alerts.rules })}
                    note={alerts.error || (alerts.rules === 0 ? t("health.noRules") : undefined)}
                    onClick={() => show(ALERTS)}
                  />
                )}
              </div>
              {checks.filter((c) => c.found > 0 && c.kind !== EVENTS).map(table)}
              {firing.length > 0 && (
                <div data-check={ALERTS} className="scroll-mt-4">
                  <TableCard
                    title={`${label(ALERTS)} (${firing.length})`}
                    head={[t("common.name"), t("health.severity"), t("common.namespace"), t("health.since"), t("health.detail")]}
                    rows={firing.map((a) => [
                      <span className="font-medium wrap-anywhere">{a.name}</span>,
                      <span className={cn("font-medium", a.severity === "critical" || a.severity === "error" ? "text-destructive" : a.severity === "none" || a.severity === "info" ? "text-muted-foreground" : "text-warning")}>{a.severity || "-"}</span>,
                      a.namespace || "-",
                      a.age,
                      detail(a.summary),
                    ])}
                  />
                </div>
              )}
              {checks.filter((c) => c.found > 0 && c.kind === EVENTS).map(table)}
              <p className="text-xs text-muted-foreground">{t("health.about")}</p>
            </div>
          )}
        </div>
        <ObjectDrawer conn={conn} stack={drawer} version={version} onNavigate={setDrawer} />
      </div>
      {diagnose && (
        <DiagnoseDialog conn={conn} objRef={{ conn_id: conn.id, resource: diagnose.resource, namespace: diagnose.namespace, name: diagnose.name }} kind={diagnose.kind} onClose={() => setDiagnose(null)} />
      )}
    </div>
  );
}

function Verdict({ health }: { health: Health }) {
  const t = useT();
  switch (verdict(health)) {
    case "problems":
      return <Notice kind="warning">{t("health.problems", { count: health.problems })}</Notice>;
    case "ok":
      return <Notice kind="success">{t("health.none")}</Notice>;
    case "partial":
      return <Notice kind="info">{t("health.partial")}</Notice>;
    case "unchecked":
      return <Notice kind="warning">{t("health.unchecked")}</Notice>;
  }
}

// Reasons of the health check itself, which are not statuses of Kubernetes.
const REASON_TONE: Record<string, Tone> = { Expired: "error", Unreadable: "error", NotAvailable: "error" };

/** Why an object is listed. All of them need a look, so none is shown muted. */
function Reason({ value }: { value: string }) {
  if (statusTone(value) !== "muted") return <Status value={value} />;
  return <span className={cn("font-medium", TONE_TEXT[REASON_TONE[value] ?? "warning"])}>{value}</span>;
}

/** One check: how many were looked at, how many need a look, and why it is incomplete. With hint, what it finds is no problem by itself. */
function Tile(props: { title: string; found: number; total: number; totalLabel?: string; hint?: boolean; note?: string; onClick: () => void }) {
  const t = useT();
  const { found, note } = props;
  const unread = !!note && props.total === 0;
  return (
    <button
      type="button"
      disabled={found === 0}
      title={note}
      onClick={props.onClick}
      className="flex min-w-0 flex-col items-start gap-0.5 rounded-lg border border-border/85 bg-card px-3 py-2 text-left shadow-2xs transition-colors enabled:hover:border-primary/40"
    >
      <span className="w-full truncate text-xs text-muted-foreground">{props.title}</span>
      <span className={cn("text-[13px] font-semibold", unread ? "text-muted-foreground" : found === 0 ? "text-success" : props.hint ? "text-warning" : "text-destructive")}>
        {unread ? t("health.notChecked") : found === 0 ? t("health.ok") : props.hint ? found : t("health.found", { count: found })}
      </span>
      <span className="w-full truncate text-[11px] text-muted-foreground">{note || (props.totalLabel ?? t("health.checked", { count: props.total }))}</span>
    </button>
  );
}
