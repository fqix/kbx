// The side panel at the right of the main area: the AI chat, local
// development, the port forwards and the file transfers, one at a time,
// switched by its tabs. Resizable by its left edge (the width is remembered), or in place of
// the main area when maximized. What it shows stays mounted while hidden.
import { useRef, useState, type PointerEvent as ReactPointerEvent, type ReactNode } from "react";
import { ArrowRightLeftIcon, BotMessageSquareIcon, LoaderCircleIcon, Maximize2Icon, Minimize2Icon, MonitorCloudIcon, UploadIcon, XIcon } from "lucide-react";
import { useDeveloping } from "@/components/layout/Intercepts";
import { Button } from "@/components/ui/button";
import { Tip } from "@/components/ui/tooltip";
import { useT } from "@/i18n";
import { cn } from "@/utils";

export type PanelView = "chat" | "forwards" | "transfers" | "devnet";
export const PANEL_VIEWS: PanelView[] = ["chat", "devnet", "forwards", "transfers"];

const WIDTH_KEY = "theseus.panel.width";
const MIN_WIDTH = 340;
const MAIN_MIN_WIDTH = 360; // left for the main area while resizing

export function SidePanel(props: {
  open: boolean;
  view: PanelView;
  maximized: boolean;
  counts: Record<"forwards" | "transfers", number>;
  connected: boolean; // to a cluster's network
  busy: boolean; // a file transfer runs
  onView: (v: PanelView) => void;
  onToggleMaximized: () => void;
  onClose: () => void;
  children: ReactNode;
}) {
  const t = useT();
  const developing = useDeveloping(props.connected);
  const [width, setWidth] = useState(() => Number(localStorage.getItem(WIDTH_KEY)) || 480);
  const panel = useRef<HTMLElement>(null);
  const startResize = (e: ReactPointerEvent) => {
    e.preventDefault();
    const right = panel.current?.getBoundingClientRect().right ?? window.innerWidth;
    const main = panel.current?.previousElementSibling;
    const max = Math.max(right - (main?.getBoundingClientRect().left ?? 0) - MAIN_MIN_WIDTH, MIN_WIDTH);
    let last = width;
    const move = (ev: PointerEvent) => {
      last = Math.round(Math.min(Math.max(right - ev.clientX, MIN_WIDTH), max));
      setWidth(last);
    };
    const up = () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
      localStorage.setItem(WIDTH_KEY, String(last));
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
  };
  const tabs: { view: PanelView; label: string; icon: ReactNode; count?: number; dot?: boolean }[] = [
    { view: "chat", label: t("shell.panel.chat"), icon: <BotMessageSquareIcon /> },
    { view: "devnet", label: t("shell.panel.devnet"), icon: <MonitorCloudIcon />, dot: developing },
    { view: "forwards", label: t("shell.panel.forwards"), icon: <ArrowRightLeftIcon />, count: props.counts.forwards },
    { view: "transfers", label: t("shell.panel.transfers"), icon: props.busy ? <LoaderCircleIcon className="animate-spin" /> : <UploadIcon />, count: props.counts.transfers },
  ];
  return (
    <aside
      ref={panel}
      hidden={!props.open}
      className={cn(
        "relative min-w-0 flex-col border-l border-border/80 bg-card/40",
        props.open && "flex",
        props.maximized ? "flex-1" : "max-w-[70%] shrink-0",
      )}
      style={props.maximized ? undefined : { width }}
    >
      {!props.maximized && (
        <div className="absolute inset-y-0 -left-0.5 z-30 w-1.5 cursor-col-resize transition-colors hover:bg-primary/35" onPointerDown={startResize} />
      )}
      <div className="flex h-10 shrink-0 items-center gap-0.5 border-b border-border/75 px-1.5" role="tablist">
        {tabs.map((tab) => (
          <button
            key={tab.view}
            role="tab"
            aria-selected={props.view === tab.view}
            onClick={() => props.onView(tab.view)}
            className={cn(
              "flex h-7 min-w-0 items-center gap-1.5 rounded-lg px-2 text-xs transition-colors [&_svg]:size-3.5 [&_svg]:shrink-0",
              props.view === tab.view ? "bg-accent font-medium text-foreground" : "text-muted-foreground hover:bg-accent/60 hover:text-foreground",
            )}
          >
            {tab.icon}
            <span className="truncate">{tab.label}</span>
            {!!tab.count && <span className="rounded-full bg-muted px-1.5 text-[10px] tabular-nums">{tab.count}</span>}
            {tab.dot && <span className="size-1.5 shrink-0 rounded-full bg-success" />}
          </button>
        ))}
        <div className="flex-1" />
        <Tip label={t(props.maximized ? "shell.panel.restore" : "shell.panel.maximize")}>
          <Button variant="ghost" size="icon-sm" aria-label={t(props.maximized ? "shell.panel.restore" : "shell.panel.maximize")} onClick={props.onToggleMaximized}>
            {props.maximized ? <Minimize2Icon /> : <Maximize2Icon />}
          </Button>
        </Tip>
        <Tip label={t("common.close")}>
          <Button variant="ghost" size="icon-sm" aria-label={t("common.close")} onClick={props.onClose}>
            <XIcon />
          </Button>
        </Tip>
      </div>
      {props.children}
    </aside>
  );
}
