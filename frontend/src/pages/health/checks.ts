// What the health check looks at, as the backend names it (kube.Health).
import type { Health } from "@/api";
import { useT } from "@/i18n";

export const EVENTS = "Warning events";
const CERTIFICATES = "Certificates";
const DEVICES = "Devices";
export const ALERTS = "Alerts"; // apart from the checks in the result

/**
 * What a result says on the whole. Without a problem it is only "ok" when
 * everything could be read: a connection that may read nothing finds nothing.
 */
export function verdict(h: Health): "problems" | "ok" | "partial" | "unchecked" {
  if (h.problems) return "problems";
  const checks = h.checks ?? [];
  if (!checks.some((c) => c.note)) return "ok";
  return checks.every((c) => c.note && c.total === 0) ? "unchecked" : "partial";
}

/** Names a check in the UI language; kind names stay as they are. */
export function useCheckLabel(): (kind: string) => string {
  const t = useT();
  return (kind) => (kind === EVENTS ? t("health.events") : kind === CERTIFICATES ? t("health.certificates") : kind === DEVICES ? t("health.devices") : kind === ALERTS ? t("health.alerts") : kind);
}
