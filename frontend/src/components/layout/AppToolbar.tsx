// Top toolbar; on macOS it doubles as the title bar (DBX layout).
import { System } from "@wailsio/runtime";
import { BotIcon, ChevronDownIcon, FileDownIcon, MoonIcon, PlusIcon, SettingsIcon, SunIcon } from "lucide-react";
import { UpdateBadge } from "@/components/common/Updates";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuContent, DropdownMenuItem, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Tip } from "@/components/ui/tooltip";
import { cn } from "@/utils";

// Only the macOS window hides its title bar (cmd/kbx/main.go); elsewhere the
// native title bar stays and the toolbar is an ordinary bar.
const isMac = System.IsMac();

export function AppToolbar(props: {
  dark: boolean;
  onToggleTheme: () => void;
  onNewConnection: () => void;
  onImport: () => void;
  onMCP: () => void;
  onSettings: () => void;
  onRefresh: () => void;
}) {
  return (
    <header className={cn("flex h-10 shrink-0 items-center gap-1 border-b bg-background px-2", isMac && "drag-region pl-[78px]")}>
      <Button variant="ghost" size="xs" onClick={props.onNewConnection}>
        <PlusIcon /> New Connection
      </Button>
      <Button variant="ghost" size="xs" onClick={props.onImport}>
        <FileDownIcon /> Import kubeconfig
      </Button>
      <Button variant="ghost" size="xs" onClick={props.onMCP}>
        <BotIcon /> MCP
      </Button>
      <DropdownMenu>
        <DropdownMenuTrigger asChild>
          <Button variant="ghost" size="xs">
            More <ChevronDownIcon className="size-3" />
          </Button>
        </DropdownMenuTrigger>
        <DropdownMenuContent align="start">
          <DropdownMenuItem onSelect={props.onRefresh}>Reload connections</DropdownMenuItem>
          <DropdownMenuItem onSelect={props.onSettings}>Settings…</DropdownMenuItem>
        </DropdownMenuContent>
      </DropdownMenu>
      <div className="flex-1" />
      <UpdateBadge onClick={props.onSettings} />
      <Tip label={props.dark ? "Light theme" : "Dark theme"}>
        <Button variant="ghost" size="icon-sm" onClick={props.onToggleTheme}>
          {props.dark ? <SunIcon /> : <MoonIcon />}
        </Button>
      </Tip>
      <Tip label="Settings">
        <Button variant="ghost" size="icon-sm" onClick={props.onSettings}>
          <SettingsIcon />
        </Button>
      </Tip>
    </header>
  );
}
