// Color themes, in pairs of a light and a dark one. A theme overrides the CSS
// variables of the stylesheet (global.css), and colors the terminals and the
// log view.

/** The editor's YAML colors. */
interface SyntaxColors {
  key: string;
  string: string;
  number: string;
  comment: string;
}

/** The 16 ANSI colors and the default colors of a terminal (xterm.js theme). */
export interface TerminalColors {
  background: string;
  foreground: string;
  cursor?: string;
  selectionBackground?: string;
  black: string;
  red: string;
  green: string;
  yellow: string;
  blue: string;
  magenta: string;
  cyan: string;
  white: string;
  brightBlack: string;
  brightRed: string;
  brightGreen: string;
  brightYellow: string;
  brightBlue: string;
  brightMagenta: string;
  brightCyan: string;
  brightWhite: string;
}

interface Palette {
  background: string;
  foreground: string;
  card: string;
  popover: string;
  primary: string;
  primaryForeground: string;
  secondary: string;
  muted: string;
  mutedForeground: string;
  accent: string;
  destructive: string;
  border: string;
  input: string;
  ring: string;
  sidebar: string;
  sidebarAccent: string;
  sidebarBorder: string;
  success: string;
  warning: string;
  info: string;
}

export interface Theme {
  id: string;
  name: string;
  dark: boolean;
  palette: Palette;
  terminal: TerminalColors;
  syntax?: SyntaxColors; // none: Monaco's own light or dark colors
  displayFont?: string; // for large titles; none: the UI font
  pair: string; // the theme the light/dark switch goes to
}

// Warm paper and terracotta, with serif titles
const SERIF = '"Iowan Old Style", Charter, Georgia, "Songti SC", "Noto Serif CJK SC", serif';

const CLAY_LIGHT_TERMINAL: TerminalColors = {
  background: "#fbfaf6",
  foreground: "#2b2a27",
  cursor: "#c96442",
  selectionBackground: "#c9644230",
  black: "#2b2a27",
  red: "#b3401e",
  green: "#4d7a35",
  yellow: "#93650c",
  blue: "#3a6a9e",
  magenta: "#8f4f86",
  cyan: "#2f7a78",
  white: "#6b6a63",
  brightBlack: "#57554f",
  brightRed: "#c96442",
  brightGreen: "#5e8f44",
  brightYellow: "#ad7a14",
  brightBlue: "#4a7fb6",
  brightMagenta: "#a5649b",
  brightCyan: "#3b8f8c",
  brightWhite: "#9c998f",
};

const CLAY_DARK_TERMINAL: TerminalColors = {
  background: "#1f1e1d",
  foreground: "#e8e5dc",
  cursor: "#d97757",
  selectionBackground: "#d9775740",
  black: "#30302e",
  red: "#e8846a",
  green: "#9cc283",
  yellow: "#e3b866",
  blue: "#88b2e0",
  magenta: "#d49ac9",
  cyan: "#7cc4bf",
  white: "#c9c6bc",
  brightBlack: "#7d7a72",
  brightRed: "#f0a088",
  brightGreen: "#b4d69e",
  brightYellow: "#efcb86",
  brightBlue: "#a5c6ea",
  brightMagenta: "#e2b3d9",
  brightCyan: "#9ad6d1",
  brightWhite: "#f4f2ec",
};

