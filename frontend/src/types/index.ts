// Types owned by the frontend (backend types come from @/api).
import type { TestResult } from "@/api";
import { t } from "@/i18n";

export const MODES = ["direct", "ssh-tunnel", "ssh-remote"] as const;
export type Mode = (typeof MODES)[number];

export const AUTH_TYPES = ["token", "client_cert", "exec"] as const;
export type AuthType = (typeof AUTH_TYPES)[number];

// Getters, so each read is in the current UI language.
export const MODE_LABELS: Record<Mode, string> = {
  get direct() {
    return t("connection.modes.direct");
  },
  get "ssh-tunnel"() {
    return t("connection.modes.sshTunnel");
  },
  get "ssh-remote"() {
    return t("connection.modes.ssh");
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
  | { id: string; kind: "helm"; connId: string; view: "releases" | "charts" };
