// Terminals in the terminal panel: a shell in (or attached to) a pod's
// container, and a root shell on a node. TerminalSession wires xterm.js to a terminal stream
// of BrowseService; the session lives as long as the view.
import { useEffect, useRef, useState, type ReactNode } from "react";
import { FitAddon } from "@xterm/addon-fit";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { RotateCcwIcon } from "lucide-react";
import { BrowseService, errorMessage, newOpId, onProgress, onTerm, type ConnectionView, type ContainerInfo } from "@/api";
import { Notice } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useT } from "@/i18n";
import { currentTheme, THEME_EVENT, type Theme } from "@/styles/themes";

function decode(b64: string): Uint8Array {
  const bin = atob(b64);
  return Uint8Array.from(bin, (c) => c.charCodeAt(0));
}

/** Starts a terminal stream; log writes a status line into the terminal while it starts. */
export type StartTerminal = (stream: string, cols: number, rows: number, log: (line: string) => void) => Promise<void>;

/**
 * One terminal session; a new sessionKey (or Reconnect) starts another. A
 * changed reopen starts another only if this one has ended.
 */
export function TerminalSession(props: { start: StartTerminal; sessionKey: string; reopen?: number; toolbar?: ReactNode; hint?: string }) {
  const t = useT();
  const [session, setSession] = useState(0);
  const [state, setState] = useState<"connecting" | "open" | "ended">("connecting");
  const [error, setError] = useState("");
  const host = useRef<HTMLDivElement>(null);
  const start = useRef(props.start);
  start.current = props.start;

  useEffect(() => {
    const el = host.current;
    if (!el) return;
    const style = getComputedStyle(document.documentElement);
    const term = new Terminal({
      cursorBlink: true,
      fontFamily: style.getPropertyValue("--font-mono") || "monospace",
      fontSize: 12,
      scrollback: 5000,
      theme: currentTheme().terminal,
    });
    const recolor = (e: Event) => {
      term.options.theme = (e as CustomEvent<Theme>).detail.terminal;
    };
    window.addEventListener(THEME_EVENT, recolor);
    const fit = new FitAddon();
    term.loadAddon(fit);
    term.open(el);
    const refit = () => {
      if (el.clientWidth > 0 && el.clientHeight > 0) fit.fit();
    };
    refit();
    const stream = newOpId("term");
    setState("connecting");
    setError("");
    let live = false;
    let disposed = false;
    const off = onTerm(stream, (e) => {
      if (e.data) term.write(decode(e.data));
      if (e.done) {
        live = false;
        setState("ended");
        if (e.error) {
          setError(e.error);
          term.write(`\r\n\x1b[31m${e.error}\x1b[0m\r\n`);
        } else term.write(`\r\n\x1b[90m${e.code ? t("object.terminal.sessionEndedCode", { code: e.code }) : t("object.terminal.sessionEnded")}\x1b[0m\r\n`);
      }
    });
    // Started a tick later, so that the mount StrictMode throws away in
    // development starts nothing: each node shell creates a pod.
    let begun = false;
    const begin = setTimeout(() => {
      begun = true;
      start
        .current(stream, term.cols, term.rows, (line) => !disposed && term.write(`\x1b[90m${line}\x1b[0m\r\n`))
        .then(() => {
          if (disposed) {
            // closed while it was starting: the stop below may have come too early
            void BrowseService.StopStream(stream);
            return;
          }
          live = true;
          setState((s) => (s === "connecting" ? "open" : s));
          term.focus();
        })
        .catch((e) => {
          if (disposed) return;
          setState("ended");
          setError(errorMessage(e));
          term.write(`\x1b[31m${errorMessage(e)}\x1b[0m\r\n`);
        });
    });
    const input = term.onData((d) => live && void BrowseService.ExecInput(stream, d).catch(() => {}));
    const resized = term.onResize(({ cols, rows }) => live && void BrowseService.ExecResize(stream, cols, rows).catch(() => {}));
    const ro = new ResizeObserver(refit);
    ro.observe(el);
    return () => {
      disposed = true;
      clearTimeout(begin);
      window.removeEventListener(THEME_EVENT, recolor);
      ro.disconnect();
      input.dispose();
      resized.dispose();
      off();
      if (begun) void BrowseService.StopStream(stream);
      term.dispose();
    };
  }, [props.sessionKey, session]);

  useEffect(() => {
    if (props.reopen && state === "ended") setSession((n) => n + 1);
  }, [props.reopen]); // eslint-disable-line react-hooks/exhaustive-deps -- only a new reopen restarts

  return (
    <div className="flex h-full min-h-0 flex-col">
      <div className="flex shrink-0 items-center gap-3 px-3 py-2">
        {props.toolbar}
        <Button variant="ghost" size="xs" onClick={() => setSession((n) => n + 1)}>
          <RotateCcwIcon /> {state === "ended" ? t("object.terminal.reconnect") : t("object.terminal.restart")}
        </Button>
        <span className="text-xs text-muted-foreground">{state === "connecting" ? t("object.terminal.connecting") : state === "open" ? props.hint : t("object.terminal.ended")}</span>
      </div>
      {error && state === "ended" && <Notice kind="error" className="mx-3 mb-2">{error}</Notice>}
      <div className="min-h-0 flex-1 border-t bg-terminal p-1">
        <div ref={host} className="h-full w-full" />
      </div>
    </div>
  );
}

