// A YAML editor (Monaco with monaco-yaml): highlighting everywhere and, given
// a connection, completion, hover and validation against the cluster's
// OpenAPI schema for the apiVersion and kind each document names. Monaco is
// large, so it loads the first time an editor is shown.
import { lazy, Suspense } from "react";
import { cn } from "@/utils";

export type YamlEditorProps = {
  value: string;
  /** Without it the editor is read-only. */
  onChange?: (value: string) => void;
  /** The connection whose OpenAPI schema checks the manifest; none: only YAML syntax. */
  connId?: string;
  placeholder?: string;
  className?: string;
};

/** The class of the element that holds an editor's hovers and suggestions, outside any dialog. */
export const OVERFLOW_CLASS = "theseus-monaco-overflow";

const MonacoYaml = lazy(() => import("./MonacoYaml"));

export function YamlEditor(props: YamlEditorProps) {
  return (
    <Suspense fallback={<div className={cn("min-h-0", props.className)} />}>
      <MonacoYaml {...props} />
    </Suspense>
  );
}
