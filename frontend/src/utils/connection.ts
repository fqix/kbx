// Helpers that describe connections for display.
import type { ConnectionView } from "@/api";
import { maskHost } from "@/utils";

/** What to call a connection on screen: its alias if it has one. MCP clients use the name. */
export function connLabel(c: { name: string; alias?: string }): string {
  return c.alias || c.name;
}

/** Where a connection points: the API server, and the SSH host it goes through. */
export function describeTarget(c: ConnectionView): string {
  const server = c.cluster?.server ?? "";
  return c.mode === "ssh-tunnel" ? `ssh ${c.ssh?.host ?? ""} → ${server}` : server;
}

/** describeTarget with host names partly masked, for the welcome page. */
export function maskedTarget(c: ConnectionView): string {
  return c.mode === "ssh-tunnel" ? `ssh ${maskHost(c.ssh?.host ?? "")}` : maskHost(c.cluster?.server ?? "");
}

/** A URL with its password hidden. */
export function withoutPassword(url: string): string {
  return url.replace(/^(\w+:\/\/[^:@/]*):.*@/, "$1:***@");
}
