// Metrics history from the cluster's Prometheus: CPU, memory and network
// charts for a pod, a workload's pods, a node, a namespace or the cluster,
// and GPU charts where NVIDIA's DCGM exporter has data for it.
import { useEffect, useState } from "react";
import { Area, AreaChart, CartesianGrid, ResponsiveContainer, Tooltip as ChartTooltip, XAxis, YAxis } from "recharts";
import { BrowseService, errorMessage, type MetricsRequest, type MetricsResult, type MetricSeries } from "@/api";
import { dateLocale, useT } from "@/i18n";
import { cn } from "@/utils";
import { age, formatBytes, formatCores } from "@/utils/k8s";

const RANGES = [
  { label: "1h", minutes: 60 },
  { label: "6h", minutes: 360 },
  { label: "24h", minutes: 1440 },
  { label: "7d", minutes: 10080 },
];
const REFRESH_MS = 60_000;

type Req = Omit<MetricsRequest, "minutes">;

export function MetricsCharts({ request, className }: { request: Req; className?: string }) {
  const t = useT();
  const [minutes, setMinutes] = useState(60);
  const [result, setResult] = useState<MetricsResult | null>(null);
  const [error, setError] = useState("");
  const key = JSON.stringify(request);

  useEffect(() => {
    let alive = true;
    const load = () =>
      BrowseService.Metrics({ ...request, minutes })
        .then((r) => {
          if (!alive) return;
          setResult(r);
          setError("");
        })
        .catch((e) => alive && setError(errorMessage(e)));
    void load();
    const timer = window.setInterval(() => document.visibilityState === "visible" && void load(), REFRESH_MS);
    return () => {
      alive = false;
      window.clearInterval(timer);
    };
  }, [key, minutes]); // eslint-disable-line react-hooks/exhaustive-deps

  if (error) return <p className="text-sm text-destructive">{error}</p>;
  if (!result) return <p className="text-sm text-muted-foreground">{t("details.metrics.loading")}</p>;
  if (!result.available) return <p className="text-sm text-muted-foreground">{t("details.metrics.unavailable", { error: result.error })}</p>;
  const series = (name: string) => result.series?.find((s) => s.name === name);
  // no GPU, or no DCGM exporter, over the whole range
  const hasGPU = ["gpu_util", "gpu_memory"].some((n) => (series(n)?.points?.length ?? 0) > 0);
  const time = (ts: number) => new Date(ts * 1000).toLocaleTimeString(dateLocale(), minutes > 1440 ? { month: "numeric", day: "numeric" } : { hour: "2-digit", minute: "2-digit" });
  return (
    <div className={cn("flex flex-col gap-3", className)}>
      <div className="flex items-center gap-2">
        <div className="flex rounded-lg border border-border/70 bg-muted/65 p-0.5">
          {RANGES.map((r) => (
            <button
              key={r.label}
              type="button"
              onClick={() => setMinutes(r.minutes)}
              className={cn(
                "rounded-md px-2 py-0.5 text-xs font-medium transition-all",
                minutes === r.minutes ? "bg-background text-foreground shadow-2xs ring-1 ring-border/70" : "text-muted-foreground hover:text-foreground",
              )}
            >
              {r.label}
            </button>
          ))}
        </div>
        <span className="ml-auto text-[11px] text-muted-foreground">{t("details.metrics.from", { source: result.source })}</span>
      </div>
      <Chart title="CPU" lines={[{ s: series("cpu"), color: "var(--info)", label: t("details.metrics.used") }]} format={formatCores} time={time} />
      <Chart title={t("details.metrics.memory")} lines={[{ s: series("memory"), color: "var(--success)", label: t("details.metrics.workingSet") }]} format={formatBytes} time={time} />
      <Chart
        title={t("details.metrics.network")}
        lines={[
          { s: series("net_rx"), color: "var(--info)", label: t("details.metrics.received") },
          { s: series("net_tx"), color: "var(--warning)", label: t("details.metrics.sent") },
        ]}
        format={(v) => `${formatBytes(v)}/s`}
        time={time}
      />
      {hasGPU && (
        <>
          <Chart title={t("details.metrics.gpuUtil")} lines={[{ s: series("gpu_util"), color: "var(--info)", label: t("details.metrics.average") }]} format={(v) => `${Math.round(v * 100)}%`} time={time} />
          <Chart title={t("details.metrics.gpuMemory")} lines={[{ s: series("gpu_memory"), color: "var(--success)", label: t("details.metrics.used") }]} format={formatBytes} time={time} />
        </>
      )}
    </div>
  );
}

function Chart(props: { title: string; lines: { s?: MetricSeries; color: string; label: string }[]; format: (v: number) => string; time: (ts: number) => string }) {
  const t = useT();
  // merge the series on their timestamps
  const rows = new Map<number, Record<string, number>>();
  props.lines.forEach((l, i) => {
    for (const [ts, v] of l.s?.points ?? []) {
      const row = rows.get(ts) ?? { ts };
      row[`v${i}`] = v;
      rows.set(ts, row);
    }
  });
  const data = [...rows.values()].sort((a, b) => a.ts - b.ts);
  const last = props.lines.map((l) => {
    const pts = l.s?.points ?? [];
    if (!pts.length) return "-";
    const [ts, v] = pts[pts.length - 1];
    // not a current value when the series has stopped
    return l.s?.stopped ? t("details.metrics.stopped", { value: props.format(v), age: age(new Date(ts * 1000).toISOString()) }) : props.format(v);
  });
  return (
    <div>
      <div className="mb-1 flex items-baseline gap-3 text-xs">
        <span className="font-medium">{props.title}</span>
        {props.lines.map((l, i) => (
          <span key={l.label} className="flex items-center gap-1 text-muted-foreground">
            <span className="size-2 rounded-full" style={{ background: l.color }} />
            {l.label} {last[i]}
          </span>
        ))}
      </div>
      {data.length === 0 ? (
        <p className="text-xs text-muted-foreground">{t("details.metrics.noData")}</p>
      ) : (
        <ResponsiveContainer width="100%" height={110}>
        <AreaChart data={data} margin={{ top: 4, right: 8, bottom: 0, left: 0 }}>
          <CartesianGrid strokeDasharray="3 3" stroke="var(--border)" vertical={false} />
          <XAxis dataKey="ts" tickFormatter={props.time} tick={{ fontSize: 10, fill: "var(--muted-foreground)" }} minTickGap={40} stroke="var(--border)" />
          <YAxis tickFormatter={(v: number) => props.format(v)} tick={{ fontSize: 10, fill: "var(--muted-foreground)" }} width={64} stroke="var(--border)" />
          <ChartTooltip
            labelFormatter={(ts) => new Date(Number(ts) * 1000).toLocaleString(dateLocale())}
            formatter={(v, name) => [props.format(Number(v)), props.lines[Number(String(name).slice(1))]?.label ?? name]}
            contentStyle={{ background: "var(--popover)", border: "1px solid var(--border)", borderRadius: 8, boxShadow: "0 8px 24px rgb(0 0 0 / 0.14)", fontSize: 12 }}
          />
          {props.lines.map((l, i) => (
            <Area key={i} type="monotone" dataKey={`v${i}`} stroke={l.color} fill={l.color} fillOpacity={0.15} strokeWidth={1.5} isAnimationActive={false} dot={false} />
          ))}
        </AreaChart>
        </ResponsiveContainer>
      )}
    </div>
  );
}
