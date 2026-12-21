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
  displayFont?: string; // for large titles; none: the UI font
  pair?: string; // the theme the light/dark switch goes to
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

// Modern Linear-midnight ANSI colors for the default Dark theme
const DEFAULT_TERMINAL: TerminalColors = {
  background: "#0c0e15",
  foreground: "#e2e8f0",
  cursor: "#818cf8",
  selectionBackground: "#6366f138",
  black: "#1e2230",
  red: "#f87171",
  green: "#34d399",
  yellow: "#fbbf24",
  blue: "#60a5fa",
  magenta: "#c084fc",
  cyan: "#38bdf8",
  white: "#cbd5e1",
  brightBlack: "#64748b",
  brightRed: "#fca5a5",
  brightGreen: "#6ee7b7",
  brightYellow: "#fde68a",
  brightBlue: "#93c5fd",
  brightMagenta: "#d8b4fe",
  brightCyan: "#7dd3fc",
  brightWhite: "#f8fafc",
};

// Crisp light terminal colors for the default Light theme
const LIGHT_TERMINAL: TerminalColors = {
  background: "#fcfcfd",
  foreground: "#1e2230",
  cursor: "#4f46e5",
  selectionBackground: "#4f46e524",
  black: "#1e2230",
  red: "#dc2626",
  green: "#059669",
  yellow: "#b45309",
  blue: "#2563eb",
  magenta: "#7c3aed",
  cyan: "#0284c7",
  white: "#64748b",
  brightBlack: "#475569",
  brightRed: "#b91c1c",
  brightGreen: "#10b981",
  brightYellow: "#d97706",
  brightBlue: "#3b82f6",
  brightMagenta: "#8b5cf6",
  brightCyan: "#0ea5e9",
  brightWhite: "#94a3b8",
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
  { id: "light", name: "Linear Light", dark: false, pair: "dark", terminal: LIGHT_TERMINAL },
  { id: "dark", name: "Linear Dark", dark: true, pair: "light", terminal: DEFAULT_TERMINAL },
  {
    id: "k8s-blue",
    name: "Kubernetes Blue",
    dark: true,
    palette: {
      background: "#0d1321",
      foreground: "#e6eefb",
      card: "#121a2d",
      popover: "#141e33",
      primary: "#3b82f6",
      primaryForeground: "#ffffff",
      secondary: "#1a2540",
      muted: "#151f36",
      mutedForeground: "#8899b8",
      accent: "#1d2947",
      destructive: "#f87171",
      border: "#223052",
      input: "#26365c",
      ring: "#3b82f6",
      sidebar: "#090e1a",
      sidebarAccent: "#141e33",
      sidebarBorder: "#18233c",
      success: "#34d399",
      warning: "#fbbf24",
      info: "#60a5fa",
    },
    terminal: {
      ...DEFAULT_TERMINAL,
      background: "#0a0f1c",
      foreground: "#e6eefb",
      cursor: "#3b82f6",
      selectionBackground: "#3b82f638",
    },
  },
  {
    id: "catppuccin",
    name: "Catppuccin",
    dark: true,
    palette: {
      background: "#1e1e2e",
      foreground: "#cdd6f4",
      card: "#242538",
      popover: "#26273b",
      primary: "#89b4fa",
      primaryForeground: "#11111b",
      secondary: "#313244",
      muted: "#292a3d",
      mutedForeground: "#9399b2",
      accent: "#313244",
      destructive: "#f38ba8",
      border: "#313244",
      input: "#45475a",
      ring: "#89b4fa",
      sidebar: "#181825",
      sidebarAccent: "#27283b",
      sidebarBorder: "#252637",
      success: "#a6e3a1",
      warning: "#f9e2af",
      info: "#89dceb",
    },
    terminal: {
      background: "#181825",
      foreground: "#cdd6f4",
      cursor: "#f5e0dc",
      selectionBackground: "#585b7066",
      black: "#45475a",
      red: "#f38ba8",
      green: "#a6e3a1",
      yellow: "#f9e2af",
      blue: "#89b4fa",
      magenta: "#f5c2e7",
      cyan: "#94e2d5",
      white: "#bac2de",
      brightBlack: "#585b70",
      brightRed: "#f38ba8",
      brightGreen: "#a6e3a1",
      brightYellow: "#f9e2af",
      brightBlue: "#89b4fa",
      brightMagenta: "#f5c2e7",
      brightCyan: "#94e2d5",
      brightWhite: "#a6adc8",
    },
  },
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
    // muted and status colors are darker than Solarized's own, to be readable as text
    palette: {
      background: "#fdf6e3",
      foreground: "#586e75",
      card: "#fdf6e3",
      popover: "#fdf6e3",
      primary: "#268bd2",
      primaryForeground: "#fdf6e3",
      secondary: "#eee8d5",
      muted: "#eee8d5",
      mutedForeground: "#626e70",
      accent: "#eee8d5",
      destructive: "#bd2a28",
      border: "#e4dcc8",
      input: "#e4dcc8",
      ring: "#268bd2",
      sidebar: "#f5efdc",
      sidebarAccent: "#eee8d5",
      sidebarBorder: "#e4dcc8",
      success: "#5e6c00",
      warning: "#806100",
      info: "#1c699f",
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
