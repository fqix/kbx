// Text with the colors of the YAML editor, for values that are shown but not
// edited: far lighter than an editor each, and it marks no errors, as a value
// may be a template that is no valid YAML.
import { Fragment, useEffect, useReducer, useState } from "react";
import { currentTheme, THEME_EVENT } from "@/styles/themes";

// Monaco's own colors, for themes without theirs and for keywords (true, null)
const LIGHT = { key: "#008080", string: "#0451a5", number: "#098658", comment: "#008000", keyword: "#0000ff" };
const DARK = { key: "#3dc9b0", string: "#ce9178", number: "#b5cea8", comment: "#608b4e", keyword: "#569cd6" };
const KINDS: Record<string, keyof typeof LIGHT> = { type: "key", string: "string", number: "number", comment: "comment", keyword: "keyword" };

type Language = "yaml" | "toml";
const LANGUAGES = new Map<string, Language>([["yaml", "yaml"], ["yml", "yaml"], ["json", "yaml"] /* JSON is YAML too */, ["toml", "toml"]]);

/** The language that a file name tells, if it is one that can be colored. */
export function languageOf(name: string): Language | undefined {
  return LANGUAGES.get(name.slice(name.lastIndexOf(".") + 1).toLowerCase());
}

const MAX_CHARS = 50_000; // more is shown without colors: each token is an element

type Token = { offset: number; type: string };

/** The tokens of each line of the text; null until the editor's code has loaded, and for a text that is too long. */
export function useTokens(text: string, language: Language | "diff"): Token[][] | null {
  const [done, setDone] = useState<{ text: string; lines: Token[][] } | null>(null);
  useEffect(() => {
    if (text.length > MAX_CHARS) return;
    let live = true;
    void import("@/utils/monaco")
      .then((m) => (language === "diff" ? diffTokens(text, (side) => m.tokensOf(side, "yaml")) : m.tokensOf(text, language)))
      .then((lines) => live && setDone({ text, lines }))
      .catch(() => {}); // stays plain
    return () => {
      live = false;
    };
  }, [text, language]);
  const [, redraw] = useReducer((n: number) => n + 1, 0);
  useEffect(() => {
    window.addEventListener(THEME_EVENT, redraw);
    return () => window.removeEventListener(THEME_EVENT, redraw);
  }, []);
  return done?.text === text ? done.lines : null;
}

/**
 * The tokens of the YAML in a unified diff, by line and without the sign in
 * front; none for the other lines. The old and the new side are read apart:
 * a bracket that only one of them opens must not color the other.
 */
async function diffTokens(diff: string, tokenize: (yaml: string) => Promise<Token[][]>): Promise<Token[][]> {
  const lines = diff.split("\n");
  const out: Token[][] = [];
  for (let i = 0; i < lines.length; i++) {
    const hunk = /^@@ -\d+,(\d+) \+\d+,(\d+) @@/.exec(lines[i]);
    if (!hunk) continue;
    // the counts tell where the hunk ends: a removed "-- x" looks like a header
    const left = { "-": Number(hunk[1]), "+": Number(hunk[2]) };
    const sides = { "-": [] as number[], "+": [] as number[] };
    while (i + 1 < lines.length && (left["-"] > 0 || left["+"] > 0)) {
      i++;
      for (const side of ["-", "+"] as const) {
        if (lines[i][0] !== " " && lines[i][0] !== side) continue;
        left[side]--;
        sides[side].push(i);
      }
    }
    for (const at of [sides["-"], sides["+"]]) {
      const tokens = await tokenize(at.map((n) => lines[n].slice(1).replace(/\r/g, " ")).join("\n"));
      at.forEach((n, j) => (out[n] = tokens[j]));
    }
  }
  return out;
}

/** One line in the colors of its tokens. */
export function ColoredLine({ line, tokens }: { line: string; tokens: Token[] }) {
  const { dark, syntax } = currentTheme();
  const colors = { ...(dark ? DARK : LIGHT), ...syntax };
  return tokens.map((tok, i) => {
    const part = line.slice(tok.offset, tokens[i + 1]?.offset);
    const kind = KINDS[tok.type.split(".")[0]];
    return kind ? (
      <span key={i} style={{ color: colors[kind] }}>
        {part}
      </span>
    ) : (
      part
    );
  });
}

/** The text as spans, to put into a <pre>; plain until the editor's code has loaded. */
export function HighlightedText({ text, language }: { text: string; language: Language }) {
  const tokens = useTokens(text, language);
  if (!tokens) return <>{text}</>;
  return text.split(/\r\n|\r|\n/).map((line, i) => (
    <Fragment key={i}>
      {i > 0 && "\n"}
      <ColoredLine line={line} tokens={tokens[i] ?? []} />
    </Fragment>
  ));
}
