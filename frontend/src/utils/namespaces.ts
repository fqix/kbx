// The namespaces chosen for each connection, remembered on this computer. A
// connection has one choice that all its pages show: choosing in one of them
// changes the others too.
import { useCallback, useMemo, useSyncExternalStore } from "react";
import type { ConnectionView } from "@/api";

const NAMESPACES_KEY = "theseus.namespaces";

type Chosen = Record<string, string[]>; // by connection; [] is all, no entry is the connection's default

function load(): Chosen {
  try {
    const v = JSON.parse(localStorage.getItem(NAMESPACES_KEY) ?? "null") as unknown;
    if (!v || typeof v !== "object" || Array.isArray(v)) return {};
    return Object.fromEntries(Object.entries(v).filter(([, ns]) => Array.isArray(ns) && ns.every((n) => typeof n === "string"))) as Chosen;
  } catch {
    return {};
  }
}

let chosen = load();
const listeners = new Set<() => void>();
const subscribe = (listener: () => void) => {
  listeners.add(listener);
  return () => void listeners.delete(listener);
};

function store(connID: string, namespaces: string[] | undefined) {
  chosen = { ...chosen };
  if (namespaces) chosen[connID] = namespaces;
  else delete chosen[connID];
  localStorage.setItem(NAMESPACES_KEY, JSON.stringify(chosen));
  listeners.forEach((l) => l());
}

/** Chooses namespaces for a connection from outside its pages; [] is all. */
export function chooseNamespaces(connID: string, namespaces: string[]) {
  store(connID, namespaces);
}

/** The namespaces chosen for conn ([] is all) and how to choose others. */
export function useNamespaces(conn: ConnectionView): [string[], (namespaces: string[]) => void] {
  const stored = useSyncExternalStore(subscribe, () => chosen[conn.id]);
  const selected = useMemo(() => stored ?? (conn.default_namespace ? [conn.default_namespace] : []), [stored, conn.default_namespace]);
  const select = useCallback((namespaces: string[]) => store(conn.id, namespaces), [conn.id]);
  return [selected, select];
}

/** The same for a page that shows one namespace or, with "", all of them: of several chosen ones it shows the first. */
export function useNamespace(conn: ConnectionView): [string, (namespace: string) => void] {
  const [selected, select] = useNamespaces(conn);
  return [selected[0] ?? "", useCallback((namespace: string) => select(namespace ? [namespace] : []), [select])];
}

/** Where a new object of conn goes unless the user says otherwise: the first chosen namespace, or the connection's default. */
export function namespaceOf(conn: ConnectionView | undefined): string {
  return (conn && chosen[conn.id]?.[0]) || conn?.default_namespace || "default";
}

/** Forgets the chosen namespaces that the cluster does not have; with none left, the connection's default is shown again. */
export function forgetMissingNamespaces(connID: string, existing: string[]) {
  const before = chosen[connID];
  if (!before?.length || !existing.length) return;
  const left = before.filter((ns) => existing.includes(ns));
  if (left.length < before.length) store(connID, left.length ? left : undefined);
}
