// Cluster (or namespace) overview: node health, CPU and memory requests (and
// live usage, with metrics-server) against what nodes can allocate, workloads by status and recent warnings.
// It reloads every 30 seconds while open; objects open in the details drawer.
import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { LoaderCircleIcon, RefreshCwIcon, ServerIcon } from "lucide-react";
import { Cell, Pie, PieChart, PolarAngleAxis, RadialBar, RadialBarChart } from "recharts";
import { BrowseService, errorMessage, type ConnectionView, type Overview, type Usage, type WorkloadStats } from "@/api";
import { Notice } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Tip } from "@/components/ui/tooltip";
import { useT } from "@/i18n";
import { GPUTotals } from "@/pages/gpu/GPUTotals";
import { ObjectDrawer } from "@/pages/object/ObjectDrawer";
import { MetricsCharts } from "@/pages/object/details/MetricsCharts";
import { cn } from "@/utils";
import { formatBytes, formatCores, TONE_TEXT, TONE_VAR, type ObjectTarget, type Tone } from "@/utils/k8s";
import { forgetMissingNamespaces, useNamespace } from "@/utils/namespaces";

const ALL = "__all__";
const REFRESH_MS = 30_000;

// Colors of the overview's statuses (see workloadStatuses in the backend).
// The status words come from the backend and are shown as they are.
const STATUS_TONE: Record<string, Tone> = {
  Running: "success",
  Ready: "success",
  Active: "success",
  Succeeded: "info",
  Scheduled: "info",
  Pending: "warning",
  Updating: "warning",
  Suspended: "warning",
  Failed: "error",
  "Not ready": "error",
  Unknown: "error",
  "Scaled to zero": "muted",
};

export function OverviewPage(props: { conn: ConnectionView; onOpenList: (resource: string, title: string) => void; onOpenGPUs: () => void }) {
  const t = useT();
  const { conn } = props;
  const [namespaces, setNamespaces] = useState<string[]>([]);
  const [namespace, setNamespace] = useNamespace(conn); // the same on every page of the connection; "" is all
  const [ov, setOv] = useState<Overview | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [drawer, setDrawer] = useState<ObjectTarget[]>([]);
  const [version, setVersion] = useState(0);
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
    try {
      const o = await BrowseService.Overview(conn.id, namespace);
      if (id !== request.current) return;
      setOv(o);
      setError("");
      setVersion((v) => v + 1);
    } catch (e) {
      if (id === request.current) setError(errorMessage(e));
    } finally {
      if (id === request.current) setLoading(false);
    }
  }, [conn.id, namespace]);

  useEffect(() => {
    void load();
    const timer = window.setInterval(() => document.visibilityState === "visible" && void load(), REFRESH_MS);
    return () => window.clearInterval(timer);
  }, [load]);

  const shownNS = ov && ov.namespace === namespace ? ov : null; // hide a result for another namespace while loading

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 items-center gap-2.5 border-b border-border/75 bg-muted/20 px-4 py-2">
        <span className="text-[13.5px] font-semibold tracking-tight">{t("overview.title")}</span>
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
        <span className="rounded-md bg-muted/60 px-2 py-0.5 text-[11px] text-muted-foreground">{t("overview.refreshes")}</span>
        <Tip label={t("common.reload")}>
          <Button variant="ghost" size="icon-sm" aria-label={t("common.reload")} onClick={() => void load()}>
            {loading ? <LoaderCircleIcon className="animate-spin text-primary" /> : <RefreshCwIcon />}
          </Button>
        </Tip>
      </div>
      <div className="relative flex min-h-0 flex-1">
        <div className="h-full min-w-0 flex-1 overflow-y-auto p-4">
          {error && <Notice kind="error" className="mb-3">{error}</Notice>}
          {!shownNS && !error && (
            <div className="flex items-center gap-2 text-sm text-muted-foreground">
              <LoaderCircleIcon className="size-4 animate-spin" /> {t("common.loading")}
            </div>
          )}
          {shownNS && (
            <div className="@container flex flex-col gap-4">
              {(shownNS.errors ?? []).map((e) => (
                <Notice key={e} kind="warning">
                  {t("overview.couldNotLoad", { what: e })}
                </Notice>
              ))}
              {shownNS.truncated && <Notice kind="info">{t("overview.truncated")}</Notice>}
              {/* by the width of the page, not the window: the sidebar and the chat take their share */}
              <div className="grid grid-cols-1 gap-4 @3xl:grid-cols-2 @min-[69rem]:grid-cols-3">
                <NodesCard ov={shownNS} onOpen={() => props.onOpenList("nodes", "nodes")} />
                <UsageCard title="CPU" usage={shownNS.cpu} live={shownNS.metrics} format={(v) => (v >= 1 ? t("overview.cores", { value: formatCores(v) }) : formatCores(v))} />
                <UsageCard title={t("overview.memory")} usage={shownNS.memory} live={shownNS.metrics} format={formatBytes} />
              </div>
              {(shownNS.gpus ?? []).length > 0 && (
                <Card title={t("gpu.title")} onTitle={props.onOpenGPUs}>
                  <GPUTotals totals={shownNS.gpus ?? []} />
                </Card>
              )}
              <div className="grid grid-cols-1 gap-4 md:grid-cols-2 xl:grid-cols-4">
                {(shownNS.workloads ?? []).map((w) => (
                  <WorkloadCard key={w.kind} w={w} onOpen={() => props.onOpenList(w.resource, w.resource.split(".")[0])} />
                ))}
              </div>
              <Card title={shownNS.namespace ? t("overview.namespaceMetrics", { namespace: shownNS.namespace }) : t("overview.clusterMetrics")}>
                <MetricsCharts
                  request={{ conn_id: conn.id, kind: shownNS.namespace ? "namespace" : "cluster", namespace: shownNS.namespace, name: "", pods: [] }}
                />
              </Card>
              <Warnings ov={shownNS} onOpen={(t) => setDrawer([t])} />
            </div>
          )}
        </div>
        <ObjectDrawer conn={conn} stack={drawer} version={version} onNavigate={setDrawer} />
      </div>
    </div>
  );
}

