// The GPUs of a cluster: what each node offers and has left, the pods that
// hold them, and those that wait for them, and with NVIDIA's DCGM exporter
// what they use now. It reloads every 30 seconds while open; nodes and pods
// open in the details drawer.
import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { LoaderCircleIcon, RefreshCwIcon } from "lucide-react";
import { BrowseService, errorMessage, type ConnectionView, type GPUDevice, type GPUNodeResource, type GPUPod, type GPUPodUsage, type GPUUsage, type GPUView, type TaintedDevice } from "@/api";
import { Notice } from "@/components/common";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Tip } from "@/components/ui/tooltip";
import { useT } from "@/i18n";
import { ObjectDrawer } from "@/pages/object/ObjectDrawer";
import { Status, TaintEffect } from "@/pages/object/details/parts";
import { Card, TableCard } from "@/pages/overview/OverviewPage";
import { cn } from "@/utils";
import { formatBytes, type ObjectTarget } from "@/utils/k8s";
import { DRABadge, GPUTotals, SharedBadge } from "./GPUTotals";

const REFRESH_MS = 30_000;

export function GPUPage({ conn }: { conn: ConnectionView }) {
  const t = useT();
  const [view, setView] = useState<GPUView | null>(null);
  const [usage, setUsage] = useState<GPUUsage | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [drawer, setDrawer] = useState<ObjectTarget[]>([]);
  const [version, setVersion] = useState(0);
  const request = useRef(0);

  const load = useCallback(async () => {
    const id = ++request.current;
    setLoading(true);
    // utilization comes from Prometheus, which may be slow or fail: it never
    // holds back or hides what the API server has
    BrowseService.GPUUsage(conn.id)
      .catch((e): GPUUsage => ({ available: false, error: errorMessage(e), devices: [], pods: [] }))
      .then((u) => id === request.current && setUsage(u));
    try {
      const v = await BrowseService.GPUs(conn.id);
      if (id !== request.current) return;
      setView(v);
      setError("");
      setVersion((n) => n + 1);
    } catch (e) {
      if (id === request.current) setError(errorMessage(e));
    } finally {
      if (id === request.current) setLoading(false);
    }
  }, [conn.id]);

  useEffect(() => {
    void load();
    const timer = window.setInterval(() => document.visibilityState === "visible" && void load(), REFRESH_MS);
    return () => window.clearInterval(timer);
  }, [load]);

  const totals = view?.resources ?? [];
  const nodes = view?.nodes ?? [];
  const pods = view?.pods ?? [];
  const waiting = view?.waiting ?? [];
  const tainted = view?.tainted ?? [];
  const link = (target: ObjectTarget, text = target.name) => (
    <button data-keeps-drawer className="min-w-40 text-left font-medium wrap-anywhere text-primary hover:underline" onClick={() => setDrawer([target])}>
      {text}
    </button>
  );
  const podLink = (p: GPUPod) => link({ resource: "pods", kind: "Pod", namespace: p.namespace, name: p.name });
  const nodeLink = (name: string) => link({ resource: "nodes", kind: "Node", namespace: "", name });
  const devices = usage?.available ? (usage.devices ?? []) : [];
  const podUsage = new Map((usage?.available ? (usage.pods ?? []) : []).map((p) => [`${p.namespace}/${p.name}`, p]));

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 items-center gap-2.5 border-b border-border/75 bg-muted/20 px-4 py-2">
        <span className="text-[13.5px] font-semibold tracking-tight">{t("gpu.title")}</span>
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
          {!view && !error && (
            <div className="flex items-center gap-2 text-sm text-muted-foreground">
              <LoaderCircleIcon className="size-4 animate-spin" /> {t("common.loading")}
            </div>
          )}
          {view && (
            <div className="@container flex flex-col gap-4">
              {(view.errors ?? []).map((e) => (
                <Notice key={e} kind="warning">
                  {t("overview.couldNotLoad", { what: e })}
                </Notice>
              ))}
              {view.truncated && <Notice kind="info">{t("overview.truncated")}</Notice>}
              {totals.length === 0 && waiting.length === 0 ? (
                <Notice kind="info">{t("gpu.none")}</Notice>
              ) : (
                <>
                  <Card title={t("gpu.title")}>
                    <GPUTotals totals={totals} />
                    <p className="mt-3 text-xs text-muted-foreground">{t("gpu.note")}</p>
                  </Card>
                  {usage && !usage.available && <Notice kind="info">{t("gpu.usage.unavailable", { error: usage.error ?? "" })}</Notice>}
                  {devices.length > 0 && (
                    <TableCard
                      title={t("gpu.usage.title")}
                      note={t("gpu.usage.note", { source: usage?.source ?? "" })}
                      head={["Node", t("gpu.usage.columns.gpu"), t("gpu.columns.model"), t("gpu.usage.columns.util"), t("gpu.usage.columns.memory"), t("gpu.usage.columns.temperature"), t("gpu.usage.columns.power")]}
                      rows={devices.map((d, i) => [
                        (i === 0 || devices[i - 1].node !== d.node) && (d.node ? nodeLink(d.node) : "-"),
                        <span className="whitespace-nowrap">
                          {d.index}
                          {d.instance && <span className="ml-1.5 text-xs text-muted-foreground">{t("gpu.usage.mig", { id: d.instance })}</span>}
                        </span>,
                        d.model,
                        <Meter value={d.util} />,
                        <Memory device={d} />,
                        d.temperature == null ? "-" : `${Math.round(d.temperature)}°C`,
                        d.power == null ? "-" : `${Math.round(d.power)} W`,
                      ])}
                    />
                  )}
                  {waiting.length > 0 && (
                    <TableCard
                      title={t("gpu.waiting", { count: waiting.length })}
                      head={["Pod", t("common.namespace"), t("gpu.columns.requests"), t("common.reason"), "Age"]}
                      rows={waiting.map((p) => [
                        podLink(p),
                        p.namespace,
                        <Requests pod={p} />,
                        <div className="selectable min-w-[210px] text-xs wrap-anywhere">
                          <span className="font-medium text-warning">{p.reason}</span> <span className="text-muted-foreground">{p.message}</span>
                        </div>,
                        p.age,
                      ])}
                    />
                  )}
                  {nodes.length > 0 && (
                    <TableCard
                      title={t("gpu.nodes")}
                      head={["Node", t("gpu.columns.model"), t("gpu.columns.resource"), t("gpu.columns.requested"), t("gpu.columns.allocatable"), t("gpu.columns.free")]}
                      rows={nodes.flatMap((n) =>
                        (n.resources ?? []).map((r, i) => [
                          i === 0 && (
                            <span className="flex flex-wrap items-center gap-1.5">
                              {nodeLink(n.name)}
                              {!n.ready && <Status value="NotReady" />}
                              {n.unschedulable && <Badge variant="warning">SchedulingDisabled</Badge>}
                            </span>
                          ),
                          i === 0 && n.model,
                          <span className="flex flex-wrap items-center gap-1.5">
                            <span className="font-mono text-xs break-all">{r.name}</span>
                            {r.dra && <DRABadge />}
                            {r.shared && <SharedBadge />}
                            {r.unhealthy > 0 && <Badge variant="destructive">{t("gpu.unhealthy", { count: r.unhealthy })}</Badge>}
                            {r.unavailable > 0 && (
                              <Tip label={t("gpu.unavailableTip")}>
                                <span>
                                  <Badge variant="destructive">{t("gpu.unavailable", { count: r.unavailable })}</Badge>
                                </span>
                              </Tip>
                            )}
                            {r.physical > 0 && <span className="text-xs whitespace-nowrap text-muted-foreground">{t("gpu.physical", { count: r.physical })}</span>}
                          </span>,
                          r.requested,
                          r.allocatable,
                          <span className={n.ready && !n.unschedulable && free(r) > 0 ? "text-success" : "text-muted-foreground"}>{free(r)}</span>,
                        ]),
                      )}
                    />
                  )}
                  {tainted.length > 0 && (
                    <TableCard
                      title={t("gpu.tainted.title", { count: view.tainted_total })}
                      note={t("gpu.tainted.note") + (view.tainted_total > tainted.length ? " " + t("health.more", { shown: tainted.length, count: view.tainted_total }) : "")}
                      head={[t("gpu.tainted.device"), "Node", t("gpu.columns.resource"), t("gpu.tainted.taints"), t("common.status"), "Pod"]}
                      rows={tainted.map((d) => [
                        link({ resource: "resourceslices.resource.k8s.io", kind: "ResourceSlice", namespace: "", name: d.slice }, d.device),
                        d.node ? nodeLink(d.node) : "-",
                        <div className="min-w-32 font-mono text-xs wrap-anywhere">{d.resource}</div>,
                        <Taints device={d} rule={(name) => link({ resource: "devicetaintrules.resource.k8s.io", kind: "DeviceTaintRule", namespace: "", name })} />,
                        <span className={cn("whitespace-nowrap", d.blocked ? "text-destructive" : "text-muted-foreground")}>{t(d.allocated ? "gpu.tainted.inUse" : d.blocked ? "gpu.tainted.unavailable" : "gpu.tainted.usable")}</span>,
                        (d.pods ?? []).length === 0 ? "-" : (
                          <div className="flex flex-col">
                            {(d.pods ?? []).map((p) => (
                              <span key={`${p.namespace}/${p.name}`}>{link({ resource: "pods", kind: "Pod", namespace: p.namespace, name: p.name })}</span>
                            ))}
                          </div>
                        ),
                      ])}
                    />
                  )}
                  {pods.length === 0 ? (
                    <p className="text-sm text-muted-foreground">{t("gpu.noPods")}</p>
                  ) : (
                    <TableCard
                      title={t("gpu.pods", { count: pods.length })}
                      head={[
                        "Pod",
                        t("common.namespace"),
                        "Node",
                        t("gpu.columns.requests"),
                        ...(usage?.available ? [t("gpu.usage.columns.util"), t("gpu.usage.columns.memory")] : []),
                        t("common.status"),
                        "Age",
                      ]}
                      rows={pods.map((p) => [
                        podLink(p),
                        p.namespace,
                        nodeLink(p.node ?? ""),
                        <Requests pod={p} />,
                        ...(usage?.available ? podUsageCells(podUsage.get(`${p.namespace}/${p.name}`)) : []),
                        <Status value={p.status} />,
                        p.age,
                      ])}
                    />
                  )}
                </>
              )}
            </div>
          )}
        </div>
        <ObjectDrawer conn={conn} stack={drawer} version={version} onNavigate={setDrawer} />
      </div>
    </div>
  );
}

