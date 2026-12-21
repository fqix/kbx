import { useCallback, useEffect, useRef, useState } from "react";
import { errorMessage, newOpId, onProgress } from "../api";
import { setCurrentTheme, themeById, THEMES } from "@/styles/themes";

/** Loads data on mount and on reload(); keeps the last error as text. */
export function useLoad<T>(load: () => Promise<T>) {
  const [data, setData] = useState<T | undefined>(undefined);
  const [error, setError] = useState<string>("");
  const [loading, setLoading] = useState(true);
  const loadRef = useRef(load);
  loadRef.current = load;

  const reload = useCallback(async () => {
    setLoading(true);
    try {
      setData(await loadRef.current());
      setError("");
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    void reload();
  }, [reload]);

  return { data, error, loading, reload };
}

/**
 * Runs an operation that reports progress events, collecting its steps.
 * run(prefix, fn) passes a fresh op ID to fn and records steps until it settles.
 */
export function useProgressOp() {
  const [steps, setSteps] = useState<string[]>([]);
  const [running, setRunning] = useState(false);

  const run = useCallback(async <T,>(prefix: string, fn: (op: string) => Promise<T>): Promise<T> => {
    const op = newOpId(prefix);
    setSteps([]);
    setRunning(true);
    const off = onProgress(op, (step) => setSteps((s) => [...s, step]));
    try {
      return await fn(op);
    } finally {
      off();
      setRunning(false);
    }
  }, []);

  return { steps, running, run };
}

/**
 * The color theme: light or dark after the system until the user picks one,
 * which is remembered. toggle switches between the plain light and dark ones.
 */
export function useTheme() {
  const [themeId, setThemeId] = useState<string>(() => {
    const saved = localStorage.getItem("theseus.theme");
    if (themeById(saved)) return saved!;
    return window.matchMedia("(prefers-color-scheme: dark)").matches ? "clay-dark" : "clay-light";
  });
  const theme = themeById(themeId) ?? THEMES[0];
  useEffect(() => setCurrentTheme(theme), [theme]);
  const setTheme = useCallback((id: string) => {
    localStorage.setItem("theseus.theme", id);
    setThemeId(id);
  }, []);
  // a theme with a pair switches to it; the others to Clay
  const toggle = useCallback(() => setTheme(theme.pair ?? (theme.dark ? "clay-light" : "clay-dark")), [theme, setTheme]);
  return { dark: theme.dark, theme, setTheme, toggle };
}
