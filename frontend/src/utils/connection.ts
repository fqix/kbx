// Helpers that describe connections for display.
import type { Connection, ConnectionView } from "@/api";
import { t } from "@/i18n";
import { maskHost } from "@/utils";

/** What to call a connection on screen: its alias if it has one. MCP clients use the name. */
export function connLabel(c: { name: string; alias?: string }): string {
  return c.alias || c.name;
}

/** Whether Theseus may only read through a connection, like model.Connection.ReadOnly. */
export function isReadOnly(c: Connection): boolean {
  return !!c.production || c.mode === "ssh-kubectl";
}

/** Why a connection is read-only. */
export function readOnlyReason(c: Connection): string {
  return c.production ? t("object.productionTip") : t("object.kubectlTip");
}

/** Where a connection points: the API server, and the SSH host it goes through. */
export function describeTarget(c: ConnectionView): string {
  const server = c.cluster?.server ?? "";
  if (c.mode === "ssh-kubectl") return `ssh ${c.ssh?.host ?? ""} → kubectl ${c.cluster ? `→ ${server}` : `--context ${c.kubectl?.context ?? ""}`}`;
  return c.mode === "ssh-tunnel" ? `ssh ${c.ssh?.host ?? ""} → ${server}` : server;
}

/** describeTarget with host names partly masked, for the welcome page. */
export function maskedTarget(c: ConnectionView): string {
  return c.mode !== "direct" ? `ssh ${maskHost(c.ssh?.host ?? "")}` : maskHost(c.cluster?.server ?? "");
}

/** A URL with its password hidden. */
export function withoutPassword(url: string): string {
  return url.replace(/^(\w+:\/\/[^:@/]*):.*@/, "$1:***@");
}