/** What a node has left of a resource; a tainted device that is not allocated is not free. */
const free = (r: GPUNodeResource) => Math.max(0, r.allocatable - r.requested - r.unavailable);

/** A device's taints, a line each, with the rule that sets it if it is not the driver. */
function Taints({ device, rule }: { device: TaintedDevice; rule: (name: string) => ReactNode }) {
  const t = useT();
  return (
    <div className="flex min-w-[210px] flex-col gap-1">
      {(device.taints ?? []).map((x, i) => (
        <div key={i} className="selectable flex flex-wrap items-center gap-x-1.5 text-xs">
          <span className="font-mono wrap-anywhere">
            {x.key}
            {x.value && `=${x.value}`}
          </span>
          <TaintEffect effect={x.effect} />
          {x.age && <span className="whitespace-nowrap text-muted-foreground">{t("gpu.tainted.since", { age: x.age })}</span>}
          {x.rule && (
            <span className="flex items-center gap-1 text-muted-foreground">
              {t("gpu.tainted.rule")} {rule(x.rule)}
            </span>
          )}
        </div>
      ))}
    </div>
  );
}

/** What a pod requests, a line each: the GPUs, and their memory and cores. */
function Requests({ pod }: { pod: GPUPod }) {
  const t = useT();
  return (
    <div className="flex flex-col font-mono text-xs">
      {(pod.requests ?? []).map((r) => (
        <span key={r.name} className="flex items-center gap-1.5 whitespace-nowrap">
          <span>
            {r.name} <span className="font-semibold">{r.dra && r.value === 0 ? t("gpu.all") : r.value}</span>
          </span>
          {r.dra && <DRABadge />}
        </span>
      ))}
    </div>
  );
}

