// Environments: the groups of connections in the sidebar.
import type { ConnectionView, Environment } from "@/api";

export const DEFAULT_ENV = "default"; // the reserved one, of connections without an environment (see environments.go)

/** The colors an environment can have, by the names saved in the config, with the classes of its dot. */
export const ENV_COLORS: Record<string, string> = {
  red: "bg-red-500",
  orange: "bg-orange-500",
  yellow: "bg-yellow-500",
  green: "bg-green-500",
  teal: "bg-teal-500",
  blue: "bg-blue-500",
  purple: "bg-purple-500",
  pink: "bg-pink-500",
};

/** The class of the color of an environment's dot in lists of environments. */
export const envDot = (env: Environment | undefined, name: string) =>
  ENV_COLORS[env?.color ?? ""] ?? (name === DEFAULT_ENV ? "bg-muted-foreground/45" : "bg-primary/75");

export const envOf = (c: ConnectionView) => c.env || DEFAULT_ENV;

export const findEnv = (envs: Environment[], name: string) => envs.find((e) => e.name === name);

/** Whether the environment typed as name makes its connections production connections. */
export const isProductionEnv = (envs: Environment[], name: string) => !!findEnv(envs, name.trim())?.production;

/** The names with one of them moved next to another. */
export function reorder(names: string[], name: string, target: string, after: boolean): string[] {
  const rest = names.filter((n) => n !== name);
  rest.splice(rest.indexOf(target) + (after ? 1 : 0), 0, name);
  return rest;
}
