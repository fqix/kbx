// GPUs by resource: how many are requested and free. Used by the overview and the GPU page.
import type { GPUTotal } from "@/api";
import { Badge } from "@/components/ui/badge";
import { Tip } from "@/components/ui/tooltip";
import { useT } from "@/i18n";
import { cn } from "@/utils";

export function SharedBadge() {
  const t = useT();
  return (
    <Tip label={t("gpu.sharedTip")}>
      <span>
        <Badge variant="secondary">{t("gpu.shared")}</Badge>
      </span>
    </Tip>
  );
}

export function DRABadge() {
  const t = useT();
  return (
    <Tip label={t("gpu.draTip")}>
      <span>
        <Badge variant="outline">{t("gpu.dra")}</Badge>
      </span>
    </Tip>
  );
}

export function GPUTotals({ totals }: { totals: GPUTotal[] }) {
  const t = useT();
  return (
    <div className="grid grid-cols-1 gap-x-8 gap-y-3 @3xl:grid-cols-2">
      {totals.map((r) => {
        const share = r.allocatable > 0 ? Math.min(r.requested / r.allocatable, 1) : 0;
        return (
          <div key={r.name} className="min-w-0">
            <div className="flex items-center gap-2 text-[13px]">
              <span className="min-w-0 truncate font-mono text-xs" title={r.name}>
                {r.name}
              </span>
              {r.dra && <DRABadge />}
              {r.shared && <SharedBadge />}
              <span className="ml-auto whitespace-nowrap tabular-nums">
                {r.allocatable > 0 || r.requested === 0 ? t("gpu.totals", { requested: r.requested, allocatable: r.allocatable }) : t("gpu.requestedOnly", { requested: r.requested })}
              </span>
              {r.unavailable > 0 && (
                <Tip label={t("gpu.unavailableTip")}>
                  <span className="font-medium whitespace-nowrap text-destructive tabular-nums">{t("gpu.unavailable", { count: r.unavailable })}</span>
                </Tip>
              )}
              {r.allocatable > 0 && (
                <Tip label={t("gpu.freeTip")}>
                  <span className={cn("font-medium whitespace-nowrap tabular-nums", r.free > 0 ? "text-success" : "text-warning")}>{t("gpu.free", { count: r.free })}</span>
                </Tip>
              )}
            </div>
            {r.allocatable > 0 && (
              <div className="mt-1.5 flex h-1.5 justify-between overflow-hidden rounded-full bg-muted">
                <div className="h-full rounded-full bg-info" style={{ width: `${share * 100}%` }} />
                {r.unavailable > 0 && <div className="h-full rounded-full bg-destructive/60" style={{ width: `${(r.unavailable / r.allocatable) * 100}%` }} />}
              </div>
            )}
          </div>
        );
      })}
    </div>
  );
}
