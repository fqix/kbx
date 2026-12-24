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

/** The text as spans, to put into a <pre>; plain until the editor's code has loaded. */
export function HighlightedText({ text, language }: { text: string; language: Language }) {
  const [done, setDone] = useState<{ text: string; lines: Token[][] } | null>(null);
  useEffect(() => {
    if (text.length > MAX_CHARS) return;
    let live = true;
    void import("@/utils/monaco")
      .then((m) => m.tokensOf(text, language))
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

  if (done?.text !== text) return <>{text}</>;
  const { dark, syntax } = currentTheme();
  const colors = { ...(dark ? DARK : LIGHT), ...syntax };
  return text.split(/\r\n|\r|\n/).map((line, i) => (
    <Fragment key={i}>
      {i > 0 && "\n"}
      {(done.lines[i] ?? []).map((tok, j, all) => {
        const part = line.slice(tok.offset, all[j + 1]?.offset);
        const kind = KINDS[tok.type.split(".")[0]];
        return kind ? (
          <span key={j} style={{ color: colors[kind] }}>
            {part}
          </span>
        ) : (
          part
        );
      })}
    </Fragment>
  ));
}
