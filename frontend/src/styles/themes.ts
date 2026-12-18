// Color themes. Light and Dark are the stylesheet's own palettes (global.css);
// the others override its CSS variables. Each theme also colors the
// terminals and the log view.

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
  palette?: Palette; // none: the stylesheet's light or dark palette
  terminal: TerminalColors;
}

// xterm's own colors, on the near-black the app used before themes
const DEFAULT_TERMINAL: TerminalColors = {
  background: "#0a0a0a",
  foreground: "#e5e5e5",
  black: "#2e3436",
  red: "#cc0000",
  green: "#4e9a06",
  yellow: "#c4a000",
  blue: "#3465a4",
  magenta: "#75507b",
  cyan: "#06989a",
  white: "#d3d7cf",
  brightBlack: "#555753",
  brightRed: "#ef2929",
  brightGreen: "#8ae234",
  brightYellow: "#fce94f",
  brightBlue: "#729fcf",
  brightMagenta: "#ad7fa8",
  brightCyan: "#34e2e2",
  brightWhite: "#eeeeec",
};

// GitHub's light terminal colors, for the Light theme
const LIGHT_TERMINAL: TerminalColors = {
  background: "#ffffff",
  foreground: "#1f2328",
  cursor: "#1f2328",
  selectionBackground: "#b6d7ff",
  black: "#24292f",
  red: "#cf222e",
  green: "#116329",
  yellow: "#4d2d00",
  blue: "#0969da",
  magenta: "#8250df",
  cyan: "#1b7c83",
  white: "#6e7781",
  brightBlack: "#57606a",
  brightRed: "#a40e26",
  brightGreen: "#1a7f37",
  brightYellow: "#633c01",
  brightBlue: "#218bff",
  brightMagenta: "#a475f9",
  brightCyan: "#3192aa",
  brightWhite: "#8c959f",
};

const SOLARIZED_ANSI = {
  black: "#073642",
  red: "#dc322f",
  green: "#859900",
  yellow: "#b58900",
  blue: "#268bd2",
  magenta: "#d33682",
  cyan: "#2aa198",
  white: "#eee8d5",
  brightBlack: "#586e75",
  brightRed: "#cb4b16",
  brightGreen: "#859900",
  brightYellow: "#b58900",
  brightBlue: "#6c71c4",
  brightMagenta: "#d33682",
  brightCyan: "#2aa198",
  brightWhite: "#fdf6e3",
};

