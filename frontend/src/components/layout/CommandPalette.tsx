// Command palette (Cmd/Ctrl+K): jump to a connection, an overview, Helm
// releases or a resource list, or run an app command, by typing a few letters.
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { SearchIcon } from "lucide-react";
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
      <DialogContent showClose={false} className="top-[20%] translate-y-0 gap-0 p-0 sm:max-w-xl">
        <DialogTitle className="sr-only">{t("shell.palette.title")}</DialogTitle>
        <div className="flex items-center gap-2 border-b px-3">
          <SearchIcon className="size-4 text-muted-foreground" />
          <input
            autoFocus
            className="h-11 flex-1 bg-transparent text-sm outline-none"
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
        </div>
        <div ref={list} className="max-h-96 overflow-y-auto p-1">
          {shown.length === 0 && <p className="p-4 text-center text-sm text-muted-foreground">{t("shell.palette.nothing")}</p>}
          {shown.map((c, i) => (
            <button
              key={c.id}
              data-index={i}
              className={cn("flex w-full items-center gap-2 rounded-md px-2 py-1.5 text-left text-sm [&_svg]:size-4 [&_svg]:text-muted-foreground", i === active && "bg-accent")}
              onMouseMove={() => setActive(i)}
              onClick={() => run(c)}
            >
              {c.icon}
              <span className="truncate">{c.label}</span>
              {c.hint && <span className="truncate text-xs text-muted-foreground">{c.hint}</span>}
              <span className="ml-auto shrink-0 text-[11px] text-muted-foreground">{c.group}</span>
            </button>
          ))}
        </div>
      </DialogContent>
    </Dialog>
  );
}
