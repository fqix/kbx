// Kubernetes display helpers: status colors, ages, quantities and object links.
import { dateLocale, t } from "@/i18n";

/** How a status reads at a glance. */
export type Tone = "success" | "warning" | "error" | "info" | "muted";

const ERROR = /(err|fail|crashloop|backoff|oomkilled|evicted|lost|notready|not ready|unhealthy|invalid|denied|unknown|deadline|imagepull)/i;
const WARNING = /(pending|creating|initializing|init:|terminating|updating|progressing|waiting|released|containercreating|podinitializing|suspended|unschedulable|schedulingdisabled|uninstall)/i;
const SUCCESS = /^(running|ready|active|bound|available|succeeded|completed|complete|true|healthy|established|scheduled|deployed)$/i;
const MUTED = /^(scaled to zero|none|<none>|false|superseded)$/i;

/** Picks a tone for a status word as kubectl or the overview shows it. */
export function statusTone(status: string): Tone {
  const s = status.trim();
  if (!s) return "muted";
  if (MUTED.test(s)) return "muted";
  if (ERROR.test(s)) return "error";
  if (WARNING.test(s)) return "warning";
  if (SUCCESS.test(s)) return "success";
  return "muted";
}

export const TONE_TEXT: Record<Tone, string> = {
  success: "text-success",
  warning: "text-warning",
  error: "text-destructive",
  info: "text-info",
  muted: "text-muted-foreground",
};

export const TONE_VAR: Record<Tone, string> = {
  success: "var(--success)",
  warning: "var(--warning)",
  error: "var(--destructive)",
  info: "var(--info)",
  muted: "var(--muted-foreground)",
};

/** Colors a "have/want" cell: green when complete, amber otherwise. */
function ratioTone(cell: string): Tone | null {
  const m = /^(\d+)\/(\d+)$/.exec(cell.trim());
  if (!m) return null;
  const [have, want] = [Number(m[1]), Number(m[2])];
  if (want === 0) return "muted";
  return have >= want ? "success" : "warning";
}

/** Picks a color for a cell of a server table by its column, or null to leave it plain. */
export function cellTone(column: string, cell: string): Tone | null {
  switch (column) {
    case "Status":
    case "Phase":
      return statusTone(cell);
    case "Ready":
    case "Completions":
      return ratioTone(cell) ?? (/^(true|false)$/i.test(cell) ? statusTone(cell) : null);
    case "Restarts":
      return /^0\b/.test(cell) ? null : /^\d/.test(cell) ? "warning" : null;
    default:
      return null;
  }
}

/** Short age like kubectl prints it: 45s, 12m, 5h, 3d, 2y. */
export function age(iso: string | undefined | null): string {
  if (!iso) return "";
  const s = Math.max(0, Math.floor((Date.now() - new Date(iso).getTime()) / 1000));
  if (s < 120) return `${s}s`;
  const m = Math.floor(s / 60);
  if (m < 120) return `${m}m`;
  const h = Math.floor(m / 60);
  if (h < 48) return `${h}h`;
  const d = Math.floor(h / 24);
  if (d < 730) return `${d}d`;
  return `${Math.floor(d / 365)}y`;
}

/** A timestamp with its age, for detail rows. */
export function timeWithAge(iso: string | undefined | null): string {
  if (!iso) return "";
  return t("common.timeWithAge", { time: new Date(iso).toLocaleString(dateLocale()), age: age(iso) });
}

export function formatCores(cores: number): string {
  if (cores === 0) return "0";
  if (cores < 1) return `${Math.round(cores * 1000)}m`;
  return `${Number(cores.toFixed(2))}`;
}

export function formatBytes(bytes: number): string {
  const units = ["B", "KiB", "MiB", "GiB", "TiB", "PiB"];
  let v = bytes;
  let i = 0;
  while (v >= 1024 && i < units.length - 1) {
    v /= 1024;
    i++;
  }
  return `${Number(v.toFixed(v < 10 && i > 0 ? 1 : 0))} ${units[i]}`;
}

/** An object to show in the details drawer. */
export interface ObjectTarget {
  resource: string; // anything the backend resolves: pods, deployments.v1.apps, replicaset.apps
  kind: string;
  namespace: string;
  name: string;
  tab?: DrawerTab; // the tab to open on; the overview by default
}

export type DrawerTab = "overview" | "yaml" | "events" | "logs";

export function targetKey(t: ObjectTarget): string {
  return `${t.resource}:${t.namespace}/${t.name}`;
}

/** The API group of a resource as the frontend names it: pods, deployments.v1.apps, replicaset.apps. */
export function groupOfResource(resource: string): string {
  const parts = resource.split(".");
  if (parts.length >= 3 && /^v\d/.test(parts[1])) return parts.slice(2).join(".");
  return parts.slice(1).join(".");
}

/** Names a kind so the backend resolves it: the lowercase kind (its singular resource) with its group. */
export function kindResource(apiVersion: string | undefined, kind: string): string {
  const slash = (apiVersion ?? "").indexOf("/");
  const group = slash > 0 ? apiVersion!.slice(0, slash) : "";
  return group ? `${kind.toLowerCase()}.${group}` : kind.toLowerCase();
}