/** The utilization and memory of a pod's GPUs; dashes when the exporter has none for it. */
function podUsageCells(u?: GPUPodUsage): ReactNode[] {
  return [<Meter value={u?.util} />, u?.memory_used == null ? "-" : <span className="whitespace-nowrap">{formatBytes(u.memory_used)}</span>];
}

/** A ratio as a percentage with a small bar. */
function Meter({ value, total }: { value?: number | null; total?: string }) {
  if (value == null) return <span className="text-muted-foreground">-</span>;
  const pct = Math.min(Math.max(value, 0), 1) * 100;
  return (
    <div className="flex min-w-28 items-center gap-2">
      <div className="h-1.5 w-16 shrink-0 overflow-hidden rounded-full bg-muted">
        <div className={cn("h-full rounded-full", pct >= 90 ? "bg-warning" : "bg-info")} style={{ width: `${pct}%` }} />
      </div>
      <span className="whitespace-nowrap">
        {Math.round(pct)}%{total && <span className="text-muted-foreground"> {total}</span>}
      </span>
    </div>
  );
}

/** The memory a GPU uses, of how much it has where that is known. */
function Memory({ device: d }: { device: GPUDevice }) {
  if (d.memory_used == null) return <span className="text-muted-foreground">-</span>;
  if (d.memory_total == null || d.memory_total <= 0) return <span className="whitespace-nowrap">{formatBytes(d.memory_used)}</span>;
  return <Meter value={d.memory_used / d.memory_total} total={`${formatBytes(d.memory_used)} / ${formatBytes(d.memory_total)}`} />;
}
