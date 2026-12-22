// The columns of the resource lists: which ones there are, and which of them
// the user shows in what order, remembered on this computer by resource type.
import { groupOfResource } from "@/utils/k8s";

const COLUMNS_KEY = "theseus.columns";

/** What the user changed for a resource type; columns are named by their keys. */
export interface ColumnSettings {
  hidden: string[]; // of the columns shown by default
  shown: string[]; // of the wide ones, which are not
  labels: string[]; // a column for each, by label key
  order: string[]; // may name columns this cluster does not have; empty is the natural order
}

export const DEFAULT_COLUMNS: ColumnSettings = { hidden: [], shown: [], labels: [], order: [] };

/** A column a list can show. */
export interface Column {
  key: string;
  name: string;
  kind: "server" | "wide" | "live" | "label";
  cell: number; // index in the cells of a row; -1 if it has none (yet)
}

/** The columns of a loaded table, those of the requested labels last. */
export interface TableColumns {
  columns: string[];
  wide: number[];
  labels: string[];
}

const labelKey = (label: string) => `label:${label}`;

/** Every column there is, in the natural order: the server's, live ones, labels. The first one (mostly Name) stays first and visible. */
export function availableColumns(table: TableColumns | null, live: string[], labels: string[]): Column[] {
  const out: Column[] = [];
  const server = table ? table.columns.slice(0, table.columns.length - table.labels.length) : [];
  server.forEach((name, i) => {
    // case differs between the API server (IP) and what is read from kubectl's output (Ip)
    let key = name.toLowerCase();
    if (out.some((c) => c.key === key)) key += `#${i}`;
    out.push({ key, name, kind: table!.wide.includes(i) ? "wide" : "server", cell: i });
  });
  live.forEach((name) => out.push({ key: `live:${name.toLowerCase()}`, name, kind: "live", cell: -1 }));
  labels.forEach((label) => {
    const i = table?.labels.indexOf(label) ?? -1;
    out.push({ key: labelKey(label), name: label, kind: "label", cell: i < 0 ? -1 : server.length + i });
  });
  return out;
}

/** The saved order with the columns it lacks put after the ones they naturally follow. */
function fullOrder(columns: Column[], saved: string[]): string[] {
  const out = [...saved];
  columns.forEach((c, i) => {
    if (!out.includes(c.key)) out.splice(i === 0 ? 0 : out.indexOf(columns[i - 1].key) + 1, 0, c.key);
  });
  return out;
}

/** The columns in the user's order; the first one stays first. */
export function orderColumns(columns: Column[], s: ColumnSettings): Column[] {
  if (columns.length === 0) return columns;
  const order = fullOrder(columns, s.order);
  const [first, ...rest] = columns;
  return [first, ...rest.sort((a, b) => order.indexOf(a.key) - order.indexOf(b.key))];
}

export function isShown(c: Column, s: ColumnSettings): boolean {
  return c.kind === "wide" ? s.shown.includes(c.key) : !s.hidden.includes(c.key);
}

export function toggleColumn(c: Column, s: ColumnSettings): ColumnSettings {
  const field = c.kind === "wide" ? "shown" : "hidden";
  const keys = s[field];
  return { ...s, [field]: keys.includes(c.key) ? keys.filter((k) => k !== c.key) : [...keys, c.key] };
}

/** Moves a column one place among the ones there are; those of other clusters keep theirs. */
export function moveColumn(columns: Column[], s: ColumnSettings, key: string, by: 1 | -1): ColumnSettings {
  const present = orderColumns(columns, s).map((c) => c.key);
  const other = present[present.indexOf(key) + by];
  if (!other) return s;
  const order = fullOrder(columns, s.order).filter((k) => k !== key);
  order.splice(order.indexOf(other) + (by > 0 ? 1 : 0), 0, key);
  return { ...s, order };
}

export function addLabel(label: string, s: ColumnSettings): ColumnSettings {
  if (s.labels.includes(label)) return s;
  // last, wherever the columns before it were moved
  return { ...s, labels: [...s.labels, label], order: s.order.length > 0 ? [...s.order, labelKey(label)] : [] };
}

export function removeLabel(label: string, s: ColumnSettings): ColumnSettings {
  const without = (keys: string[]) => keys.filter((k) => k !== labelKey(label));
  return { ...s, labels: s.labels.filter((l) => l !== label), hidden: without(s.hidden), order: without(s.order) };
}

const LABEL_NAME = /^[A-Za-z0-9]([-A-Za-z0-9_.]{0,61}[A-Za-z0-9])?$/;
const LABEL_PREFIX = /^[a-z0-9]([-a-z0-9]*[a-z0-9])?(\.[a-z0-9]([-a-z0-9]*[a-z0-9])?)*$/;

/** Whether Kubernetes accepts the label key: a name, optionally with a DNS prefix. */
export function validLabelKey(label: string): boolean {
  const slash = label.indexOf("/");
  const prefix = label.slice(0, Math.max(slash, 0));
  return LABEL_NAME.test(label.slice(slash + 1)) && (slash < 0 || (prefix.length <= 253 && LABEL_PREFIX.test(prefix)));
}

/** Versions of a type share their settings. */
function settingsKey(resource: string): string {
  const group = groupOfResource(resource);
  const plural = resource.split(".")[0];
  return group ? `${plural}.${group}` : plural;
}

function loadAll(): Record<string, unknown> {
  try {
    const all = JSON.parse(localStorage.getItem(COLUMNS_KEY) ?? "null") as { v?: number; resources?: unknown } | null;
    return all?.v === 1 && all.resources && typeof all.resources === "object" ? (all.resources as Record<string, unknown>) : {};
  } catch {
    return {};
  }
}

/** The settings saved for a resource type; anything malformed is dropped. */
export function loadColumns(resource: string): ColumnSettings {
  const s = (loadAll()[settingsKey(resource)] ?? {}) as Partial<Record<keyof ColumnSettings, unknown>>;
  const strings = (v: unknown) => (Array.isArray(v) ? [...new Set(v.filter((x): x is string => typeof x === "string"))] : []);
  return { hidden: strings(s.hidden), shown: strings(s.shown), labels: strings(s.labels).filter(validLabelKey), order: strings(s.order) };
}

export function saveColumns(resource: string, s: ColumnSettings) {
  const resources = loadAll();
  if (isDefault(s)) delete resources[settingsKey(resource)];
  else resources[settingsKey(resource)] = s;
  localStorage.setItem(COLUMNS_KEY, JSON.stringify({ v: 1, resources }));
}

export function isDefault(s: ColumnSettings): boolean {
  return Object.values(s).every((keys: string[]) => keys.length === 0);
}
