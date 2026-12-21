// The YAML editor itself, loaded on first use: see YamlEditor.tsx.
import { useEffect, useRef, useState } from "react";
import { Clipboard, System } from "@wailsio/runtime";
import { BrowseService } from "@/api";
import { ContextMenu, ContextMenuContent, ContextMenuItem, ContextMenuSeparator, ContextMenuShortcut, ContextMenuTrigger } from "@/components/ui/context-menu";
import { useT } from "@/i18n";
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

const isMac = System.IsMac();

// Monaco's default keybindings for the menu's items
const SHORTCUTS = isMac
  ? { cut: "⌘X", copy: "⌘C", paste: "⌘V", selectAll: "⌘A", find: "⌘F", replace: "⌥⌘F", toggleComment: "⌘/", foldAll: "⌘K ⌘0", unfoldAll: "⌘K ⌘J" }
  : {
      cut: "Ctrl+X",
      copy: "Ctrl+C",
      paste: "Ctrl+V",
      selectAll: "Ctrl+A",
      find: "Ctrl+F",
      replace: "Ctrl+H",
      toggleComment: "Ctrl+/",
      foldAll: "Ctrl+K Ctrl+0",
      unfoldAll: "Ctrl+K Ctrl+J",
    };
type MenuItemName = keyof typeof SHORTCUTS;

type Editor = monaco.editor.IStandaloneCodeEditor;

/** The editor's non-empty selections, in document order. */
function selected(ed: Editor): monaco.Selection[] {
  return (ed.getSelections() ?? []).filter((s) => !s.isEmpty()).sort(monaco.Range.compareRangesUsingStarts);
}

function selectedText(ed: Editor): string {
  const model = ed.getModel()!;
  return selected(ed)
    .map((s) => model.getValueInRange(s))
    .join(model.getEOL());
}

export default function MonacoYaml(props: YamlEditorProps) {
  const t = useT();
  const host = useRef<HTMLDivElement>(null);
  const editor = useRef<monaco.editor.IStandaloneCodeEditor | null>(null);
  const onChange = useRef(props.onChange);
  onChange.current = props.onChange;
  const [uri] = useState(() => `file:///theseus/${++nextModel}.yaml`);
  const [text, setText] = useState(props.value);
  const readOnly = !props.onChange;
  const [hasSelection, setHasSelection] = useState(false);
  // what the chosen menu item does, once the menu has closed and given focus back
  const pending = useRef<((ed: Editor) => void) | null>(null);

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
      // the app's own menu (below): Monaco's offers code navigation, not editing
      contextmenu: false,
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

  const item = (name: MenuItemName, run: (ed: Editor) => void, disabled = false) => (
    <ContextMenuItem disabled={disabled} onSelect={() => (pending.current = run)}>
      {t(`common.editorMenu.${name}`)}
      <ContextMenuShortcut>{SHORTCUTS[name]}</ContextMenuShortcut>
    </ContextMenuItem>
  );
  const action = (id: string) => (ed: Editor) => ed.trigger("contextmenu", id, null);

  return (
    <ContextMenu onOpenChange={(open) => open && editor.current && setHasSelection(selected(editor.current).length > 0)}>
      <ContextMenuTrigger asChild>
        <div
          ref={host}
          className={cn("relative min-h-0 overflow-hidden", props.className)}
          // the find widget's input keeps the native text menu
          onContextMenuCapture={(e) => {
            if (e.target instanceof Element && e.target.closest(".find-widget")) e.stopPropagation();
          }}
        />
      </ContextMenuTrigger>
      <ContextMenuContent
        onCloseAutoFocus={(e) => {
          const run = pending.current;
          pending.current = null;
          const ed = editor.current;
          if (!run || !ed) return;
          e.preventDefault();
          ed.focus();
          run(ed);
        }}
      >
        {/* a read-only editor offers nothing that changes its text */}
        {!readOnly &&
          item(
            "cut",
            (ed) => {
              const ranges = selected(ed);
              void Clipboard.SetText(selectedText(ed));
              ed.pushUndoStop();
              ed.executeEdits("contextmenu", ranges.map((range) => ({ range, text: "" })));
              ed.pushUndoStop();
            },
            !hasSelection,
          )}
        {item("copy", (ed) => void Clipboard.SetText(selectedText(ed)), !hasSelection)}
        {!readOnly &&
          item("paste", (ed) => {
            void Clipboard.Text().then((text) => {
              if (text) ed.trigger("contextmenu", "paste", { text });
            });
          })}
        {item("selectAll", (ed) => ed.setSelection(ed.getModel()!.getFullModelRange()))}
        <ContextMenuSeparator />
        {item("find", action("actions.find"))}
        {!readOnly && item("replace", action("editor.action.startFindReplaceAction"))}
        <ContextMenuSeparator />
        {!readOnly && item("toggleComment", action("editor.action.commentLine"))}
        {item("foldAll", action("editor.foldAll"))}
        {item("unfoldAll", action("editor.unfoldAll"))}
      </ContextMenuContent>
    </ContextMenu>
  );
}
