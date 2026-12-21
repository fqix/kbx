// Terminals in the terminal panel: a shell in (or attached to) a pod's
// container, a shell in a debug container added to a pod, and a root shell on
// a node. TerminalSession wires xterm.js to a terminal stream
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

// Nerd Font fallbacks appended after --font-mono so Powerline / Oh-My-Zsh /
// Starship prompt glyphs render when any Nerd Font is installed on the host.
const NERD_FONT_FALLBACK =
  ', "Symbols Nerd Font Mono", "Symbols Nerd Font", "MesloLGS NF", "MesloLGS Nerd Font Mono", "JetBrainsMono Nerd Font", "JetBrainsMono NF", "FiraCode Nerd Font", "Hack Nerd Font", "CaskaydiaCove Nerd Font", "SauceCodePro Nerd Font", "Maple Mono NF", monospace';

// Matches xterm.js OSC 4 / 10 / 11 / 12 RGB query responses, which otherwise
// arrive across async WebView IPC after a shell's short startup poll times out
// and get echoed onto the interactive prompt (e.g. "11;rgb:fcfc/fcfc/fdfd").
const OSC_COLOR_REPLY_RE = /\x1b\](?:4;\d+|10|11|12);rgb:[0-9a-fA-F/]+(?:\x07|\x1b\\)/g;

function isColorQuery(data: string): boolean {
  const t = data.trim();
  return t === "?" || t.endsWith(";?");
}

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
    const baseFont = style.getPropertyValue("--font-mono").trim() || "ui-monospace, Menlo";
    const term = new Terminal({
      cursorBlink: true,
      fontFamily: `${baseFont}${NERD_FONT_FALLBACK}`,
      fontSize: 12.5,
      lineHeight: 1.2,
      scrollback: 5000,
      theme: currentTheme().terminal,
    });
    // Intercept OSC 4/10/11/12 color queries ("?") before xterm.js emits delayed
    // RGB replies over IPC; non-query OSC color setters still pass through (false).
    const oscDisposables = [4, 10, 11, 12].map((code) =>
      term.parser.registerOscHandler(code, (data) => isColorQuery(data)),
    );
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
    const sendInput = (raw: string) => {
      if (!live) return;
      const cleaned = raw.replace(OSC_COLOR_REPLY_RE, "");
      if (cleaned) void BrowseService.ExecInput(stream, cleaned).catch(() => {});
    };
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
    const input = term.onData(sendInput);
    const resized = term.onResize(({ cols, rows }) => live && void BrowseService.ExecResize(stream, cols, rows).catch(() => {}));
    const ro = new ResizeObserver(refit);
    ro.observe(el);
    return () => {
      disposed = true;
      clearTimeout(begin);
      window.removeEventListener(THEME_EVENT, recolor);
      ro.disconnect();
      oscDisposables.forEach((d) => d.dispose());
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
      <div className="flex h-8 shrink-0 items-center gap-2.5 border-b border-border/70 bg-muted/15 px-3">
        {props.toolbar}
        <Button variant="ghost" size="xs" className="h-6 px-2 text-xs" onClick={() => setSession((n) => n + 1)}>
          <RotateCcwIcon className="size-3" /> {state === "ended" ? t("object.terminal.reconnect") : t("object.terminal.restart")}
        </Button>
        <span className="truncate text-xs text-muted-foreground">{state === "connecting" ? t("object.terminal.connecting") : state === "open" ? props.hint : t("object.terminal.ended")}</span>
      </div>
      {error && state === "ended" && <Notice kind="error" className="mx-3 my-2">{error}</Notice>}
      <div className="min-h-0 flex-1 bg-terminal px-2 py-1">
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
            <SelectTrigger className="h-6 w-48 rounded-md py-0 text-xs">
              <SelectValue placeholder={t("object.logs.container")} />
            </SelectTrigger>
            <SelectContent>
              {containers.map((c) => (
                <SelectItem key={c.name} value={c.name}>
                  {c.init ? t("object.logs.initContainer", { name: c.name }) : c.debug ? t("object.logs.debugContainer", { name: c.name }) : c.name}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
          <Select value={mode} onValueChange={(v) => setMode(v as "shell" | "attach")}>
            <SelectTrigger className="h-6 w-28 rounded-md py-0 text-xs">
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

/** How to debug a pod, see DebugDialog. */
export type DebugOptions = { image: string; target: string; profile: string };

/**
 * A shell in a debug container, which is added to the pod when the tab opens
 * and ends when it closes. Reconnect opens another shell in the same container,
 * as each one added stays listed in the pod, unless it has ended.
 */
export function DebugTerminal({ conn, namespace, pod, options, id }: { conn: ConnectionView; namespace: string; pod: string; options: DebugOptions; id: string }) {
  const t = useT();
  const debug = useRef({ stream: "", container: "" });
  const closed = useRef(false);
  useEffect(() => {
    closed.current = false;
    return () => {
      closed.current = true;
      if (debug.current.stream) void BrowseService.StopStream(debug.current.stream);
    };
  }, []);
  return (
    <TerminalSession
      sessionKey={id}
      start={async (stream, cols, rows, log) => {
        const d = debug.current;
        // it ends after some hours, and with the pod, which may be back under the same name
        if (d.container && !(await BrowseService.Containers(conn.id, namespace, pod))?.some((c) => c.name === d.container)) {
          void BrowseService.StopStream(d.stream);
          d.container = "";
        }
        if (!d.container) {
          const op = newOpId("debug");
          const off = onProgress(op, log);
          d.stream = op;
          try {
            d.container = await BrowseService.StartDebug(op, { conn_id: conn.id, namespace, pod, ...options, op });
          } finally {
            off();
          }
          // closed while it was starting: the stop above may have come too early
          if (closed.current) void BrowseService.StopStream(op);
        }
        await BrowseService.StartExec(stream, { conn_id: conn.id, namespace, pod, container: d.container, command: [], attach: false, cols, rows });
      }}
      hint={options.target ? t("object.terminal.debugTargetHint", { target: options.target }) : t("object.terminal.debugHint")}
    />
  );
}

/** A root shell on a node, through a privileged pod that Theseus deletes afterwards. */
export function NodeTerminal({ conn, node, image, reopen }: { conn: ConnectionView; node: string; image?: string; reopen?: number }) {
  const t = useT();
  return (
    <TerminalSession
      sessionKey={`${conn.id}/${node}#${image ?? ""}`}
      reopen={reopen}
      start={async (stream, cols, rows, log) => {
        const op = newOpId("node-shell");
        const off = onProgress(op, log);
        try {
          await BrowseService.StartNodeShell(stream, { conn_id: conn.id, node, op, cols, rows, image: image ?? "" });
        } finally {
          off();
        }
      }}
      hint={t("object.terminal.nodeHint")}
    />
  );
}
