// Helpers that describe connections for display.
import type { ConnectionView } from "@/api";
import { maskHost } from "@/utils";

/** What to call a connection on screen: its alias if it has one. MCP clients use the name. */
export function connLabel(c: { name: string; alias?: string }): string {
  return c.alias || c.name;
}

/** Where a connection points: the API server, or the remote host and context. */
export function describeTarget(c: ConnectionView): string {
  const ctx = c.remote?.cred_source === "kbx" ? c.cluster?.server : c.remote?.context || "current-context";
  switch (c.mode) {
    case "ssh-remote":
      return `ssh ${c.ssh?.host ?? ""} → ${ctx ?? ""}`;
    case "ssh-tunnel":
      return `ssh ${c.ssh?.host ?? ""} → ${c.cluster?.server ?? ""}`;
    default:
      return c.cluster?.server ?? "";
  }
}

/** describeTarget with host names partly masked, for the welcome page. */
export function maskedTarget(c: ConnectionView): string {
  switch (c.mode) {
    case "ssh-tunnel":
    case "ssh-remote":
      return `ssh ${maskHost(c.ssh?.host ?? "")}`;
    default:
      return maskHost(c.cluster?.server ?? "");
  }
}

/** A URL with its password hidden. */
export function withoutPassword(url: string): string {
  return url.replace(/^(\w+:\/\/[^:@/]*):.*@/, "$1:***@");
}
