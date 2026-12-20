// The YAML editor itself, loaded on first use: see YamlEditor.tsx.
import { useEffect, useRef, useState } from "react";
import { BrowseService } from "@/api";
import { monaco, setYamlSchema } from "@/utils/monaco";
import { cn } from "@/utils";
import { OVERFLOW_CLASS, type YamlEditorProps } from "./YamlEditor";

type TypeRef = { apiVersion: string; kind: string };

/** The types the documents of a manifest name, in a stable order. */
function manifestTypes(text: string): TypeRef[] {
  const found = new Map<string, TypeRef>();
  for (const doc of text.split(/^---.*$/m)) {
    const apiVersion = /^apiVersion:[ \t]*["']?([^\s"'#]+)/m.exec(doc)?.[1];
    const kind = /^kind:[ \t]*["']?([^\s"'#]+)/m.exec(doc)?.[1];
    if (apiVersion && kind) found.set(`${apiVersion} ${kind}`, { apiVersion, kind });
  }
  return [...found.entries()].sort(([a], [b]) => a.localeCompare(b)).map(([, t]) => t);
}

// schemas by connection and types, shared by the editors
const schemaCache = new Map<string, Promise<object | null>>();

function loadSchema(connId: string, types: TypeRef[]): Promise<object | null> {
  const key = connId + "|" + types.map((t) => `${t.apiVersion} ${t.kind}`).join(",");
  let p = schemaCache.get(key);
  if (!p) {
    p = BrowseService.ManifestSchema(connId, types)
      .then((json) => JSON.parse(json) as object)
      .catch(() => {
        schemaCache.delete(key); // try again next time; meanwhile edit without one
        return null;
      });
    schemaCache.set(key, p);
  }
  return p;
}

let nextModel = 0;

export default function MonacoYaml(props: YamlEditorProps) {
  const host = useRef<HTMLDivElement>(null);
  const editor = useRef<monaco.editor.IStandaloneCodeEditor | null>(null);
  const onChange = useRef(props.onChange);
  onChange.current = props.onChange;
  const [uri] = useState(() => `file:///theseus/${++nextModel}.yaml`);
  const [text, setText] = useState(props.value);
  const readOnly = !props.onChange;

  useEffect(() => {
    const model = monaco.editor.createModel(props.value, "yaml", monaco.Uri.parse(uri));
    // hovers and suggestions go on top of the page, so drawers and dialogs don't clip them
    const overflow = document.createElement("div");
    overflow.className = `monaco-editor ${OVERFLOW_CLASS}`;
    overflow.style.cssText = "position: relative; z-index: 60; pointer-events: auto";
    document.body.appendChild(overflow);
    const ed = monaco.editor.create(host.current!, {
      model,
      readOnly,
      domReadOnly: readOnly,
      placeholder: props.placeholder,
      automaticLayout: true,
      fixedOverflowWidgets: true,
      overflowWidgetsDomNode: overflow,
      wordBasedSuggestions: "off",
      minimap: { enabled: false },
      scrollBeyondLastLine: false,
      fontFamily: getComputedStyle(document.documentElement).getPropertyValue("--font-mono"),
      fontSize: 12,
      lineHeight: 19,
      fontLigatures: false,
      tabSize: 2,
      insertSpaces: true,
      renderLineHighlight: readOnly ? "none" : "line",
      lineNumbersMinChars: 3,
      folding: true,
      quickSuggestions: { other: true, comments: false, strings: true },
      hover: { delay: 400 },
      padding: { top: 8, bottom: 8 },
      scrollbar: { verticalScrollbarSize: 10, horizontalScrollbarSize: 10, alwaysConsumeMouseWheel: false },
    });
    editor.current = ed;
    const sub = model.onDidChangeContent(() => {
      const v = model.getValue();
      setText(v);
      onChange.current?.(v);
    });
    return () => {
      sub.dispose();
      ed.dispose();
      model.dispose();
      overflow.remove();
      setYamlSchema(uri, null);
    };
  }, []); // eslint-disable-line react-hooks/exhaustive-deps

  // a new value from outside (a reload, a template)
  useEffect(() => {
    const ed = editor.current;
    const model = ed?.getModel();
    if (ed && model && model.getValue() !== props.value) {
      // keep the scroll position and cursor: a watched object reloads often
      const view = ed.saveViewState();
      model.setValue(props.value);
      if (view) ed.restoreViewState(view);
      setText(props.value);
    }
  }, [props.value]);

  // the schema for the types the manifest names, once typing pauses
  const typesKey = props.connId ? JSON.stringify(manifestTypes(text)) : "";
  useEffect(() => {
    if (!props.connId) {
      setYamlSchema(uri, null);
      return;
    }
    const types = JSON.parse(typesKey) as TypeRef[];
    let live = true;
    const t = setTimeout(() => {
      void loadSchema(props.connId!, types).then((schema) => {
        if (live) setYamlSchema(uri, types.length ? schema : null);
      });
    }, 400);
    return () => {
      live = false;
      clearTimeout(t);
    };
  }, [props.connId, typesKey, uri]);

  return <div ref={host} className={cn("relative min-h-0 overflow-hidden", props.className)} />;
}
