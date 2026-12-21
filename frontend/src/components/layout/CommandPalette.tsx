// Command palette (Cmd/Ctrl+K) in a Raycast / Linear style: jump to a connection,
// overview, Helm view or resource list, or run an app command, with keyboard hints.
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { CornerDownLeftIcon, SearchIcon } from "lucide-react";
import { Dialog, DialogContent, DialogTitle } from "@/components/ui/dialog";
import { useT } from "@/i18n";
import { cn } from "@/utils";

export interface Command {
  id: string;
  label: string;
  group: string;
  hint?: string;
  icon?: ReactNode;
  run: () => void;
}

/** Scores a subsequence match: lower is better, null when text does not contain the letters of q in order. */
function score(text: string, q: string): number | null {
  const lower = text.toLowerCase();
  const direct = lower.indexOf(q);
  if (direct >= 0) return direct;
  let at = 0;
  let gaps = 0;
  for (const ch of q) {
    const i = lower.indexOf(ch, at);
    if (i < 0) return null;
    gaps += i - at;
    at = i + 1;
  }
  return 100 + gaps;
}

const MAX_SHOWN = 60;

export function CommandPalette(props: { open: boolean; onClose: () => void; commands: Command[] }) {
  const t = useT();
  const [query, setQuery] = useState("");
  const [active, setActive] = useState(0);
  const list = useRef<HTMLDivElement>(null);

  useEffect(() => {
    if (props.open) {
      setQuery("");
      setActive(0);
    }
  }, [props.open]);

  const shown = useMemo(() => {
    const q = query.trim().toLowerCase();
    if (!q) return props.commands.slice(0, MAX_SHOWN);
    return props.commands
      .map((c) => ({ c, s: score(`${c.group} ${c.label} ${c.hint ?? ""}`, q) }))
      .filter((x): x is { c: Command; s: number } => x.s !== null)
      .sort((a, b) => a.s - b.s)
      .slice(0, MAX_SHOWN)
      .map((x) => x.c);
  }, [props.commands, query]);

  useEffect(() => {
    list.current?.querySelector(`[data-index="${active}"]`)?.scrollIntoView({ block: "nearest" });
  }, [active]);

  const run = (c: Command | undefined) => {
    if (!c) return;
    props.onClose();
    c.run();
  };

  return (
    <Dialog open={props.open} onOpenChange={(o) => !o && props.onClose()}>
      <DialogContent
        showClose={false}
        className="top-[16%] translate-y-0 gap-0 overflow-hidden rounded-xl border-border/85 bg-popover/98 p-0 shadow-2xl shadow-black/25 backdrop-blur-2xl sm:max-w-xl dark:shadow-black/60"
      >
        <DialogTitle className="sr-only">{t("shell.palette.title")}</DialogTitle>
        <div className="flex items-center gap-2.5 border-b border-border/75 px-4">
          <SearchIcon className="size-4 shrink-0 text-primary/85" />
          <input
            spellCheck={false}
            autoCorrect="off"
            autoCapitalize="off"
            autoFocus
            className="h-12 flex-1 bg-transparent text-[14px] outline-none placeholder:text-muted-foreground/75"
            placeholder={t("shell.palette.placeholder")}
            value={query}
            onChange={(e) => {
              setQuery(e.target.value);
              setActive(0);
            }}
            onKeyDown={(e) => {
              if (e.key === "ArrowDown") {
                e.preventDefault();
                setActive((a) => Math.min(a + 1, shown.length - 1));
              } else if (e.key === "ArrowUp") {
                e.preventDefault();
                setActive((a) => Math.max(a - 1, 0));
              } else if (e.key === "Enter") {
                e.preventDefault();
                run(shown[active]);
              }
            }}
          />
          <button type="button" onClick={props.onClose} className="theseus-kbd cursor-pointer hover:text-foreground">
            ESC
          </button>
        </div>
        <div ref={list} className="max-h-96 space-y-0.5 overflow-y-auto p-1.5">
          {shown.length === 0 && <p className="p-6 text-center text-[13px] text-muted-foreground">{t("shell.palette.nothing")}</p>}
          {shown.map((c, i) => {
            const isCurrent = i === active;
            return (
              <button
                key={c.id}
                type="button"
                data-index={i}
                className={cn(
                  "flex w-full items-center gap-2.5 rounded-lg px-2.5 py-2 text-left text-[13px] transition-colors [&_svg]:size-4 [&_svg]:shrink-0",
                  isCurrent
                    ? "bg-primary/12 text-foreground shadow-[inset_0_0_0_1px_color-mix(in_oklab,var(--primary)_22%,transparent)] [&_svg]:text-primary"
                    : "text-foreground/90 [&_svg]:text-muted-foreground",
                )}
                onMouseMove={() => setActive(i)}
                onClick={() => run(c)}
              >
                {c.icon}
                <span className="truncate font-medium">{c.label}</span>
                {c.hint && <span className="truncate text-xs text-muted-foreground">{c.hint}</span>}
                <span className="ml-auto shrink-0 rounded-md bg-muted/75 px-1.5 py-0.5 text-[10.5px] font-medium text-muted-foreground">
                  {c.group}
                </span>
              </button>
            );
          })}
        </div>
        <div className="flex items-center gap-4 border-t border-border/70 bg-muted/35 px-3.5 py-1.5 text-[11px] text-muted-foreground">
          <span className="flex items-center gap-1.5">
            <kbd className="theseus-kbd">↑↓</kbd> {t("shell.palette.hintNavigate")}
          </span>
          <span className="flex items-center gap-1.5">
            <kbd className="theseus-kbd">
              <CornerDownLeftIcon className="size-2.5" />
            </kbd>{" "}
            {t("shell.palette.hintRun")}
          </span>
          <span className="flex items-center gap-1.5">
            <kbd className="theseus-kbd">Esc</kbd> {t("shell.palette.hintClose")}
          </span>
        </div>
      </DialogContent>
    </Dialog>
  );
}
