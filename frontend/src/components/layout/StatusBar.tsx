// Bottom status bar: where the selected connection points to.
import { DatabaseZapIcon } from "lucide-react";
import type { ConnectionView } from "@/api";
import { describeTarget } from "@/utils/connection";

export function StatusBar({ selected }: { selected?: ConnectionView }) {
  return (
    <footer className="flex h-6 shrink-0 items-center gap-1.5 border-t bg-sidebar px-2 font-mono text-[11px] text-muted-foreground">
      <DatabaseZapIcon className="size-3" />
      <span className="truncate">{selected ? describeTarget(selected) : "No connection selected"}</span>
    </footer>
  );
}
