// Renders the blocks a plugin returns for a details panel (see
// docs/plugins.md): rows, table (rows may link to objects), markdown, badge
// and chart. Plugins never send HTML: everything is drawn by kbx.
import { Fragment, type ReactNode } from "react";
import { Browser } from "@wailsio/runtime";
import { Line, LineChart, ResponsiveContainer, Tooltip as ChartTooltip, XAxis, YAxis } from "recharts";
import { Badge } from "@/components/ui/badge";
import { t, useT } from "@/i18n";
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
                <tr key={i} className={`border-t border-border/60 ${link ? "cursor-default hover:bg-accent/60" : ""}`} onClick={() => link?.name && onOpen(link)}>
                  {r.map((c, j) => (
                    <td key={j} className={`selectable py-1 pr-3 break-words ${j === 0 && link ? "text-info" : ""}`}>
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
              <XAxis dataKey="ts" tickFormatter={(ts: number) => new Date(ts * 1000).toLocaleTimeString([], { hour: "2-digit", minute: "2-digit" })} tick={{ fontSize: 10, fill: "var(--muted-foreground)" }} stroke="var(--border)" minTickGap={40} />
              <YAxis tick={{ fontSize: 10, fill: "var(--muted-foreground)" }} width={48} stroke="var(--border)" />
              <ChartTooltip contentStyle={{ background: "var(--popover)", border: "1px solid var(--border)", fontSize: 12 }} labelFormatter={(ts) => new Date(Number(ts) * 1000).toLocaleString()} />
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

/** A small Markdown subset: headings, lists, code blocks, bold, italic, inline code and http(s) links. */
function Markdown({ text }: { text: string }) {
  const out: ReactNode[] = [];
  const lines = text.split("\n");
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    if (line.startsWith("```")) {
      const code: string[] = [];
      for (i++; i < lines.length && !lines[i].startsWith("```"); i++) code.push(lines[i]);
      out.push(
        <pre key={i} className="selectable overflow-x-auto rounded-md bg-muted/40 px-3 py-2 font-mono text-xs">
          {code.join("\n")}
        </pre>,
      );
    } else if (/^#{1,3} /.test(line)) {
      out.push(
        <div key={i} className="font-semibold">
          {inline(line.replace(/^#{1,3} /, ""))}
        </div>,
      );
    } else if (/^[-*] /.test(line)) {
      const items: string[] = [];
      for (; i < lines.length && /^[-*] /.test(lines[i]); i++) items.push(lines[i].slice(2));
      i--;
      out.push(
        <ul key={i} className="list-disc pl-5">
          {items.map((it, j) => (
            <li key={j}>{inline(it)}</li>
          ))}
        </ul>,
      );
    } else if (line.trim()) {
      out.push(<p key={i}>{inline(line)}</p>);
    }
  }
  return <div className="flex flex-col gap-1.5 text-sm">{out}</div>;
}

function inline(s: string): ReactNode[] {
  const parts: ReactNode[] = [];
  const re = /(\*\*[^*]+\*\*|\*[^*]+\*|`[^`]+`|\[[^\]]+\]\([^)]+\))/g;
  let at = 0;
  for (const m of s.matchAll(re)) {
    parts.push(s.slice(at, m.index));
    const t = m[0];
    if (t.startsWith("**")) parts.push(<strong key={m.index}>{t.slice(2, -2)}</strong>);
    else if (t.startsWith("`")) parts.push(<code key={m.index} className="rounded bg-muted px-1 font-mono text-xs">{t.slice(1, -1)}</code>);
    else if (t.startsWith("[")) {
      const [, label, url] = /^\[([^\]]+)\]\(([^)]+)\)$/.exec(t) ?? [];
      parts.push(
        /^https?:\/\//.test(url ?? "") ? (
          <button key={m.index} className="text-info hover:underline" onClick={() => void Browser.OpenURL(url)}>
            {label}
          </button>
        ) : (
          label
        ),
      );
    } else parts.push(<em key={m.index}>{t.slice(1, -1)}</em>);
    at = (m.index ?? 0) + t.length;
  }
  parts.push(s.slice(at));
  return parts;
}
