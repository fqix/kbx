// The models a model service offers, fetched once per service and settings.
import { useCallback, useEffect, useRef, useState } from "react";
import { ChatService, errorMessage, type ChatConfigInput, type ChatConfigView, type ChatModel } from "@/api";
import type { t as translate } from "@/i18n";

/** A saved config as input for the backend: its secrets stay as they are. */
export function savedInput(c: ChatConfigView): ChatConfigInput {
  const keep = (names?: string[] | null) => (names ?? []).map((name) => ({ name, keep: true }));
  return { config: c, key: {}, headers: keep(c.headers), env: keep(c.env) };
}

/** Reasoning effort levels; a model may support only some of them. */
export function effortsOf(kind: string): string[] {
  switch (kind) {
    case "anthropic":
    case "claude":
      return ["low", "medium", "high", "xhigh", "max"];
    case "agy":
      return ["low", "medium", "high"];
    case "opencode":
      return ["minimal", "low", "medium", "high", "max"];
    default:
      return ["minimal", "low", "medium", "high", "xhigh"];
  }
}

const EFFORTS = ["minimal", "low", "medium", "high", "xhigh", "max"] as const;

export function effortLabel(t: typeof translate, effort: string): string {
  const known = EFFORTS.find((e) => e === effort);
  return known ? t(`chat.effort.${known}`) : effort;
}

/** The kind of Claude a model is: "claude-opus-5-5", or Claude Code's alias "opus". */
export function familyOf(id: string): "fable" | "opus" | "sonnet" | "haiku" | undefined {
  return /^(?:claude-)?(fable|opus|sonnet|haiku)(?:-|$)/.exec(id)?.[1] as ReturnType<typeof familyOf>;
}

/** "Claude Opus 5.5" -> "Opus 5.5", as the Claude apps say it. */
export function modelName(m: ChatModel): string {
  const f = familyOf(m.id);
  if (!f) return m.name || m.id;
  if (m.name) return m.name.replace(/^Claude /, "");
  const version = /^claude-[a-z]+-(\d+(?:-\d{1,2})?)$/.exec(m.id)?.[1]?.replace("-", ".");
  const kind = f[0].toUpperCase() + f.slice(1);
  return version ? `${kind} ${version}` : m.id === f ? kind : m.id;
}

/** Fetches the models of a saved config; load fetches those of an edited one. */
export function useModels(saved: ChatConfigView | undefined, enabled: boolean, rev: number) {
  const [state, setState] = useState<{ models: ChatModel[]; error: string; loading: boolean }>({ models: [], error: "", loading: false });
  const run = useRef(0);
  const load = useCallback(async (input: ChatConfigInput) => {
    const id = ++run.current;
    setState({ models: [], error: "", loading: true });
    try {
      const models = (await ChatService.Models(input)) ?? [];
      if (id === run.current) setState({ models, error: "", loading: false });
    } catch (e) {
      if (id === run.current) setState({ models: [], error: errorMessage(e), loading: false });
    }
  }, []);
  // by itself only with the saved settings: a stored key must not go to a half-typed address
  const latest = useRef(saved);
  latest.current = saved;
  const id = saved?.id;
  useEffect(() => {
    run.current++;
    setState({ models: [], error: "", loading: false });
    if (enabled && latest.current) void load(savedInput(latest.current));
  }, [id, enabled, rev, load]);
  return { ...state, load };
}