/** A shell in a pod's container, or an attach to its main process. */
export function TerminalView({ conn, namespace, pod, reopen }: { conn: ConnectionView; namespace: string; pod: string; reopen?: number }) {
  const t = useT();
  const [containers, setContainers] = useState<ContainerInfo[]>([]);
  const [container, setContainer] = useState("");
  const [mode, setMode] = useState<"shell" | "attach">("shell");
  const [error, setError] = useState("");

  // reloaded on reopen too: a pod recreated under the same name may have other containers
  useEffect(() => {
    setError("");
    BrowseService.Containers(conn.id, namespace, pod)
      .then((list) => {
        const all = list ?? [];
        setContainers(all);
        setContainer((c) => (all.some((x) => x.name === c) ? c : all.find((x) => !x.init)?.name || all[0]?.name || ""));
      })
      .catch((e) => setError(errorMessage(e)));
  }, [conn.id, namespace, pod, reopen]);

  if (error) return <Notice kind="error" className="m-3">{error}</Notice>;
  if (!container) return null;
  return (
    <TerminalSession
      sessionKey={`${conn.id}/${namespace}/${pod}/${container}/${mode}`}
      reopen={reopen}
      start={(stream, cols, rows) =>
        BrowseService.StartExec(stream, { conn_id: conn.id, namespace, pod, container, command: [], attach: mode === "attach", cols, rows })
      }
      hint={mode === "shell" ? t("object.terminal.shellHint") : t("object.terminal.attachHint")}
      toolbar={
        <>
          <Select value={container} onValueChange={setContainer}>
            <SelectTrigger className="h-8 w-48">
              <SelectValue placeholder={t("object.logs.container")} />
            </SelectTrigger>
            <SelectContent>
              {containers.map((c) => (
                <SelectItem key={c.name} value={c.name}>
                  {c.init ? t("object.logs.initContainer", { name: c.name }) : c.name}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Select value={mode} onValueChange={(v) => setMode(v as "shell" | "attach")}>
            <SelectTrigger className="h-8 w-28">
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value="shell">{t("object.terminal.shell")}</SelectItem>
              <SelectItem value="attach">{t("object.terminal.attach")}</SelectItem>
            </SelectContent>
          </Select>
        </>
      }
    />
  );
}

/** A root shell on a node, through a privileged pod that kbx deletes afterwards. */
export function NodeTerminal({ conn, node, reopen }: { conn: ConnectionView; node: string; reopen?: number }) {
  const t = useT();
  return (
    <TerminalSession
      sessionKey={`${conn.id}/${node}`}
      reopen={reopen}
      start={async (stream, cols, rows, log) => {
        const op = newOpId("node-shell");
        const off = onProgress(op, log);
        try {
          await BrowseService.StartNodeShell(stream, { conn_id: conn.id, node, op, cols, rows });
        } finally {
          off();
        }
      }}
      hint={t("object.terminal.nodeHint")}
    />
  );
}