export function Card(props: { title: string; children: ReactNode; aside?: ReactNode; onTitle?: () => void; className?: string }) {
  return (
    <div className={cn("rounded-xl border border-border/85 bg-card p-4 shadow-2xs transition-colors hover:border-border", props.className)}>
      <div className="mb-3 flex items-center gap-2">
        {props.onTitle ? (
          <button className="text-[13px] font-semibold tracking-tight transition-colors hover:text-primary" onClick={props.onTitle}>
            {props.title}
          </button>
        ) : (
          <span className="text-[13px] font-semibold tracking-tight">{props.title}</span>
        )}
        <div className="flex-1" />
        {props.aside}
      </div>
      {props.children}
    </div>
  );
}

export function TableCard(props: { title: string; note?: string; head: string[]; rows: ReactNode[][] }) {
  return (
    <Card title={props.title} className="p-0 [&>div:first-child]:px-4 [&>div:first-child]:pt-4">
      <div className="overflow-x-auto">
        <table className="w-full text-[13px]">
          <thead className="bg-muted/35 text-left text-[11px] font-semibold tracking-wider text-muted-foreground uppercase">
            <tr>
              {props.head.map((h) => (
                <th key={h} className="px-3 py-2 font-semibold whitespace-nowrap first:pl-4">
                  {h}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {props.rows.map((r, i) => (
              <tr key={i} className="border-t border-border/55 align-top transition-colors hover:bg-primary/[0.04] dark:hover:bg-white/[0.03]">
                {r.map((c, j) => (
                  <td key={j} className="px-3 py-2 tabular-nums first:pl-4">
                    {c}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {props.note && <p className="px-4 pt-2 pb-3 text-xs text-muted-foreground">{props.note}</p>}
    </Card>
  );
}

// a row of its own above CPU and memory while three cards do not fit
const NODES_SPAN = "@3xl:col-span-2 @min-[69rem]:col-span-1";

function NodesCard({ ov, onOpen }: { ov: Overview; onOpen: () => void }) {
  const t = useT();
  const n = ov.nodes;
  if (!n) {
    return (
      <Card title="Nodes" className={NODES_SPAN}>
        <p className="text-sm text-muted-foreground">{ov.namespace ? t("overview.nodes.totalsForAll") : t("overview.nodes.cannotList")}</p>
      </Card>
    );
  }
  const notReady = n.total - n.ready;
  return (
    <Card title="Nodes" className={NODES_SPAN} onTitle={onOpen} aside={<ServerIcon className="size-4 text-muted-foreground" />}>
      <div className="flex items-baseline gap-2">
        <span className="text-3xl font-semibold tabular-nums">{n.ready}</span>
        <span className="text-muted-foreground">{t("overview.nodes.ready", { total: n.total })}</span>
      </div>
      <div className="mt-2 flex flex-col gap-0.5 text-sm">
        {notReady > 0 && <span className="text-destructive">{t("overview.nodes.notReady", { count: notReady })}</span>}
        {n.unschedulable > 0 && <span className="text-warning">{t("overview.nodes.cordoned", { count: n.unschedulable })}</span>}
        {notReady === 0 && n.unschedulable === 0 && <span className="text-success">{t("overview.nodes.healthy")}</span>}
      </div>
    </Card>
  );
}

function UsageCard({ title, usage, live, format }: { title: string; usage: Usage; live: boolean; format: (v: number) => string }) {
  const t = useT();
  const base = usage.allocatable;
  const pct = (v: number) => (base > 0 ? Math.round((v / base) * 100) : 0);
  // rings from the inside out (recharts stacks them in data order): usage, requests, limits
  const data = [
    ...(live ? [{ name: "Usage", value: Math.min(pct(usage.usage), 100), fill: "var(--success)" }] : []),
    { name: "Requests", value: Math.min(pct(usage.requests), 100), fill: "var(--info)" },
    { name: "Limits", value: Math.min(pct(usage.limits), 100), fill: pct(usage.limits) > 100 ? "var(--warning)" : "var(--muted-foreground)" },
  ];
  const headline = live ? { value: pct(usage.usage), label: t("overview.usage.used") } : { value: pct(usage.requests), label: t("overview.usage.requested") };
  return (
    <Card title={title}>
      <div className="flex items-center gap-4">
        {base > 0 && (
          <div className="relative size-28 shrink-0">
            <RadialBarChart width={112} height={112} innerRadius={live ? 24 : 30} outerRadius={54} barSize={live ? 7 : 9} data={data} startAngle={90} endAngle={-270}>
              <PolarAngleAxis type="number" domain={[0, 100]} tick={false} axisLine={false} />
              <RadialBar dataKey="value" background={{ fill: "var(--muted)" }} cornerRadius={5} isAnimationActive={false} />
            </RadialBarChart>
            <div className="absolute inset-0 flex flex-col items-center justify-center">
              <span className="text-lg font-semibold tabular-nums">{headline.value}%</span>
              <span className="text-[10px] text-muted-foreground">{headline.label}</span>
            </div>
          </div>
        )}
        <dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1 text-sm">
          {live && (
            <>
              <dt className="flex items-center gap-1.5 text-muted-foreground">
                <span className="size-2 rounded-full bg-success" /> {t("overview.usage.usage")}
              </dt>
              <dd className="whitespace-nowrap tabular-nums">
                {format(usage.usage)}
                {base > 0 && <span className="text-muted-foreground"> ({pct(usage.usage)}%)</span>}
              </dd>
            </>
          )}
          <dt className="flex items-center gap-1.5 text-muted-foreground">
            <span className="size-2 rounded-full bg-info" /> {t("overview.usage.requests")}
          </dt>
          <dd className="whitespace-nowrap tabular-nums">
            {format(usage.requests)}
            {base > 0 && <span className="text-muted-foreground"> ({pct(usage.requests)}%)</span>}
          </dd>
          <dt className="flex items-center gap-1.5 text-muted-foreground">
            <span className={cn("size-2 rounded-full", pct(usage.limits) > 100 ? "bg-warning" : "bg-muted-foreground")} /> {t("overview.usage.limits")}
          </dt>
          <dd className={cn("whitespace-nowrap tabular-nums", pct(usage.limits) > 100 && "text-warning")}>
            {format(usage.limits)}
            {base > 0 && <span className="text-muted-foreground"> ({pct(usage.limits)}%)</span>}
          </dd>
          {base > 0 && (
            <>
              <dt className="text-muted-foreground">{t("overview.usage.allocatable")}</dt>
              <dd className="whitespace-nowrap tabular-nums">{format(usage.allocatable)}</dd>
              <dt className="text-muted-foreground">{t("overview.usage.capacity")}</dt>
              <dd className="whitespace-nowrap tabular-nums">{format(usage.capacity)}</dd>
            </>
          )}
        </dl>
      </div>
      <p className="mt-2 text-xs text-muted-foreground">{live ? t("overview.usage.live") : t("overview.usage.notLive")}</p>
    </Card>
  );
}

function WorkloadCard({ w, onOpen }: { w: WorkloadStats; onOpen: () => void }) {
  const statuses = w.statuses ?? [];
  const data = statuses.filter((s) => s.count > 0).map((s) => ({ name: s.status, value: s.count, fill: TONE_VAR[STATUS_TONE[s.status] ?? "muted"] }));
  return (
    <Card title={plural(w.kind)} onTitle={onOpen}>
      {w.error ? (
        <p className="text-sm break-words text-muted-foreground" title={w.error}>
          {w.error.length > 140 ? w.error.slice(0, 140) + "…" : w.error}
        </p>
      ) : (
        <div className="flex items-center gap-4">
          <div className="relative size-24 shrink-0">
            <PieChart width={96} height={96}>
              {data.length > 0 ? (
                <Pie data={data} dataKey="value" innerRadius={30} outerRadius={46} paddingAngle={data.length > 1 ? 2 : 0} stroke="none" isAnimationActive={false}>
                  {data.map((d) => (
                    <Cell key={d.name} fill={d.fill} />
                  ))}
                </Pie>
              ) : (
                <Pie data={[{ value: 1 }]} dataKey="value" innerRadius={30} outerRadius={46} stroke="none" fill="var(--muted)" isAnimationActive={false} />
              )}
            </PieChart>
            <div className="absolute inset-0 flex items-center justify-center text-lg font-semibold tabular-nums">{w.total}</div>
          </div>
          <ul className="flex flex-col gap-0.5 text-sm">
            {statuses.map((s) => (
              <li key={s.status} className={cn("flex items-center gap-1.5", s.count === 0 && "text-muted-foreground/60")}>
                <span className="size-2 rounded-full" style={{ background: s.count ? TONE_VAR[STATUS_TONE[s.status] ?? "muted"] : "var(--muted)" }} />
                <span>{s.status}</span>
                <span className="ml-1 tabular-nums">{s.count}</span>
              </li>
            ))}
          </ul>
        </div>
      )}
    </Card>
  );
}

function plural(kind: string): string {
  return kind.endsWith("s") ? kind + "es" : kind + "s";
}

function Warnings({ ov, onOpen }: { ov: Overview; onOpen: (t: ObjectTarget) => void }) {
  const t = useT();
  const ws = ov.warnings ?? [];
  return (
    <Card title={ws.length ? t("overview.warnings.titleCount", { count: ws.length }) : t("overview.warnings.title")} className="p-0 [&>div:first-child]:px-4 [&>div:first-child]:pt-4">
      {ws.length === 0 ? (
        <p className="px-4 pb-4 text-sm text-success">{t("overview.warnings.none")}</p>
      ) : (
        <div className="overflow-x-auto">
          <table className="w-full text-[13px]">
            <thead className="bg-muted/35 text-left text-[11px] font-semibold tracking-wider text-muted-foreground uppercase">
              <tr>
                {[
                  t("overview.warnings.lastSeen"),
                  t("overview.warnings.object"),
                  ...(ov.namespace ? [] : [t("common.namespace")]),
                  t("common.reason"),
                  t("overview.warnings.count"),
                  t("common.message"),
                ].map((h) => (
                  <th key={h} className="px-3 py-2 font-semibold whitespace-nowrap first:pl-4">
                    {h}
                  </th>
                ))}
              </tr>
            </thead>
            <tbody>
              {ws.map((w, i) => (
                <tr key={i} className="border-t border-border/55 align-top transition-colors hover:bg-primary/[0.04] dark:hover:bg-white/[0.03]">
                  <td className="py-2 pr-3 pl-4 whitespace-nowrap text-muted-foreground">{w.age}</td>
                  <td className="px-3 py-2">
                    <div className="flex max-w-[210px] gap-1" title={`${w.kind} ${w.name}`}>
                      <span className="shrink-0 text-muted-foreground">{w.kind}</span>
                      {w.resource ? (
                        <button data-keeps-drawer className="min-w-0 truncate font-medium text-primary hover:underline" onClick={() => onOpen({ resource: w.resource, kind: w.kind, namespace: w.namespace, name: w.name })}>
                          {w.name}
                        </button>
                      ) : (
                        <span className="min-w-0 truncate">{w.name}</span>
                      )}
                    </div>
                  </td>
                  {!ov.namespace && <td className="max-w-[160px] truncate px-3 py-2 text-muted-foreground" title={w.namespace}>{w.namespace}</td>}
                  <td className={cn("px-3 py-2 font-medium whitespace-nowrap", TONE_TEXT.warning)}>{w.reason}</td>
                  <td className="px-3 py-2 tabular-nums">{w.count}</td>
                  <td className="selectable min-w-[210px] px-3 py-2 text-xs wrap-anywhere text-muted-foreground">{w.message}</td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      )}
    </Card>
  );
}
