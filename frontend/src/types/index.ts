// Types owned by the frontend (backend types come from @/api).
import type { TestResult } from "@/api";
import { t } from "@/i18n";

export const MODES = ["direct", "ssh-tunnel", "ssh-kubectl"] as const;
export type Mode = (typeof MODES)[number];

export type AuthType = "token" | "client_cert" | "exec";

// Getters, so each read is in the current UI language.
export const MODE_LABELS: Record<Mode, string> = {
  get direct() {
    return t("connection.modes.direct");
  },
  get "ssh-tunnel"() {
    return t("connection.modes.sshTunnel");
  },
  get "ssh-kubectl"() {
    return t("connection.modes.sshKubectl");
  },
};

export const AUTH_LABELS: Record<AuthType, string> = {
  get token() {
    return t("connection.auth.token");
  },
  get client_cert() {
    return t("connection.auth.clientCert");
  },
  get exec() {
    return t("connection.auth.exec");
  },
};

/** How a connection is doing, from its last use or test; shown as the status dot. */
export interface ConnStatus {
  state: "ok" | "error" | "testing" | "connecting";
  result?: TestResult;
  retry?: Retry;
}

/** The next automatic attempt to reach a cluster, or the running one while connecting. */
export interface Retry {
  attempt: number; // from 1
  at: number; // Date.now() of it
}

/** A tab in the main area (DBX-style editor tabs). */
export type Tab =
  | { id: string; kind: "connection"; connId: string }
  | { id: string; kind: "list"; connId: string; resource: string; title: string; namespaced: boolean; namespaces?: string[] /* chosen; [] is all */ }
  | { id: string; kind: "overview"; connId: string }
  | { id: string; kind: "gpu"; connId: string }
  | { id: string; kind: "health"; connId: string }
  | { id: string; kind: "environment"; connId: ""; env: string } // of an environment, not of one connection
  | { id: string; kind: "plugin"; connId: string; plugin: string; page: string; title: string }
  | { id: string; kind: "helm"; connId: string; view: "releases" | "charts" };
