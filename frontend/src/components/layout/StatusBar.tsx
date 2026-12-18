// Bottom workspace status bar: active connection target, safety mode pill,
// file transfers, running port forwards, and quick terminal dock toggle.
import { DatabaseZapIcon, LockIcon, SquareTerminalIcon } from "lucide-react";
import type { ConnectionView } from "@/api";
import { StatusDot } from "@/components/common";
import { TOGGLE_SHORTCUT } from "@/components/layout/TerminalPanel";
import { Tip } from "@/components/ui/tooltip";
import { useT } from "@/i18n";
import { cn } from "@/utils";
import { connLabel, describeTarget, isReadOnly } from "@/utils/connection";
import { PortForwards } from "./PortForwards";
import { Transfers } from "./Transfers";

export function StatusBar(props: {
  selected?: ConnectionView;
  status?: "ok" | "error" | "testing";
  connections: ConnectionView[];
  panelOpen: boolean;
  termCount: number;
  onTogglePanel: () => void;
}) {
  const t = useT();
  const { selected } = props;
  const readOnly = selected ? isReadOnly(selected) : false;
  return (
    <footer className="flex h-6.5 shrink-0 items-center gap-2 border-t border-border/75 bg-muted/35 px-3 text-[11px] text-muted-foreground select-none">
      <div className="flex min-w-0 items-center gap-1.5">
        {selected ? (
          <>
            <StatusDot status={props.status} />
            <DatabaseZapIcon className="size-3 shrink-0 text-primary/80" />
            <span className="shrink-0 font-medium text-foreground/85">{connLabel(selected)}</span>
            <span className="text-border">·</span>
            <span className="truncate font-mono text-[10.5px]">{describeTarget(selected)}</span>
            {selected.production ? (
              <span className="inline-flex shrink-0 items-center gap-0.5 rounded bg-destructive/14 px-1.5 py-px font-sans text-[10px] font-medium text-destructive">
                <LockIcon className="size-2.5" /> {t("shell.sidebar.prod")}
              </span>
            ) : (
              readOnly && (
                <span className="inline-flex shrink-0 items-center gap-0.5 rounded bg-muted px-1.5 py-px font-sans text-[10px] text-muted-foreground">
                  <LockIcon className="size-2.5" /> {t("common.readOnly")}
                </span>
              )
            )}
          </>
        ) : (
          <>
            <DatabaseZapIcon className="size-3 shrink-0 opacity-60" />
            <span className="truncate">{t("shell.statusBar.noConnection")}</span>
          </>
        )}
      </div>
      <div className="flex-1" />
      <Transfers connections={props.connections} />
      <PortForwards connections={props.connections} />
      <Tip label={t("shell.toolbar.terminal", { shortcut: TOGGLE_SHORTCUT })} side="top">
        <button
          type="button"
          aria-label={t("shell.toolbar.terminal", { shortcut: TOGGLE_SHORTCUT })}
          onClick={props.onTogglePanel}
          className={cn(
            "flex items-center gap-1 rounded px-1.5 py-0.5 font-sans text-[11px] transition-colors hover:bg-accent hover:text-foreground",
            props.panelOpen && "bg-primary/12 font-medium text-primary hover:bg-primary/18 hover:text-primary",
          )}
        >
          <SquareTerminalIcon className="size-3" />
          {props.termCount > 0 && <span className="tabular-nums">{props.termCount}</span>}
        </button>
      </Tip>
    </footer>
  );
}
