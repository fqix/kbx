// Small helpers shared across the app.
import { clsx, type ClassValue } from "clsx";
import { twMerge } from "tailwind-merge";

/** Merges Tailwind class names (shadcn/ui convention). */
export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}

/** Splits a comma / newline separated list, dropping blanks. */
export function splitList(text: string): string[] {
  return text
    .split(/[\n,]/)
    .map((s) => s.trim())
    .filter(Boolean);
}

/** Splits shell-like args on whitespace (no quoting); enough for ssh flags. */
export function splitArgs(text: string): string[] {
  return text.split(/\s+/).filter(Boolean);
}

/** Groups items by key, keeping first-seen key order. */
export function groupBy<T>(items: T[], key: (item: T) => string): [string, T[]][] {
  const groups = new Map<string, T[]>();
  for (const item of items) {
    const k = key(item);
    const list = groups.get(k);
    if (list) list.push(item);
    else groups.set(k, [item]);
  }
  return [...groups.entries()];
}

/**
 * Masks the middle of the host in a host name, user@host or URL, as DBX does on
 * its welcome page: scheme, user and port are kept.
 */
export function maskHost(s: string): string {
  const m = s.match(/^([a-z][a-z0-9+.-]*:\/\/)?([^@/]*@)?([^:/]+)(.*)$/i);
  if (!m) return s;
  const [, scheme = "", user = "", host, rest] = m;
  const masked = host.length <= 6 ? host : host.slice(0, 3) + "***" + host.slice(-3);
  return scheme + user + masked + rest;
}
