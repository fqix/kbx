// Renders the blocks a plugin returns for a details panel (see
// docs/plugins.md): rows, table (rows may link to objects), markdown, badge
// and chart. Plugins never send HTML: everything is drawn by Theseus.
import { Fragment, type ReactNode } from "react";
import { Line, LineChart, ResponsiveContainer, Tooltip as ChartTooltip, XAxis, YAxis } from "recharts";
import { Markdown } from "@/components/common/Markdown";
import { Badge } from "@/components/ui/badge";
import { dateLocale, t, useT } from "@/i18n";
import type { ObjectTarget } from "@/utils/k8s";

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
              <dd className="selectable min-w-0 break-words">{str(r[1])}</dd>
            </div>
          ))}
        </dl>
      );
    case "table": {
      const links = (b.links ?? []) as (ObjectTarget | null)[];
      return (
        <table className="w-full text-sm">
          <thead className="text-left text-xs text-muted-foreground">
            <tr>
              {((b.columns ?? []) as unknown[]).map((c, i) => (
                <th key={i} className="py-1 pr-3 font-medium">
                  {str(c)}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {((b.rows ?? []) as unknown[][]).map((r, i) => {
              const link = links[i];
              return (
                <tr key={i} className={`border-t border-border/55 ${link ? "cursor-default transition-colors hover:bg-primary/[0.045]" : ""}`} onClick={() => link?.name && onOpen(link)}>
                  {r.map((c, j) => (
                    <td key={j} className={`selectable py-1.5 pr-3 break-words ${j === 0 && link ? "font-medium text-primary" : ""}`}>
                      {str(c)}
                    </td>
                  ))}
                </tr>
              );
            })}
          </tbody>
        </table>
      );
    }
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
