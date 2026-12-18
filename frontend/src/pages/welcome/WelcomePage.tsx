// Welcome dashboard shown when no connection is selected (DBX welcome screen layout).
import { BotIcon, CopyIcon, FileDownIcon, LayersIcon, PlugIcon, PlusIcon, ServerCogIcon, SettingsIcon } from "lucide-react";
import { Clipboard } from "@wailsio/runtime";
import type { ConnectionView, MCPStatus } from "@/api";
import { ModeIcon, StatusDot } from "@/components/common";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader } from "@/components/ui/card";
import { Tip } from "@/components/ui/tooltip";
import { useT } from "@/i18n";
import type { ConnStatus } from "@/types";
import { MODE_LABELS, type Mode } from "@/types";
import { maskedTarget } from "@/utils/connection";

function Stat(props: { icon: React.ReactNode; label: string; value: number }) {
  return (
    <Card className="px-4 py-3">
      <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
        {props.icon}
        {props.label}
      </div>
      <div className="mt-1 text-2xl font-semibold">{props.value}</div>
    </Card>
  );
}

export function WelcomePage(props: {
  connections: ConnectionView[];
  statuses: Record<string, ConnStatus>;
  mcp?: MCPStatus;
  onOpen: (id: string) => void;
  onNewConnection: () => void;
  onImport: () => void;
  onMCP: () => void;
  onSettings: () => void;
}) {
  const t = useT();
  const conns = props.connections;
  const remoteHosts = new Set(conns.filter((c) => c.mode !== "direct").map((c) => c.ssh?.host ?? c.tsh?.node)).size;
  return (
    <div className="mx-auto flex w-full max-w-[960px] flex-col gap-5 px-8 py-10">
      <div className="grid grid-cols-3 gap-4">
        <Stat icon={<LayersIcon className="size-3.5" />} label={t("welcome.connections")} value={conns.length} />
        <Stat icon={<BotIcon className="size-3.5" />} label={t("welcome.exposed")} value={conns.filter((c) => c.exposed_to_mcp).length} />
        <Stat icon={<ServerCogIcon className="size-3.5" />} label={t("welcome.remoteHosts")} value={remoteHosts} />
      </div>

      <div className="grid grid-cols-[1.6fr_1fr] gap-4">
        <Card>
          <CardHeader>{t("welcome.quickStart")}</CardHeader>
          {conns.length === 0 ? (
            <CardContent className="text-muted-foreground">{t("welcome.noConnections")}</CardContent>
          ) : (
            <ul className="divide-y">
              {conns.slice(0, 6).map((c) => (
                <li key={c.id} className="flex cursor-default items-center gap-3 px-4 py-2.5 hover:bg-accent/50" onClick={() => props.onOpen(c.id)}>
                  <ModeIcon mode={c.mode} />
                  <span className="h-6 w-0.5 rounded bg-border" />
                  <div className="min-w-0 flex-1">
                    <div className="flex items-center gap-2 font-medium">
                      {c.name} <StatusDot status={props.statuses[c.id]?.state} />
                    </div>
                    <div className="truncate text-xs text-muted-foreground">
                      {MODE_LABELS[c.mode as Mode] ?? c.mode} · {maskedTarget(c)}
                    </div>
                  </div>
                  <Tip label={t("welcome.open")}>
                    <Button variant="ghost" size="icon-sm">
                      <PlugIcon />
                    </Button>
                  </Tip>
                </li>
              ))}
            </ul>
          )}
        </Card>

        <Card>
          <CardHeader>{t("welcome.shortcuts")}</CardHeader>
          <CardContent className="flex flex-col gap-1 p-2">
            <Button variant="ghost" className="justify-start" onClick={props.onNewConnection}>
              <PlusIcon /> {t("shell.toolbar.newConnection")}
            </Button>
            <Button variant="ghost" className="justify-start" onClick={props.onImport}>
              <FileDownIcon /> {t("shell.toolbar.importKubeconfig")}
            </Button>
            <Button variant="ghost" className="justify-start" onClick={props.onMCP}>
              <BotIcon /> {t("welcome.mcpPermissions")}
            </Button>
            <Button variant="ghost" className="justify-start" onClick={props.onSettings}>
              <SettingsIcon /> {t("common.settings")}
            </Button>
            <p className="mt-2 rounded-md bg-muted/60 px-3 py-2 text-xs text-muted-foreground">
              {t("welcome.testHint")}
            </p>
          </CardContent>
        </Card>
      </div>

      <Card>
        <CardContent className="flex flex-col gap-2">
          <div className="flex items-center gap-2 font-medium">
            <BotIcon className="size-4 text-muted-foreground" /> {t("welcome.aiTitle")}
          </div>
          <p className="text-sm text-muted-foreground">
            {t("welcome.aiHint")}
          </p>
          {props.mcp && !props.mcp.installed && (
            <p className="text-xs text-warning">
              {t("welcome.notInstalled")}{" "}
              <Button variant="link" size="xs" className="h-auto p-0 text-xs" onClick={props.onSettings}>
                {props.mcp.can_install ? t("welcome.installFromSettings") : t("welcome.seeSettings")}
              </Button>
            </p>
          )}
          {props.mcp && (
            <div className="flex items-center gap-2">
              <code className="selectable min-w-0 flex-1 truncate rounded-md bg-muted px-2 py-1 font-mono text-xs">{props.mcp.command}</code>
              <Tip label={t("common.copy")}>
                <Button variant="ghost" size="icon-sm" onClick={() => void Clipboard.SetText(props.mcp!.command)}>
                  <CopyIcon />
                </Button>
              </Tip>
              <Button variant="link" size="xs" onClick={props.onMCP}>
                {t("welcome.permissions")}
              </Button>
            </div>
          )}
        </CardContent>
      </Card>

      <p className="text-center text-xs text-muted-foreground">kbx {props.mcp?.app_version ?? ""}</p>
    </div>
  );
}
