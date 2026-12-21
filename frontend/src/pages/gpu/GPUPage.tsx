// The GPUs of a cluster: what each node offers and has left, the pods that
// hold them, and those that wait for them. It reloads every 30 seconds while
// open; nodes and pods open in the details drawer.
import { useCallback, useEffect, useRef, useState, type ReactNode } from "react";
import { LoaderCircleIcon, RefreshCwIcon } from "lucide-react";
import { BrowseService, errorMessage, type ConnectionView, type GPUPod, type GPUView } from "@/api";
import { Notice } from "@/components/common";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Tip } from "@/components/ui/tooltip";
import { useT } from "@/i18n";
import { ObjectDrawer } from "@/pages/object/ObjectDrawer";
import { Status } from "@/pages/object/details/parts";
import { Card } from "@/pages/overview/OverviewPage";
import type { ObjectTarget } from "@/utils/k8s";
import { GPUTotals, SharedBadge } from "./GPUTotals";

const REFRESH_MS = 30_000;

export function GPUPage({ conn }: { conn: ConnectionView }) {
  const t = useT();
  const [view, setView] = useState<GPUView | null>(null);
  const [error, setError] = useState("");
  const [loading, setLoading] = useState(false);
  const [drawer, setDrawer] = useState<ObjectTarget[]>([]);
  const [version, setVersion] = useState(0);
  const request = useRef(0);

  const load = useCallback(async () => {
    const id = ++request.current;
    setLoading(true);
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
  const link = (target: ObjectTarget) => (
    <button data-keeps-drawer className="min-w-40 text-left font-medium wrap-anywhere text-primary hover:underline" onClick={() => setDrawer([target])}>
      {target.name}
    </button>
  );
  const podLink = (p: GPUPod) => link({ resource: "pods", kind: "Pod", namespace: p.namespace, name: p.name });
  const nodeLink = (name: string) => link({ resource: "nodes", kind: "Node", namespace: "", name });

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
                            {r.shared && <SharedBadge />}
                            {r.unhealthy > 0 && <Badge variant="destructive">{t("gpu.unhealthy", { count: r.unhealthy })}</Badge>}
                            {r.physical > 0 && <span className="text-xs whitespace-nowrap text-muted-foreground">{t("gpu.physical", { count: r.physical })}</span>}
                          </span>,
                          r.requested,
                          r.allocatable,
                          <span className={n.ready && !n.unschedulable && r.allocatable > r.requested ? "text-success" : "text-muted-foreground"}>{Math.max(0, r.allocatable - r.requested)}</span>,
                        ]),
                      )}
                    />
                  )}
                  {pods.length === 0 ? (
                    <p className="text-sm text-muted-foreground">{t("gpu.noPods")}</p>
                  ) : (
                    <TableCard
                      title={t("gpu.pods", { count: pods.length })}
                      head={["Pod", t("common.namespace"), "Node", t("gpu.columns.requests"), t("common.status"), "Age"]}
                      rows={pods.map((p) => [podLink(p), p.namespace, nodeLink(p.node ?? ""), <Requests pod={p} />, <Status value={p.status} />, p.age])}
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

/** What a pod requests, a line each: the GPUs, and their memory and cores. */
function Requests({ pod }: { pod: GPUPod }) {
  return (
    <div className="flex flex-col font-mono text-xs">
      {(pod.requests ?? []).map((r) => (
        <span key={r.name} className="whitespace-nowrap">
          {r.name} <span className="font-semibold">{r.value}</span>
        </span>
      ))}
    </div>
  );
}

function TableCard(props: { title: string; head: string[]; rows: ReactNode[][] }) {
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
    </Card>
  );
}
