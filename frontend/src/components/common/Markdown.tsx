// Renders Markdown from plugins and the AI chat as React elements. The text is
// not trusted: no HTML or images, and only http(s) links, opened in the browser.
import { createContext, useContext, useState, type ReactNode } from "react";
import { Browser, Clipboard } from "@wailsio/runtime";
import { CheckIcon, CopyIcon, FilePlusIcon } from "lucide-react";
import { useT } from "@/i18n";

/** Opens a manifest in the Create resource editor; set where Markdown may offer that. */
export const ManifestContext = createContext<((yaml: string) => void) | null>(null);

const FENCE = /^\s*```/;
const ITEM = /^(\s*)([-*+]|\d+[.)])\s+(.*)$/;
const TABLE_RULE = /^\s*\|?\s*:?-+:?\s*(\|\s*:?-+:?\s*)*\|?\s*$/;

/** A Markdown subset: headings, lists, tables, quotes, code blocks, bold, italic, inline code and links. */
export function Markdown({ text }: { text: string }) {
  const out: ReactNode[] = [];
  const lines = text.split("\n");
  for (let i = 0; i < lines.length; i++) {
    const line = lines[i];
    const key = i;
    if (FENCE.test(line)) {
      const indent = line.length - line.trimStart().length;
      const lang = /```+\s*([\w+-]*)/.exec(line)?.[1] ?? "";
      const code: string[] = [];
      for (i++; i < lines.length && !FENCE.test(lines[i]); i++) code.push(lines[i].slice(Math.min(indent, lines[i].length - lines[i].trimStart().length)));
      out.push(<CodeBlock key={key} lang={lang} code={code.join("\n")} />);
    } else if (/^#{1,6} /.test(line)) {
      out.push(
        <div key={key} className="font-semibold">
          {inline(line.replace(/^#{1,6} /, ""))}
        </div>,
      );
    } else if (line.includes("|") && i + 1 < lines.length && lines[i + 1].includes("-") && TABLE_RULE.test(lines[i + 1])) {
      const rows: string[][] = [];
      for (i += 2; i < lines.length && lines[i].includes("|"); i++) rows.push(cells(lines[i]));
      i--;
      out.push(<Table key={key} head={cells(line)} rows={rows} />);
    } else if (ITEM.test(line)) {
      const items: RegExpExecArray[] = [];
      for (let m = ITEM.exec(line); m; m = i + 1 < lines.length ? ITEM.exec(lines[i + 1]) : null) {
        if (items.length) i++;
        items.push(m);
      }
      out.push(
        <div key={key} className="flex flex-col gap-0.5">
          {items.map(([, indent, marker, body], j) => (
            <div key={j} className="flex gap-1.5" style={{ paddingLeft: Math.min(Math.floor(indent.length / 2), 5) * 14 }}>
              <span className="shrink-0 text-muted-foreground">{/\d/.test(marker) ? marker : "•"}</span>
              <span className="min-w-0 break-words">{inline(body)}</span>
            </div>
          ))}
        </div>,
      );
    } else if (/^\s*(---+|\*\*\*+)\s*$/.test(line)) {
      out.push(<hr key={key} />);
    } else if (line.startsWith(">")) {
      out.push(
        <div key={key} className="border-l-2 pl-2 text-muted-foreground">
          {inline(line.replace(/^>\s?/, ""))}
        </div>,
      );
    } else if (line.trim()) {
      out.push(
        <p key={key} className="break-words">
          {inline(line)}
        </p>,
      );
    }
  }
  return <div className="flex flex-col gap-1.5 text-sm">{out}</div>;
}

function CodeBlock({ code, lang }: { code: string; lang: string }) {
  const t = useT();
  const create = useContext(ManifestContext);
  const [copied, setCopied] = useState(false);
  const copy = () => {
    void Clipboard.SetText(code);
    setCopied(true);
    window.setTimeout(() => setCopied(false), 1500);
  };
  const manifest = /^ya?ml$/i.test(lang) && /^\s*(- )?apiVersion:/m.test(code) && /^\s*(- )?kind:/m.test(code);
  return (
    <div className="overflow-hidden rounded-lg border border-border/80">
      <div className="flex h-7 items-center gap-1 border-b border-border/75 bg-muted/55 pr-1 pl-3 text-xs text-muted-foreground">
        <span className="min-w-0 flex-1 truncate font-mono">{lang}</span>
        {create && manifest && (
          <button className="flex items-center gap-1 rounded px-1.5 py-0.5 hover:bg-accent hover:text-foreground" onClick={() => create(code)}>
            <FilePlusIcon className="size-3.5" /> {t("shell.terminal.createResource")}
          </button>
        )}
        <button className="rounded p-1 hover:bg-accent hover:text-foreground" aria-label={copied ? t("common.copied") : t("common.copy")} onClick={copy}>
          {copied ? <CheckIcon className="size-3.5" /> : <CopyIcon className="size-3.5" />}
        </button>
      </div>
      <pre className="selectable overflow-x-auto bg-muted/30 px-3 py-2 font-mono text-xs [font-variant-ligatures:none]">{code}</pre>
    </div>
  );
}

function Table({ head, rows }: { head: string[]; rows: string[][] }) {
  return (
    <div className="overflow-x-auto">
      <table className="text-xs">
        <thead className="text-left text-muted-foreground">
          <tr>
            {head.map((c, i) => (
              <th key={i} className="py-1 pr-3 font-medium">
                {inline(c)}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((r, i) => (
            <tr key={i} className="border-t border-border/60">
              {head.map((_, j) => (
                <td key={j} className="py-1 pr-3 align-top">
                  {inline(r[j] ?? "")}
                </td>
              ))}
            </tr>
          ))}
        </tbody>
      </table>
    </div>
  );
}

/** Splits a table row; a pipe inside a cell is written as "\|". */
function cells(line: string): string[] {
  return line
    .replace(/\\\|/g, "\0")
    .trim()
    .replace(/^\||\|$/g, "")
    .split("|")
    .map((c) => c.trim().replace(/\0/g, "|"));
}

function inline(s: string): ReactNode[] {
  const parts: ReactNode[] = [];
  const re = /(\*\*[^*]+\*\*|\*[^*\s][^*]*\*|`[^`]+`|\[[^\]]+\]\([^)]+\))/g;
  let at = 0;
  for (const m of s.matchAll(re)) {
    parts.push(s.slice(at, m.index));
    const t = m[0];
    if (t.startsWith("**")) parts.push(<strong key={m.index}>{inline(t.slice(2, -2))}</strong>);
    else if (t.startsWith("`")) parts.push(<code key={m.index} className="rounded bg-muted px-1 font-mono text-xs [font-variant-ligatures:none]">{t.slice(1, -1)}</code>);
    else if (t.startsWith("[")) {
      const [, label, url] = /^\[([^\]]+)\]\(([^)]+)\)$/.exec(t) ?? [];
      parts.push(
        /^https?:\/\//.test(url ?? "") ? (
          <button key={m.index} title={url} className="font-medium text-primary hover:underline" onClick={() => void Browser.OpenURL(url)}>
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
