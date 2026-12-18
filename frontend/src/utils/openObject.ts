// The object whose details are open, so the AI chat can offer to refer to it.
import { useEffect, useSyncExternalStore } from "react";
import type { ObjectTarget } from "@/utils/k8s";

export type OpenObject = { connId: string; target: ObjectTarget };

let current: OpenObject | null = null;
const listeners = new Set<() => void>();

function set(o: OpenObject | null) {
  current = o;
  listeners.forEach((l) => l());
}

/** Announces the object shown while the calling component is mounted. */
export function useAnnounceObject(connId: string, target: ObjectTarget | undefined) {
  const { resource, kind, namespace, name } = target ?? {};
  useEffect(() => {
    if (!resource || !name) return;
    const o: OpenObject = { connId, target: { resource, kind: kind ?? "", namespace: namespace ?? "", name } };
    set(o);
    return () => {
      if (current === o) set(null);
    };
  }, [connId, resource, kind, namespace, name]);
}

export function useOpenObject(): OpenObject | null {
  return useSyncExternalStore(
    (l) => {
      listeners.add(l);
      return () => listeners.delete(l);
    },
    () => current,
  );
}
