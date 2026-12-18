// Monaco editor with YAML support (monaco-yaml): the editor and its features
// (edcore.main) and the YAML language are bundled, not every language
// monaco-editor ships. monaco-editor stays at 0.54, the version monaco-yaml 5.5
// is built against.
import "monaco-editor/esm/vs/editor/edcore.main.js";
import * as monaco from "monaco-editor/esm/vs/editor/editor.api.js";
import "monaco-editor/esm/vs/basic-languages/yaml/yaml.contribution.js";
import { configureMonacoYaml, type SchemasSettings } from "monaco-yaml";
import EditorWorker from "monaco-editor/esm/vs/editor/editor.worker.js?worker";
import YamlWorker from "monaco-yaml/yaml.worker?worker";

import { currentTheme, THEME_EVENT } from "@/styles/themes";

self.MonacoEnvironment = {
  getWorker: () => new EditorWorker(),
};

// monaco-yaml starts its worker with the options editor.createWebWorker took
// before 0.54 ({ moduleId, label, createData }); editor.main, monaco-editor's
// full entry, adapts them, but not the edcore.main used here, so adapt them.
type LegacyWorkerOptions = { createData?: unknown; host?: Record<string, unknown>; keepIdleModels?: boolean };
const editorForYaml = {
  ...monaco.editor,
  createWebWorker: (opts: LegacyWorkerOptions) => {
    const worker = new YamlWorker();
    worker.postMessage("ignore");
    worker.postMessage(opts.createData);
    return monaco.editor.createWebWorker({ worker, host: opts.host, keepIdleModels: opts.keepIdleModels });
  },
};

const yaml = configureMonacoYaml({ ...monaco, editor: editorForYaml } as unknown as typeof monaco, {
  enableSchemaRequest: false,
  completion: true,
  hover: true,
  validate: true,
  schemas: [],
});

// schemas by model URI, for editors that have one
const schemas = new Map<string, SchemasSettings>();

/** Sets (or, with null, removes) the JSON Schema of the model at uri. */
export function setYamlSchema(uri: string, schema: object | null) {
  if (schema) schemas.set(uri, { uri: uri.replace(/\.yaml$/, ".schema.json"), fileMatch: [uri], schema });
  else schemas.delete(uri);
  void yaml.update({ schemas: [...schemas.values()] });
}

// A CSS color (oklch, a variable's value…) as #rrggbb, which Monaco themes need.
function hex(css: string): string {
  const ctx = document.createElement("canvas").getContext("2d");
  if (!ctx) return "#000000";
  ctx.fillStyle = css;
  ctx.fillRect(0, 0, 1, 1);
  const [r, g, b] = ctx.getImageData(0, 0, 1, 1).data;
  return "#" + [r, g, b].map((n) => n.toString(16).padStart(2, "0")).join("");
}

function cssVar(name: string): string {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim();
}

/** Defines the "kbx" Monaco theme from the app theme's colors. */
function defineTheme() {
  const dark = currentTheme().dark;
  monaco.editor.defineTheme("kbx", {
    base: dark ? "vs-dark" : "vs",
    inherit: true,
    rules: [],
    colors: {
      "editor.background": hex(cssVar("--background")),
      "editor.foreground": hex(cssVar("--foreground")),
      "editorGutter.background": hex(cssVar("--background")),
      "editorLineNumber.foreground": hex(cssVar("--muted-foreground")),
      "editorWidget.background": hex(cssVar("--popover")),
      "editorWidget.border": hex(cssVar("--border")),
      "editorHoverWidget.background": hex(cssVar("--popover")),
      "editorHoverWidget.border": hex(cssVar("--border")),
      "editorSuggestWidget.background": hex(cssVar("--popover")),
      "editorSuggestWidget.border": hex(cssVar("--border")),
      focusBorder: "#00000000",
    },
  });
  monaco.editor.setTheme("kbx");
}

// applyTheme sets the variables before it fires the event
window.addEventListener(THEME_EVENT, defineTheme);
defineTheme();
// measure the editor font once it has loaded, or the cursor drifts
void document.fonts.ready.then(() => monaco.editor.remeasureFonts());

export { monaco };
