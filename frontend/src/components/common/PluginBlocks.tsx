// Renders the blocks a plugin returns for a details panel or a page (see
// docs/plugins.md): stats, rows, table (rows may link to objects), markdown,
// badge and chart. Plugins never send HTML: everything is drawn by Theseus.
import { Fragment, useState, type ReactNode } from "react";
import { SearchIcon } from "lucide-react";
import { Line, LineChart, ResponsiveContainer, Tooltip as ChartTooltip, XAxis, YAxis } from "recharts";
import { Markdown } from "@/components/common/Markdown";
import { Badge } from "@/components/ui/badge";
import { Input } from "@/components/ui/input";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { dateLocale, t, useT } from "@/i18n";
import { cn } from "@/utils";
import { TONE_TEXT, type ObjectTarget, type Tone } from "@/utils/k8s";

type Block = Record<string, any>;

const TONES: Record<string, "success" | "warning" | "destructive" | "info" | "outline"> = {
  success: "success",
  warning: "warning",
  error: "destructive",
  info: "info",
  muted: "outline",
};

export function PluginBlocks({ blocks, onOpen }: { blocks: (Block | null)[]; onOpen: (t: ObjectTarget) => void }) {
  useT();
  return (
    <div className="flex flex-col gap-3">
      {blocks.filter((b): b is Block => !!b).map((b, i) => (
        <Fragment key={i}>{renderBlock(b, onOpen)}</Fragment>
      ))}
    </div>
  );
}

const str = (v: unknown) => (v === null || v === undefined ? "" : String(v));

/** The text of a value: a plain one, or {text, tone} for one with a color. */
const cellText = (v: unknown) => str(typeof v === "object" && v !== null ? (v as Block).text : v);

function Cell({ value }: { value: unknown }) {
  const text = cellText(value);
  const tone = typeof value === "object" && value !== null ? str((value as Block).tone) : "";
  if (!tone || !text) return text;
  if (tone === "muted" || !TONES[tone]) return <span className="text-muted-foreground">{text}</span>;
  return (
    <Badge variant={TONES[tone]} className="whitespace-nowrap">
      {text}
    </Badge>
  );
}

function renderBlock(b: Block, onOpen: (t: ObjectTarget) => void): ReactNode {
  switch (b.type) {
    case "badge":
      return <Badge variant={TONES[str(b.tone)] ?? "outline"}>{str(b.text)}</Badge>;
    case "rows":
      return (
        <dl className="grid grid-cols-[minmax(110px,max-content)_1fr] gap-x-4 gap-y-1.5 text-sm">
          {((b.rows ?? []) as unknown[][]).map((r, i) => (
            <div key={i} className="contents">
              <dt className="text-muted-foreground">{str(r[0])}</dt>
              <dd className="selectable min-w-0 break-words">
                <Cell value={r[1]} />
              </dd>
            </div>
          ))}
        </dl>
      );
    case "stats":
      return (
        <div className="grid grid-cols-[repeat(auto-fill,minmax(150px,1fr))] gap-2.5">
          {((b.items ?? []) as Block[]).map((s, i) => (
            <div key={i} className="rounded-lg border border-border/85 bg-card px-3 py-2 shadow-2xs">
              <div className="truncate text-xs text-muted-foreground">{str(s.label)}</div>
              <div className={cn("text-xl font-semibold tabular-nums", TONE_TEXT[str(s.tone) as Tone])}>{str(s.value)}</div>
            </div>
          ))}
        </div>
      );
    case "table":
      return <Table block={b} onOpen={onOpen} />;
    case "markdown":
      return <Markdown text={str(b.text)} />;
    case "chart": {
      const data = ((b.points ?? []) as number[][]).map(([ts, v]) => ({ ts, v }));
      return (
        <div>
          {b.title && <div className="mb-1 text-xs font-medium">{str(b.title)}</div>}
          <ResponsiveContainer width="100%" height={110}>
            <LineChart data={data} margin={{ top: 4, right: 8, bottom: 0, left: 0 }}>
              <XAxis dataKey="ts" tickFormatter={(ts: number) => new Date(ts * 1000).toLocaleTimeString(dateLocale(), { hour: "2-digit", minute: "2-digit" })} tick={{ fontSize: 10, fill: "var(--muted-foreground)" }} stroke="var(--border)" minTickGap={40} />
              <YAxis tick={{ fontSize: 10, fill: "var(--muted-foreground)" }} width={48} stroke="var(--border)" />
              <ChartTooltip contentStyle={{ background: "var(--popover)", border: "1px solid var(--border)", borderRadius: 8, boxShadow: "0 8px 24px rgb(0 0 0 / 0.14)", fontSize: 12 }} labelFormatter={(ts) => new Date(Number(ts) * 1000).toLocaleString(dateLocale())} />
              <Line type="monotone" dataKey="v" stroke="var(--info)" dot={false} strokeWidth={1.5} isAnimationActive={false} name={str(b.unit) || "value"} />
            </LineChart>
          </ResponsiveContainer>
        </div>
      );
    }
    default:
      return <p className="text-xs text-muted-foreground">{t("shell.unknownBlock", { type: str(b.type) })}</p>;
  }
}

