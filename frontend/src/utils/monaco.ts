// Monaco editor with YAML support (monaco-yaml): the editor, all its features
// and the YAML language are bundled, not every language monaco-editor ships.
import "monaco-editor/features/register.all";
import * as monaco from "monaco-editor/editor";
import "monaco-editor/languages/definitions/yaml/register";
import { configureMonacoYaml, type SchemasSettings } from "monaco-yaml";
import EditorWorker from "monaco-editor/editor/editor.worker?worker";
import YamlWorker from "monaco-yaml/yaml.worker?worker";

import { currentTheme, THEME_EVENT } from "@/styles/themes";

self.MonacoEnvironment = {
  getWorker: () => new EditorWorker(),
};

// monaco-yaml starts its worker with the options editor.createWebWorker took
// before 0.54 ({ moduleId, label, createData }); editor.main, monaco-editor's
// full entry, adapts them, but not the editor entry used here, so adapt them.
type LegacyWorkerOptions = { createData?: unknown } & Pick<Parameters<typeof monaco.editor.createWebWorker>[0], "host" | "keepIdleModels">;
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
// Semi-transparent colors (e.g. dark borders) composite over backdrop first.
function hex(css: string, backdrop?: string): string {
  const ctx = document.createElement("canvas").getContext("2d");
  if (!ctx) return "#000000";
  ctx.clearRect(0, 0, 1, 1);
  if (backdrop) {
    ctx.fillStyle = backdrop;
    ctx.fillRect(0, 0, 1, 1);
  }
  ctx.fillStyle = css;
  ctx.fillRect(0, 0, 1, 1);
  const [r, g, b] = ctx.getImageData(0, 0, 1, 1).data;
  return "#" + [r, g, b].map((n) => n.toString(16).padStart(2, "0")).join("");
}

function cssVar(name: string): string {
  return getComputedStyle(document.documentElement).getPropertyValue(name).trim();
}

/** Defines the "theseus" Monaco theme from the app theme's colors. */
function defineTheme() {
  const { dark, syntax } = currentTheme();
  const bg = hex(cssVar("--background"), dark ? "#10121a" : "#ffffff");
  const pop = hex(cssVar("--popover"), bg);
  const border = hex(cssVar("--border"), pop);
  monaco.editor.defineTheme("theseus", {
    base: dark ? "vs-dark" : "vs",
    inherit: true,
    rules: syntax
      ? [
          { token: "type", foreground: syntax.key },
          { token: "string.yaml", foreground: syntax.string },
          { token: "number", foreground: syntax.number },
          { token: "comment", foreground: syntax.comment },
        ]
      : [],
    colors: {
      "editor.background": bg,
      "editor.foreground": hex(cssVar("--foreground"), bg),
      "editorGutter.background": bg,
      "editorLineNumber.foreground": hex(cssVar("--muted-foreground"), bg),
      "editorLineNumber.activeForeground": hex(cssVar("--foreground"), bg),
      "editorWidget.background": pop,
      "editorWidget.border": border,
      "editorHoverWidget.background": pop,
      "editorHoverWidget.border": border,
      "editorSuggestWidget.background": pop,
      "editorSuggestWidget.border": border,
      focusBorder: "#00000000",
    },
  });
  monaco.editor.setTheme("theseus");
}

// applyTheme sets the variables before it fires the event
window.addEventListener(THEME_EVENT, defineTheme);
defineTheme();
// measure the editor font once it has loaded, or the cursor drifts
void document.fonts.ready.then(() => monaco.editor.remeasureFonts());

export { monaco };
