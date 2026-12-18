// Bottom status bar: where the selected connection points to, and the
// running port forwards.
import { DatabaseZapIcon } from "lucide-react";
import type { ConnectionView } from "@/api";
import { useT } from "@/i18n";
import { describeTarget } from "@/utils/connection";
import { PortForwards } from "./PortForwards";

export function StatusBar({ selected, connections }: { selected?: ConnectionView; connections: ConnectionView[] }) {
  const t = useT();
  return (
    <footer className="flex h-6 shrink-0 items-center gap-1.5 border-t bg-sidebar px-2 font-mono text-[11px] text-muted-foreground">
      <DatabaseZapIcon className="size-3" />
      <span className="truncate">{selected ? describeTarget(selected) : t("shell.statusBar.noConnection")}</span>
      <div className="flex-1" />
      <PortForwards connections={connections} />
    </footer>
  );
}