const ALL = "__all__";

/** A table, with a search over all columns and a choice of the values of some, if the plugin asks for them. */
function Table({ block: b, onOpen }: { block: Block; onOpen: (t: ObjectTarget) => void }) {
  const [query, setQuery] = useState("");
  const [chosen, setChosen] = useState<Record<number, string>>({}); // by column
  const columns = (b.columns ?? []) as unknown[];
  const links = (b.links ?? []) as (ObjectTarget | null)[];
  const all = ((b.rows ?? []) as unknown[][]).map((cells, i) => ({ cells, link: links[i] }));
  const filters = ((b.filters ?? []) as number[]).filter((c) => c < columns.length);
  const q = query.trim().toLowerCase();
  const rows = all.filter((r) => filters.every((c) => !chosen[c] || cellText(r.cells[c]) === chosen[c]) && (!q || r.cells.some((c) => cellText(c).toLowerCase().includes(q))));
  return (
    <div>
      {b.title && <div className="mb-1 text-xs font-medium">{str(b.title)}</div>}
      {(b.search || filters.length > 0) && (
        <div className="mb-2 flex flex-wrap items-center gap-2">
          {b.search && (
            <div className="relative w-56">
              <SearchIcon className="pointer-events-none absolute top-1/2 left-2.5 size-3.5 -translate-y-1/2 text-muted-foreground" />
              <Input className="h-8 pl-8" value={query} placeholder={t("shell.pluginPage.search")} onChange={(e) => setQuery(e.target.value)} />
            </div>
          )}
          {filters.map((c) => {
            // the chosen value stays in the list when no row has it any more
            const values = [...new Set([...all.map((r) => cellText(r.cells[c])), chosen[c] ?? ""])].filter(Boolean).sort();
            return (
              <Select key={c} value={chosen[c] || ALL} onValueChange={(v) => setChosen((s) => ({ ...s, [c]: v === ALL ? "" : v }))}>
                <SelectTrigger className="h-8 w-44" aria-label={str(columns[c])}>
                  <SelectValue />
                </SelectTrigger>
                <SelectContent>
                  <SelectItem value={ALL}>{t("shell.pluginPage.all", { column: str(columns[c]) })}</SelectItem>
                  {values.map((v) => (
                    <SelectItem key={v} value={v}>
                      {v}
                    </SelectItem>
                  ))}
                </SelectContent>
              </Select>
            );
          })}
          <span className="text-xs text-muted-foreground tabular-nums">{rows.length === all.length ? all.length : `${rows.length} / ${all.length}`}</span>
        </div>
      )}
      <div className="overflow-x-auto">
        <table className="w-full text-sm">
          <thead className="text-left text-xs text-muted-foreground">
            <tr>
              {columns.map((c, i) => (
                <th key={i} className="py-1 pr-3 font-medium">
                  {str(c)}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.map(({ cells, link }, i) => (
              <tr key={i} data-keeps-drawer={link ? "" : undefined} className={cn("border-t border-border/55", link && "cursor-default transition-colors hover:bg-primary/[0.045]")} onClick={() => link?.name && onOpen(link)}>
                {cells.map((c, j) => (
                  <td key={j} className={cn("selectable py-1.5 pr-3 break-words", j === 0 && link && "font-medium text-primary")}>
                    <Cell value={c} />
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}
