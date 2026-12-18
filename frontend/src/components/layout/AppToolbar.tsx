// Top toolbar; on macOS it doubles as the title bar (DBX layout).
import { System } from "@wailsio/runtime";
import { BotIcon, ChevronDownIcon, FileDownIcon, BotMessageSquareIcon, MoonIcon, PlusIcon, SettingsIcon, SunIcon } from "lucide-react";
import type { MCPStatus } from "@/api";
import { UpdateButton } from "@/components/common/Updates";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Tip } from "@/components/ui/tooltip";
import { useT } from "@/i18n";
import { cn } from "@/utils";

// Only the macOS window hides its title bar (cmd/kbx/main.go); elsewhere the
// native title bar stays and the toolbar is an ordinary bar.
const isMac = System.IsMac();

const CHAT_SHORTCUT = isMac ? "⇧⌘L" : "Ctrl+Shift+L";

export function AppToolbar(props: {
  dark: boolean;
  onToggleTheme: () => void;
  onNewConnection: () => void;
  onImport: () => void;
  onMCP: () => void;
  onSettings: () => void;
  onRefresh: () => void;
  mcp?: MCPStatus;
  onUpdates: () => void;
  chatOpen: boolean;
  onToggleChat: () => void;
}) {
  const t = useT();
  return (
    <header className={cn("flex h-10 shrink-0 items-center gap-1 border-b bg-background px-2", isMac && "drag-region pl-[78px]")}>
      <Button variant="ghost" size="xs" onClick={props.onNewConnection}>
        <PlusIcon /> {t("shell.toolbar.newConnection")}
      </Button>
      <Button variant="ghost" size="xs" onClick={props.onImport}>
        <FileDownIcon /> {t("shell.toolbar.importKubeconfig")}
      </Button>
      <Button variant="ghost" size="xs" onClick={props.onMCP}>
        <BotIcon /> {t("shell.toolbar.mcp")}
      </Button>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button variant="ghost" size="xs">
            {t("shell.toolbar.more")} <ChevronDownIcon className="size-3" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start">
          <DropdownMenuItem onSelect={props.onRefresh}>{t("shell.toolbar.reloadConnections")}</DropdownMenuItem>
          <DropdownMenuItem onSelect={props.onSettings}>{t("shell.toolbar.settings")}</DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      <div className="flex-1" />
      <UpdateButton mcp={props.mcp} onClick={props.onUpdates} />
      <Tip label={t("chat.toggle", { shortcut: CHAT_SHORTCUT })}>
        <Button variant="ghost" size="icon-sm" aria-label={t("chat.title")} aria-pressed={props.chatOpen} className={cn(props.chatOpen && "bg-accent")} onClick={props.onToggleChat}>
          <BotMessageSquareIcon />
        </Button>
      </Tip>
      <Tip label={props.dark ? t("shell.toolbar.lightTheme") : t("shell.toolbar.darkTheme")}>
        <Button variant="ghost" size="icon-sm" onClick={props.onToggleTheme}>
          {props.dark ? <SunIcon /> : <MoonIcon />}
        </Button>
      </Tip>
      <Tip label={t("common.settings")}>
        <Button variant="ghost" size="icon-sm" onClick={props.onSettings}>
          <SettingsIcon />
        </Button>
      </Tip>
    </header>
  );
}
