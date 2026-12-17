import { useCallback, useEffect, useRef, useState } from "react";
import { errorMessage, newOpId, onProgress } from "../api";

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

/** Light / dark theme: follows the system until the user picks one, which is remembered. */
export function useTheme() {
  const [dark, setDark] = useState<boolean>(() => {
    const saved = localStorage.getItem("kbx.theme");
    return saved ? saved === "dark" : window.matchMedia("(prefers-color-scheme: dark)").matches;
  });
  useEffect(() => {
    document.documentElement.classList.toggle("dark", dark);
  }, [dark]);
  const toggle = useCallback(() => {
    setDark((d) => {
      localStorage.setItem("kbx.theme", d ? "light" : "dark");
      return !d;
    });
  }, []);
  return { dark, toggle };
}
