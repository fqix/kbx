// Live usage from metrics-server for the details panel, refreshed every 30s.
import { useEffect, useState } from "react";
import { BrowseService, type UsageList, type UsageValue } from "@/api";
import { t } from "@/i18n";
import { formatBytes, formatCores } from "@/utils/k8s";

const REFRESH_MS = 30_000;

/** Loads a usage list now and every 30s; null until loaded or when the call fails. */
function usePolled(load: () => Promise<UsageList>, deps: unknown[]): UsageList | null {
  const [usage, setUsage] = useState<UsageList | null>(null);
  useEffect(() => {
    let alive = true;
    const run = () =>
      load()
        .then((u) => alive && setUsage(u))
        .catch(() => alive && setUsage(null));
    void run();
    const t = window.setInterval(() => document.visibilityState === "visible" && void run(), REFRESH_MS);
    return () => {
      alive = false;
      window.clearInterval(t);
    };
  }, deps); // eslint-disable-line react-hooks/exhaustive-deps
  return usage;
}

/** Usage of a pod's containers, by container name. */
export function useContainerUsage(connId: string, namespace: string, pod: string): UsageList | null {
  return usePolled(() => BrowseService.ContainerUsage(connId, namespace, pod), [connId, namespace, pod]);
}

/** Usage of all nodes, with what each can allocate. */
export function useNodeUsage(connId: string): UsageList | null {
  return usePolled(() => BrowseService.Usage(connId, "nodes", ""), [connId]);
}

/** "120m CPU, 64 MiB memory", with shares of a base when given. */
export function usageText(u: UsageValue, of?: UsageValue): string {
  const part = (v: number, base: number | undefined, format: (n: number) => string) =>
    base ? t("details.usage.share", { value: format(v), base: format(base), percent: Math.round((v / base) * 100) }) : format(v);
  return t("details.usage.text", { cpu: part(u.cpu, of?.cpu, formatCores), memory: part(u.memory, of?.memory, formatBytes) });
}

/** Usage by name, as the bindings type a Go map. */
export type UsageMap = { [name: string]: UsageValue | undefined };

export function sumUsage(items: UsageMap | null | undefined): UsageValue {
  return Object.values(items ?? {}).reduce<UsageValue>((a, v) => ({ cpu: a.cpu + (v?.cpu ?? 0), memory: a.memory + (v?.memory ?? 0) }), { cpu: 0, memory: 0 });
}