export const THEMES: Theme[] = [
  { id: "light", name: "Light", dark: false, terminal: LIGHT_TERMINAL },
  { id: "dark", name: "Dark", dark: true, terminal: DEFAULT_TERMINAL },
  {
    id: "nord",
    name: "Nord",
    dark: true,
    palette: {
      background: "#2e3440",
      foreground: "#d8dee9",
      card: "#3b4252",
      popover: "#3b4252",
      primary: "#88c0d0",
      primaryForeground: "#2e3440",
      secondary: "#434c5e",
      muted: "#3b4252",
      mutedForeground: "#9aa5b9",
      accent: "#434c5e",
      destructive: "#bf616a",
      border: "#434c5e",
      input: "#4c566a",
      ring: "#88c0d0",
      sidebar: "#292e39",
      sidebarAccent: "#3b4252",
      sidebarBorder: "#3b4252",
      success: "#a3be8c",
      warning: "#ebcb8b",
      info: "#81a1c1",
    },
    terminal: {
      background: "#2e3440",
      foreground: "#d8dee9",
      black: "#3b4252",
      red: "#bf616a",
      green: "#a3be8c",
      yellow: "#ebcb8b",
      blue: "#81a1c1",
      magenta: "#b48ead",
      cyan: "#88c0d0",
      white: "#e5e9f0",
      brightBlack: "#4c566a",
      brightRed: "#bf616a",
      brightGreen: "#a3be8c",
      brightYellow: "#ebcb8b",
      brightBlue: "#81a1c1",
      brightMagenta: "#b48ead",
      brightCyan: "#8fbcbb",
      brightWhite: "#eceff4",
    },
  },
  {
    id: "dracula",
    name: "Dracula",
    dark: true,
    palette: {
      background: "#282a36",
      foreground: "#f8f8f2",
      card: "#2f3241",
      popover: "#343746",
      primary: "#bd93f9",
      primaryForeground: "#282a36",
      secondary: "#44475a",
      muted: "#343746",
      mutedForeground: "#a0a7c0",
      accent: "#44475a",
      destructive: "#ff5555",
      border: "#44475a",
      input: "#44475a",
      ring: "#bd93f9",
      sidebar: "#21222c",
      sidebarAccent: "#343746",
      sidebarBorder: "#191a21",
      success: "#50fa7b",
      warning: "#f1fa8c",
      info: "#8be9fd",
    },
    terminal: {
      background: "#282a36",
      foreground: "#f8f8f2",
      black: "#21222c",
      red: "#ff5555",
      green: "#50fa7b",
      yellow: "#f1fa8c",
      blue: "#bd93f9",
      magenta: "#ff79c6",
      cyan: "#8be9fd",
      white: "#f8f8f2",
      brightBlack: "#6272a4",
      brightRed: "#ff6e6e",
      brightGreen: "#69ff94",
      brightYellow: "#ffffa5",
      brightBlue: "#d6acff",
      brightMagenta: "#ff92df",
      brightCyan: "#a4ffff",
      brightWhite: "#ffffff",
    },
  },
  {
    id: "solarized-light",
    name: "Solarized Light",
    dark: false,
    palette: {
      background: "#fdf6e3",
      foreground: "#586e75",
      card: "#fdf6e3",
      popover: "#fdf6e3",
      primary: "#268bd2",
      primaryForeground: "#fdf6e3",
      secondary: "#eee8d5",
      muted: "#eee8d5",
      mutedForeground: "#839496",
      accent: "#eee8d5",
      destructive: "#dc322f",
      border: "#e4dcc8",
      input: "#e4dcc8",
      ring: "#268bd2",
      sidebar: "#f5efdc",
      sidebarAccent: "#eee8d5",
      sidebarBorder: "#e4dcc8",
      success: "#859900",
      warning: "#b58900",
      info: "#268bd2",
    },
    terminal: { background: "#fdf6e3", foreground: "#586e75", cursor: "#586e75", selectionBackground: "#eee8d5", ...SOLARIZED_ANSI },
  },
  {
    id: "solarized-dark",
    name: "Solarized Dark",
    dark: true,
    palette: {
      background: "#002b36",
      foreground: "#93a1a1",
      card: "#073642",
      popover: "#073642",
      primary: "#268bd2",
      primaryForeground: "#fdf6e3",
      secondary: "#073642",
      muted: "#073642",
      mutedForeground: "#657b83",
      accent: "#0a4352",
      destructive: "#dc322f",
      border: "#0f4a57",
      input: "#0f4a57",
      ring: "#268bd2",
      sidebar: "#00252f",
      sidebarAccent: "#073642",
      sidebarBorder: "#0a3a45",
      success: "#859900",
      warning: "#b58900",
      info: "#268bd2",
    },
    terminal: { background: "#002b36", foreground: "#93a1a1", ...SOLARIZED_ANSI },
  },
  {
    id: "github-dark",
    name: "GitHub Dark",
    dark: true,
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
  {
    id: "tokyo-night",
    name: "Tokyo Night",
    dark: true,
    palette: {
      background: "#1a1b26",
      foreground: "#c0caf5",
      card: "#1f2335",
      popover: "#1f2335",
      primary: "#7aa2f7",
      primaryForeground: "#1a1b26",
      secondary: "#292e42",
      muted: "#1f2335",
      mutedForeground: "#737aa2",
      accent: "#292e42",
      destructive: "#f7768e",
      border: "#292e42",
      input: "#3b4261",
      ring: "#7aa2f7",
      sidebar: "#16161e",
      sidebarAccent: "#1f2335",
      sidebarBorder: "#101014",
      success: "#9ece6a",
      warning: "#e0af68",
      info: "#7dcfff",
    },
    terminal: {
      background: "#1a1b26",
      foreground: "#c0caf5",
      black: "#15161e",
      red: "#f7768e",
      green: "#9ece6a",
      yellow: "#e0af68",
      blue: "#7aa2f7",
      magenta: "#bb9af7",
      cyan: "#7dcfff",
      white: "#a9b1d6",
      brightBlack: "#414868",
      brightRed: "#f7768e",
      brightGreen: "#9ece6a",
      brightYellow: "#e0af68",
      brightBlue: "#7aa2f7",
      brightMagenta: "#bb9af7",
      brightCyan: "#7dcfff",
      brightWhite: "#c0caf5",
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
    for (const v of vars) {
      if (t.palette) root.style.setProperty(v, t.palette[field]);
      else root.style.removeProperty(v);
    }
  }
  root.style.setProperty("--terminal-background", t.terminal.background);
  root.style.setProperty("--terminal-foreground", t.terminal.foreground);
  window.dispatchEvent(new CustomEvent(THEME_EVENT, { detail: t }));
}

/** Fired on window with the Theme when it changes, for terminals to recolor. */
export const THEME_EVENT = "kbx-theme";

let current: Theme = THEMES[0];

/** The theme in use. */
export function currentTheme(): Theme {
  return current;
}

export function setCurrentTheme(t: Theme) {
  current = t;
  applyTheme(t);
}
