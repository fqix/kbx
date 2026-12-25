// Unified workspace top bar: hosts tabs, omni-command search trigger, and panel toggles.
// When the sidebar is collapsed on macOS, it also reserves space for the native traffic lights.
import type { ReactNode } from "react";
import { System } from "@wailsio/runtime";
import {
  ArrowRightLeftIcon,
  BotMessageSquareIcon,
  FileDownIcon,
  MonitorCloudIcon,
  MoonIcon,
  PanelLeftOpenIcon,
  PlusIcon,
  SearchIcon,
  SettingsIcon,
  SquareTerminalIcon,
  SunIcon,
} from "lucide-react";
import type { ConnectionView, Environment, MCPStatus } from "@/api";
import { UpdateButton } from "@/components/common/Updates";
import { AppTabBar } from "@/components/layout/AppTabBar";
import { useDeveloping } from "@/components/layout/Intercepts";
import { TOGGLE_SHORTCUT } from "@/components/layout/TerminalPanel";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Tip } from "@/components/ui/tooltip";
import { useT } from "@/i18n";
import type { PanelView } from "@/components/layout/SidePanel";
import type { Tab } from "@/types";
import { cn } from "@/utils";

const isMac = System.IsMac();

const CHAT_SHORTCUT = isMac ? "⇧⌘L" : "Ctrl+Shift+L";
const PALETTE_SHORTCUT = isMac ? "⌘K" : "Ctrl+K";

export function AppToolbar(props: {
  sidebarOpen: boolean;
  onShowSidebar: () => void;
  tabs: Tab[];
  home?: string; // the entered cluster, whose tabs these are
  activeTabId: string | null;
  connections: ConnectionView[];
  environments: Environment[];
  onActivateTab: (id: string) => void;
  onCloseTabs: (ids: string[], anchor?: string) => void;
  onOpenPalette: () => void;
  panelOpen: boolean;
  panelView: PanelView;
  termOpen: boolean;
  termCount: number;
  onToggleTerminal: () => void;
  activity: number; // running port forwards and file transfers
  networkOn: boolean; // connected to a cluster's network
  onTogglePanel: (v: PanelView) => void;
  dark: boolean;
  onToggleTheme: () => void;
  onNewConnection: () => void;
  onImport: () => void;
  onSettings: () => void;
  mcp?: MCPStatus;
  onUpdates: () => void;
}) {
  const t = useT();
  const developing = useDeveloping(props.networkOn);
  // a switch for one tab of the side panel: pressed while the panel shows it
  const panelButton = (v: PanelView, label: string, icon: ReactNode, dot: boolean) => {
    const on = props.panelOpen && props.panelView === v;
    return (
      <Tip label={label}>
        <Button
          variant="ghost"
          size="icon-sm"
          aria-pressed={on}
          aria-label={label}
          className={cn("relative", on && "bg-primary/12 text-primary hover:bg-primary/18 hover:text-primary")}
          onClick={() => props.onTogglePanel(v)}
        >
          {icon}
          {!on && dot && <span className="absolute top-1 right-1 size-1.5 rounded-full bg-primary" />}
        </Button>
      </Tip>
    );
  };
  return (
    <header
      className={cn(
        "drag-region flex shrink-0 items-center gap-1.5 border-b border-border/75 bg-background/85 px-2.5 backdrop-blur-md",
        !props.sidebarOpen && isMac ? "h-[46px] pt-0.5 pl-[92px]" : "h-10",
      )}
    >
      {!props.sidebarOpen && (
        <div className="flex shrink-0 items-center gap-0.5">
          <Tip label={t("shell.toolbar.showSidebar")}>
            <Button variant="ghost" size="icon-sm" onClick={props.onShowSidebar} aria-label={t("shell.toolbar.showSidebar")}>
              <PanelLeftOpenIcon />
            </Button>
          </Tip>
          <DropdownMenu>
            <DropdownMenuTrigger asChild>
              <Button variant="ghost" size="icon-sm" aria-label={t("shell.toolbar.newConnection")}>
                <PlusIcon />
              </Button>
            </DropdownMenuTrigger>
            <DropdownMenuContent align="start">
              <DropdownMenuItem onSelect={props.onNewConnection}>
                <PlusIcon /> {t("shell.toolbar.newConnection")}
              </DropdownMenuItem>
              <DropdownMenuItem onSelect={props.onImport}>
                <FileDownIcon /> {t("shell.toolbar.importKubeconfig")}
              </DropdownMenuItem>
            </DropdownMenuContent>
          </DropdownMenu>
          <span className="mx-1 h-4 w-px bg-border/80" />
        </div>
      )}

      <AppTabBar
        tabs={props.tabs}
        home={props.home}
        activeId={props.activeTabId}
        connections={props.connections}
        environments={props.environments}
        onActivate={props.onActivateTab}
        onClose={props.onCloseTabs}
      />

      <div className="flex shrink-0 items-center gap-1">
        <button
          type="button"
          onClick={props.onOpenPalette}
          className="flex h-7 items-center gap-2 rounded-lg border border-border/80 bg-muted/45 px-2.5 text-xs text-muted-foreground transition-colors hover:border-border hover:bg-accent/70 hover:text-foreground"
        >
          <SearchIcon className="size-3.5 shrink-0" />
          <span className="hidden max-w-[140px] truncate lg:inline">{t("shell.toolbar.commandPalette")}</span>
          <kbd className="theseus-kbd">{PALETTE_SHORTCUT}</kbd>
        </button>

        <UpdateButton mcp={props.mcp} onClick={props.onUpdates} />

        {panelButton("chat", t("chat.toggle", { shortcut: CHAT_SHORTCUT }), <BotMessageSquareIcon />, false)}
        {panelButton("devnet", t("shell.toolbar.devnet"), <MonitorCloudIcon />, developing)}
        <Tip label={t("shell.toolbar.terminal", { shortcut: TOGGLE_SHORTCUT })}>
          <Button
            variant="ghost"
            size="icon-sm"
            aria-pressed={props.termOpen}
            aria-label={t("shell.toolbar.terminal", { shortcut: TOGGLE_SHORTCUT })}
            className={cn("relative", props.termOpen && "bg-primary/12 text-primary hover:bg-primary/18 hover:text-primary")}
            onClick={props.onToggleTerminal}
          >
            <SquareTerminalIcon />
            {!props.termOpen && props.termCount > 0 && <span className="absolute top-1 right-1 size-1.5 rounded-full bg-primary" />}
          </Button>
        </Tip>
        {panelButton("forwards", t("shell.toolbar.activity"), <ArrowRightLeftIcon />, props.activity > 0)}

        {!props.sidebarOpen && (
          <>
            <Tip label={props.dark ? t("shell.toolbar.lightTheme") : t("shell.toolbar.darkTheme")}>
              <Button variant="ghost" size="icon-sm" aria-label={props.dark ? t("shell.toolbar.lightTheme") : t("shell.toolbar.darkTheme")} onClick={props.onToggleTheme}>
                {props.dark ? <SunIcon /> : <MoonIcon />}
              </Button>
            </Tip>
            <Tip label={t("common.settings")}>
              <Button variant="ghost" size="icon-sm" aria-label={t("common.settings")} onClick={props.onSettings}>
                <SettingsIcon />
              </Button>
            </Tip>
          </>
        )}
      </div>
    </header>
  );
}