export const THEMES: Theme[] = [
  {
    id: "clay-light",
    name: "Clay Light",
    dark: false,
    pair: "clay-dark",
    displayFont: SERIF,
    terminal: CLAY_LIGHT_TERMINAL,
    palette: {
      background: "#faf9f5",
      foreground: "#1f1e1d",
      card: "#faf9f5", // the page's own color: cards stand out by their border, not by white
      popover: "#fdfcf9",
      primary: "#c15f3c",
      primaryForeground: "#ffffff",
      secondary: "#f0eee6",
      muted: "#f0eee6",
      mutedForeground: "#6b6a63",
      accent: "#ebe8de",
      destructive: "#b3261e",
      border: "#e5e2d8",
      input: "#dcd8cd",
      ring: "#c15f3c",
      sidebar: "#f3f1ea",
      sidebarAccent: "#e8e5db",
      sidebarBorder: "#e3e0d6",
      success: "#3f7a37",
      warning: "#875800",
      info: "#2f689f",
    },
  },
  {
    id: "clay-dark",
    name: "Clay Dark",
    dark: true,
    pair: "clay-light",
    displayFont: SERIF,
    terminal: CLAY_DARK_TERMINAL,
    palette: {
      background: "#262624",
      foreground: "#ece9e1",
      card: "#292927",
      popover: "#30302e",
      primary: "#d97757",
      primaryForeground: "#ffffff",
      secondary: "#383735",
      muted: "#30302e",
      mutedForeground: "#a8a59c",
      accent: "#3a3936",
      destructive: "#f2776b",
      border: "#3b3a37",
      input: "#4a4945",
      ring: "#d97757",
      sidebar: "#1f1e1d",
      sidebarAccent: "#2f2e2c",
      sidebarBorder: "#2e2d2b",
      success: "#86c07c",
      warning: "#e2b35e",
      info: "#82b2e4",
    },
  },
  {
    id: "dracula-light",
    name: "Dracula Light",
    dark: false,
    pair: "dracula",
    // IntelliJ IDEA's light theme; colors too faint to read as text have more contrast than its own
    syntax: { key: "#0033b3", string: "#067d17", number: "#1750eb", comment: "#767676" },
    palette: {
      background: "#ffffff",
      foreground: "#080808",
      card: "#ffffff",
      popover: "#ffffff",
      primary: "#2166a4",
      primaryForeground: "#ffffff",
      secondary: "#ebebeb",
      muted: "#f5f5f5",
      mutedForeground: "#6e6e6e",
      accent: "#e6e6e6",
      destructive: "#be212b",
      border: "#d1d1d1",
      input: "#c4c4c4",
      ring: "#2166a4",
      sidebar: "#f2f2f2",
      sidebarAccent: "#e6e6e6",
      sidebarBorder: "#d1d1d1",
      success: "#067315",
      warning: "#795f00",
      info: "#2d66a0",
    },
    terminal: {
      background: "#ffffff",
      foreground: "#080808",
      cursor: "#000000",
      selectionBackground: "#a6d2ff",
      black: "#000000",
      red: "#ce0505",
      green: "#067d17",
      yellow: "#917200",
      blue: "#063fdb",
      magenta: "#b309b3",
      cyan: "#028484",
      white: "#656565",
      brightBlack: "#656565",
      brightRed: "#ff1616",
      brightGreen: "#15ab2a",
      brightYellow: "#b49110",
      brightBlue: "#2d61f0",
      brightMagenta: "#e617e6",
      brightCyan: "#12a5a5",
      brightWhite: "#929292",
    },
  },
  {
    id: "dracula",
    name: "Dracula",
    dark: true,
    pair: "dracula-light",
    // IntelliJ IDEA's Darcula; colors too faint to read as text have more contrast than its own
    syntax: { key: "#cf7e3b", string: "#a9b7c6", number: "#6897bb", comment: "#929292" },
    palette: {
      background: "#2b2b2b",
      foreground: "#bbbbbb",
      card: "#313335",
      popover: "#3c3f41",
      primary: "#77aff8",
      primaryForeground: "#1e1f22",
      secondary: "#484b4d",
      muted: "#393b3d",
      mutedForeground: "#a9a9a9",
      accent: "#484b4d",
      destructive: "#ff6b68",
      border: "#515151",
      input: "#646464",
      ring: "#77aff8",
      sidebar: "#3c3f41",
      sidebarAccent: "#484b4d",
      sidebarBorder: "#323232",
      success: "#75bf38",
      warning: "#d9a343",
      info: "#8eb1cc",
    },
    terminal: {
      background: "#2b2b2b",
      foreground: "#bbbbbb",
      cursor: "#bbbbbb",
      selectionBackground: "#214283",
      black: "#000000",
      red: "#f16360",
      green: "#64a330",
      yellow: "#ac8f0d",
      blue: "#4198d6",
      magenta: "#b07fc5",
      cyan: "#00a3a3",
      white: "#bbbbbb",
      brightBlack: "#747474",
      brightRed: "#ff4050",
      brightGreen: "#4fc414",
      brightYellow: "#e5bf00",
      brightBlue: "#1fb0ff",
      brightMagenta: "#ed7eed",
      brightCyan: "#00e5e5",
      brightWhite: "#ffffff",
    },
  },
  {
    id: "one-light",
    name: "One Light",
    dark: false,
    pair: "one-dark-pro",
    // Atom's One Light; some colors are darker than its own, to be readable as text
    syntax: { key: "#db3021", string: "#40803f", number: "#986801", comment: "#72737b" },
    palette: {
      background: "#fafafa",
      foreground: "#383a42",
      card: "#ffffff",
      popover: "#ffffff",
      primary: "#0f50de",
      primaryForeground: "#ffffff",
      secondary: "#eaeaeb",
      muted: "#f0f0f1",
      mutedForeground: "#686971",
      accent: "#e5e5e6",
      destructive: "#b1271a",
      border: "#dbdbdc",
      input: "#cccccf",
      ring: "#0f50de",
      sidebar: "#eaeaeb",
      sidebarAccent: "#dbdbdc",
      sidebarBorder: "#dbdbdc",
      success: "#356a34",
      warning: "#805701",
      info: "#01658f",
    },
    terminal: {
      background: "#fafafa",
      foreground: "#383a42",
      cursor: "#526fff",
      selectionBackground: "#526fff30",
      black: "#383a42",
      red: "#db3021",
      green: "#40803f",
      yellow: "#986801",
      blue: "#2d6af1",
      magenta: "#a626a4",
      cyan: "#017bb0",
      white: "#696c77",
      brightBlack: "#696c77",
      brightRed: "#e45649",
      brightGreen: "#50a14f",
      brightYellow: "#986801",
      brightBlue: "#4078f2",
      brightMagenta: "#a626a4",
      brightCyan: "#0184bc",
      brightWhite: "#909198",
    },
  },
  {
    id: "one-dark-pro",
    name: "One Dark Pro",
    dark: true,
    pair: "one-light",
    // The VS Code theme; some colors are lighter than its own, to be readable as text
    syntax: { key: "#e1717a", string: "#98c379", number: "#d19a66", comment: "#8e939b" },
    palette: {
      background: "#282c34",
      foreground: "#abb2bf",
      card: "#2c313a",
      popover: "#21252b",
      primary: "#63b0ef",
      primaryForeground: "#21252b",
      secondary: "#3a3f4b",
      muted: "#353b45",
      mutedForeground: "#a1a4ac",
      accent: "#3a3f4b",
      destructive: "#e37982",
      border: "#3e4452",
      input: "#495162",
      ring: "#63b0ef",
      sidebar: "#21252b",
      sidebarAccent: "#2c313a",
      sidebarBorder: "#181a1f",
      success: "#98c379",
      warning: "#e5c07b",
      info: "#57b7c3",
    },
    terminal: {
      background: "#282c34",
      foreground: "#abb2bf",
      cursor: "#528bff",
      selectionBackground: "#abb2bf30",
      black: "#3f4451",
      red: "#e46d77",
      green: "#8cc265",
      yellow: "#d18f52",
      blue: "#4aa5f0",
      magenta: "#c66fe1",
      cyan: "#42b3c2",
      white: "#d7dae0",
      brightBlack: "#6b758b",
      brightRed: "#ff616e",
      brightGreen: "#a5e075",
      brightYellow: "#f0a45d",
      brightBlue: "#4dc4ff",
      brightMagenta: "#de73ff",
      brightCyan: "#4cd1e0",
      brightWhite: "#e6e6e6",
    },
  },
  {
    id: "light-plus-moon-lite",
    name: "Light Plus Moon Lite",
    dark: false,
    pair: "dark-plus-moon-lite",
    // Our own light counterpart of Dark Plus Moon Lite, in its hues
    syntax: { key: "#1a71db", string: "#0e7f83", number: "#ac6021", comment: "#557f3a" },
    palette: {
      background: "#fbfaff",
      foreground: "#2a2540",
      card: "#ffffff",
      popover: "#ffffff",
      primary: "#5040a6",
      primaryForeground: "#ffffff",
      secondary: "#ece9f7",
      muted: "#f3f1fb",
      mutedForeground: "#69657c",
      accent: "#e4dff5",
      destructive: "#bb241c",
      border: "#dcd7ec",
      input: "#c9c2e0",
      ring: "#5040a6",
      sidebar: "#f1effa",
      sidebarAccent: "#e2ddf3",
      sidebarBorder: "#dcd7ec",
      success: "#0c7050",
      warning: "#766000",
      info: "#005dc8",
    },
    terminal: {
      background: "#fbfaff",
      foreground: "#32701a",
      cursor: "#0087ff",
      selectionBackground: "#5040a630",
      black: "#2a2540",
      red: "#cd3131",
      green: "#098354",
      yellow: "#787808",
      blue: "#2472c8",
      magenta: "#ba3eba",
      cyan: "#0d7e9a",
      white: "#69657c",
      brightBlack: "#69657c",
      brightRed: "#f14c4c",
      brightGreen: "#1ca56e",
      brightYellow: "#a09300",
      brightBlue: "#3b8eea",
      brightMagenta: "#d468d4",
      brightCyan: "#209ebd",
      brightWhite: "#8d889f",
    },
  },
  {
    id: "dark-plus-moon-lite",
    name: "Dark Plus Moon Lite",
    dark: true,
    pair: "light-plus-moon-lite",
    // The VS Code theme (moondevaa.darkplusmoonlite), whose terminal text is green; some colors are lighter than its own, to be readable as text
    syntax: { key: "#4f95ea", string: "#15bcc2", number: "#e09a5f", comment: "#619041" },
    palette: {
      background: "#171b22",
      foreground: "#dcdecf",
      card: "#1f242b",
      popover: "#1f242e",
      primary: "#a78ae2",
      primaryForeground: "#171b22",
      secondary: "#2a303a",
      muted: "#2a303a",
      mutedForeground: "#979796",
      accent: "#2c235a",
      destructive: "#e9756e",
      border: "#34383e",
      input: "#45494f",
      ring: "#a78ae2",
      sidebar: "#151a24",
      sidebarAccent: "#2c235a",
      sidebarBorder: "#2a2e35",
      success: "#16d497",
      warning: "#ecc100",
      info: "#75beff",
    },
    terminal: {
      background: "#151a24",
      foreground: "#4ba724",
      cursor: "#0087ff",
      selectionBackground: "#ffffff40",
      black: "#000000",
      red: "#d75858",
      green: "#0dbc79",
      yellow: "#e5e510",
      blue: "#3684db",
      magenta: "#c654c6",
      cyan: "#11a8cd",
      white: "#e5e5e5",
      brightBlack: "#666666",
      brightRed: "#f14c4c",
      brightGreen: "#23d18b",
      brightYellow: "#f5f543",
      brightBlue: "#3b8eea",
      brightMagenta: "#d670d6",
      brightCyan: "#29b8db",
      brightWhite: "#e5e5e5",
    },
  },
  {
    id: "github-light",
    name: "GitHub Light",
    dark: false,
    pair: "github-dark",
    palette: {
      background: "#ffffff",
      foreground: "#1f2328",
      card: "#ffffff",
      popover: "#ffffff",
      primary: "#0862cc",
      primaryForeground: "#ffffff",
      secondary: "#eaeef2",
      muted: "#f6f8fa",
      mutedForeground: "#59636e",
      accent: "#eaeef2",
      destructive: "#c1212b",
      border: "#d1d9e0",
      input: "#d1d9e0",
      ring: "#0862cc",
      sidebar: "#f6f8fa",
      sidebarAccent: "#e6eaef",
      sidebarBorder: "#d1d9e0",
      success: "#187533",
      warning: "#8c5d00",
      info: "#0862cc",
    },
    terminal: {
      background: "#ffffff",
      foreground: "#1f2328",
      cursor: "#0862cc",
      selectionBackground: "#0862cc30",
      black: "#1f2328",
      red: "#cf222e",
      green: "#116329",
      yellow: "#4d2d00",
      blue: "#0969da",
      magenta: "#8250df",
      cyan: "#1b7c83",
      white: "#59636e",
      brightBlack: "#393f46",
      brightRed: "#a40e26",
      brightGreen: "#1a7f37",
      brightYellow: "#633c01",
      brightBlue: "#218bff",
      brightMagenta: "#a475f9",
      brightCyan: "#3192aa",
      brightWhite: "#818b98",
    },
  },
  {
    id: "github-dark",
    name: "GitHub Dark",
    dark: true,
    pair: "github-light",
    palette: {
      background: "#0d1117",
      foreground: "#e6edf3",
      card: "#161b22",
      popover: "#161b22",
      primary: "#2f81f7",
      primaryForeground: "#ffffff",
      secondary: "#21262d",
      muted: "#161b22",
      mutedForeground: "#7d8590",
      accent: "#21262d",
      destructive: "#f85149",
      border: "#30363d",
      input: "#30363d",
      ring: "#2f81f7",
      sidebar: "#010409",
      sidebarAccent: "#161b22",
      sidebarBorder: "#21262d",
      success: "#3fb950",
      warning: "#d29922",
      info: "#58a6ff",
    },
    terminal: {
      background: "#0d1117",
      foreground: "#e6edf3",
      black: "#484f58",
      red: "#ff7b72",
      green: "#3fb950",
      yellow: "#d29922",
      blue: "#58a6ff",
      magenta: "#bc8cff",
      cyan: "#39c5cf",
      white: "#b1bac4",
      brightBlack: "#6e7681",
      brightRed: "#ffa198",
      brightGreen: "#56d364",
      brightYellow: "#e3b341",
      brightBlue: "#79c0ff",
      brightMagenta: "#d2a8ff",
      brightCyan: "#56d4dd",
      brightWhite: "#ffffff",
    },
  },
];

