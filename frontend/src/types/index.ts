// Types owned by the frontend (backend types come from @/api).
import type { TestResult } from "@/api";

export const MODES = ["direct", "ssh-remote", "tsh-remote"] as const;
export type Mode = (typeof MODES)[number];

export const AUTH_TYPES = ["token", "client_cert", "exec"] as const;
export type AuthType = (typeof AUTH_TYPES)[number];

export const MODE_LABELS: Record<Mode, string> = {
  direct: "Direct",
  "ssh-remote": "SSH",
  "tsh-remote": "Teleport",
};

export const AUTH_LABELS: Record<AuthType, string> = {
  token: "Bearer token",
  client_cert: "Client certificate",
  exec: "Exec plugin",
};

/** Result of the last connection test, shown as the status dot. */
export interface ConnStatus {
  state: "ok" | "error" | "testing";
  result?: TestResult;
}

/** A tab in the main area (DBX-style editor tabs). */
export type Tab =
  | { id: string; kind: "connection"; connId: string }
  | { id: string; kind: "list"; connId: string; resource: string; title: string; namespaced: boolean }
  | { id: string; kind: "overview"; connId: string }
  | { id: string; kind: "helm"; connId: string }
  | { id: string; kind: "terminal"; connId: string; n: number };
