// Small helpers shared across the app.
import { clsx, type ClassValue } from "clsx";
import { twMerge } from "tailwind-merge";

/** Merges Tailwind class names (shadcn/ui convention). */
export function cn(...inputs: ClassValue[]) {
  return twMerge(clsx(inputs));
}

/**
 * Go []byte fields travel as base64; these convert to and from PEM text.
 * PEM armour is ASCII, so typographic dashes that macOS text substitution may
 * insert while typing ("--" becomes an em dash) are turned back into hyphens.
 */
export function textToBase64(text: string): string {
  const bytes = new TextEncoder().encode(text.replace(/\u2014/g, "--").replace(/\u2013/g, "-"));
  let bin = "";
  bytes.forEach((b) => (bin += String.fromCharCode(b)));
  return btoa(bin);
}

export function base64ToText(b64: string | null | undefined): string {
  if (!b64) return "";
  const bin = atob(b64);
  const bytes = Uint8Array.from(bin, (c) => c.charCodeAt(0));
  return new TextDecoder().decode(bytes);
}

/** Splits a comma / newline separated list, dropping blanks. */
export function splitList(text: string): string[] {
  return text
    .split(/[\n,]/)
    .map((s) => s.trim())
    .filter(Boolean);
}

export function joinList(items: string[] | null | undefined): string {
  return (items ?? []).join(", ");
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