export function themeById(id: string | null | undefined): Theme | undefined {
  return THEMES.find((t) => t.id === id);
}

// palette field -> the CSS variables it sets
const VARS: [keyof Palette, string[]][] = [
  ["background", ["--background"]],
  ["foreground", ["--foreground", "--card-foreground", "--popover-foreground", "--accent-foreground", "--secondary-foreground", "--sidebar-foreground"]],
  ["card", ["--card"]],
  ["popover", ["--popover"]],
  ["primary", ["--primary"]],
  ["primaryForeground", ["--primary-foreground"]],
  ["secondary", ["--secondary"]],
  ["muted", ["--muted"]],
  ["mutedForeground", ["--muted-foreground"]],
  ["accent", ["--accent"]],
  ["destructive", ["--destructive"]],
  ["border", ["--border"]],
  ["input", ["--input"]],
  ["ring", ["--ring"]],
  ["sidebar", ["--sidebar"]],
  ["sidebarAccent", ["--sidebar-accent"]],
  ["sidebarBorder", ["--sidebar-border"]],
  ["success", ["--success"]],
  ["warning", ["--warning"]],
  ["info", ["--info"]],
];

/** Applies a theme to the document: the dark class, the palette and the terminal colors. */
export function applyTheme(t: Theme) {
  const root = document.documentElement;
  root.classList.toggle("dark", t.dark);
  for (const [field, vars] of VARS) {
    for (const v of vars) root.style.setProperty(v, t.palette[field]);
  }
  if (t.displayFont) root.style.setProperty("--display-font", t.displayFont);
  else root.style.removeProperty("--display-font");
  root.style.setProperty("--terminal-background", t.terminal.background);
  root.style.setProperty("--terminal-foreground", t.terminal.foreground);
  window.dispatchEvent(new CustomEvent(THEME_EVENT, { detail: t }));
}

/** Fired on window with the Theme when it changes, for terminals to recolor. */
export const THEME_EVENT = "theseus-theme";

let current: Theme = THEMES[0];

/** The theme in use. */
export function currentTheme(): Theme {
  return current;
}

export function setCurrentTheme(t: Theme) {
  current = t;
  applyTheme(t);
}
