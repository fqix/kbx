// UI language: English and Simplified Chinese dictionaries, the chosen language
// (remembered, "system" by default) and t() to look strings up.
//
// en/ is the source of keys; zh-CN/ is typed from it, so a missing or extra key
// fails the type check. Entries are grouped by UI area, one file per area.
import { createContext, Fragment, useCallback, useContext, useMemo, useState, type ReactNode } from "react";
import { en } from "./en";
import { zhCN } from "./zh-CN";

export type Lang = "en" | "zh-CN";
export type LangSetting = "system" | Lang;

/** An entry that depends on params.count: English needs both forms. */
export type Plural = { one: string; other: string };

/** The shape of a dictionary: the keys of en, where a plural entry may be a plain string. */
type Localized<T> = { [K in keyof T]: T[K] extends Plural ? string | Plural : T[K] extends string ? string : Localized<T[K]> };
export type Messages = Localized<typeof en>;

type Leaves<T, P extends string = ""> = {
  [K in keyof T & string]: T[K] extends string | Plural ? `${P}${K}` : Leaves<T[K], `${P}${K}.`>;
}[keyof T & string];
/** A dictionary key such as "common.cancel" or "helm.uninstall.confirm". */
export type MessageKey = Leaves<typeof en>;
/** Values for "{name}" placeholders; null and undefined read as "". */
export type Params = Record<string, string | number | null | undefined>;

const DICTS: Record<Lang, Messages> = { en, "zh-CN": zhCN };
const STORAGE_KEY = "theseus.lang";

function systemLang(): Lang {
  const langs = navigator.languages?.length ? navigator.languages : [navigator.language];
  return /^zh\b/i.test(langs[0] ?? "") ? "zh-CN" : "en";
}

function savedSetting(): LangSetting {
  const v = localStorage.getItem(STORAGE_KEY);
  return v === "en" || v === "zh-CN" ? v : "system";
}

// The current language, also for code outside components (module-level t()).
let current: Lang = resolve(savedSetting());

function resolve(s: LangSetting): Lang {
  return s === "system" ? systemLang() : s;
}

function lookup(lang: Lang, key: string): string | Plural | undefined {
  let v: unknown = DICTS[lang];
  for (const part of key.split(".")) v = (v as Record<string, unknown> | undefined)?.[part];
  return v as string | Plural | undefined;
}

function pick(entry: string | Plural, params?: Params): string {
  if (typeof entry === "string") return entry;
  return params?.count === 1 ? entry.one : entry.other;
}

/** Looks a key up in the current language: "{name}" is replaced by params.name. */
export function t(key: MessageKey, params?: Params): string {
  const entry = lookup(current, key) ?? lookup("en", key) ?? key;
  const s = pick(entry, params);
  return params ? s.replace(/\{(\w+)\}/g, (m, k) => (k in params ? String(params[k] ?? "") : m)) : s;
}

/**
 * The locale for dates and times: the language of the UI, in the user's own
 * region if the system lists one for it (en-GB, say).
 */
export function dateLocale(): string {
  const base = current.split("-")[0];
  return navigator.languages?.find((l) => l.split("-")[0] === base) ?? current;
}

/** Like t(), for sentences with elements inside: params may be React nodes. */
export function tx(key: MessageKey, params: Record<string, ReactNode>): ReactNode {
  const count = typeof params.count === "number" ? params.count : undefined;
  const s = pick(lookup(current, key) ?? lookup("en", key) ?? key, count === undefined ? undefined : { count });
  return s.split(/(\{\w+\})/).map((part, i) => {
    const m = /^\{(\w+)\}$/.exec(part);
    return <Fragment key={i}>{m && m[1] in params ? params[m[1]] : part}</Fragment>;
  });
}

type I18n = { lang: Lang; setting: LangSetting; setLang: (s: LangSetting) => void };
const Ctx = createContext<I18n>({ lang: current, setting: "system", setLang: () => {} });

export function I18nProvider({ children }: { children: ReactNode }) {
  const [setting, setSetting] = useState<LangSetting>(savedSetting);
  const lang = resolve(setting);
  current = lang;
  const setLang = useCallback((s: LangSetting) => {
    if (s === "system") localStorage.removeItem(STORAGE_KEY);
    else localStorage.setItem(STORAGE_KEY, s);
    current = resolve(s);
    document.documentElement.lang = current;
    setSetting(s);
  }, []);
  const value = useMemo(() => ({ lang, setting, setLang }), [lang, setting, setLang]);
  return <Ctx.Provider value={value}>{children}</Ctx.Provider>;
}

/**
 * The language, its setting and a setter. A component that shows translated
 * text calls useI18n() (or useT()) so that it re-renders when the language
 * changes; t() itself can be called anywhere.
 */
export function useI18n(): I18n {
  return useContext(Ctx);
}

/** t, bound to a re-render on language change. */
export function useT(): typeof t {
  useContext(Ctx);
  return t;
}

document.documentElement.lang = current;
