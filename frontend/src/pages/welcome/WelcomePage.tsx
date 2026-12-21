// Welcome workspace dashboard shown when no tab is open.
import {
  ArrowRightIcon,
  BotIcon,
  FileDownIcon,
  LayersIcon,
  PlusIcon,
  ServerCogIcon,
  SettingsIcon,
} from "lucide-react";
import type { ConnectionView, MCPStatus } from "@/api";
import { ModeIcon, StatusDot } from "@/components/common";
import { Logo } from "@/components/common/Logo";
import { MCPClientSetup } from "@/components/common/MCPClientSetup";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader } from "@/components/ui/card";
import { useT } from "@/i18n";
import type { ConnStatus } from "@/types";
import { MODE_LABELS, type Mode } from "@/types";
import { cn } from "@/utils";
import { connLabel, maskedTarget } from "@/utils/connection";

function Stat(props: { icon: React.ReactNode; toneClass: string; label: string; value: number }) {
  return (
    <Card className="flex items-center gap-3.5 px-4 py-3.5 transition-colors hover:border-border">
      <span className={cn("flex size-9 shrink-0 items-center justify-center rounded-lg ring-1", props.toneClass)}>
        {props.icon}
      </span>
      <div className="min-w-0">
        <div className="truncate text-xs font-medium text-muted-foreground">{props.label}</div>
        <div className="mt-0.5 text-2xl leading-tight font-semibold tracking-tight tabular-nums">{props.value}</div>
      </div>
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
  const remoteHosts = new Set(conns.filter((c) => c.mode !== "direct").map((c) => c.ssh?.host)).size;
  return (
    <div className="relative min-h-full overflow-hidden">
      <div
        aria-hidden
        className="pointer-events-none absolute inset-x-0 top-0 h-64 bg-[radial-gradient(ellipse_65%_55%_at_50%_0%,color-mix(in_oklab,var(--primary)_11%,transparent),transparent)]"
      />
      <div className="relative mx-auto flex w-full max-w-[980px] flex-col gap-5 px-8 py-9">
        {/* Hero header */}
        <div className="flex flex-wrap items-center justify-between gap-4 pb-1">
          <div className="flex items-center gap-3.5">
            <span className="flex size-10 shrink-0 items-center justify-center rounded-xl bg-primary/12 text-primary shadow-2xs ring-1 ring-primary/25">
              <Logo className="size-5" />
            </span>
            <div>
              <h1 className="font-display text-xl font-semibold tracking-tight">{t("welcome.heroTitle")}</h1>
              <p className="text-xs text-muted-foreground">{t("welcome.heroSubtitle")}</p>
            </div>
          </div>
          <div className="flex items-center gap-2">
            <Button variant="outline" size="sm" onClick={props.onImport}>
              <FileDownIcon /> {t("shell.toolbar.importKubeconfig")}
            </Button>
            <Button size="sm" onClick={props.onNewConnection}>
              <PlusIcon /> {t("shell.toolbar.newConnection")}
            </Button>
          </div>
        </div>

        {/* Metrics */}
        <div className="grid grid-cols-1 gap-3.5 sm:grid-cols-3">
          <Stat
            icon={<LayersIcon className="size-4" />}
            toneClass="bg-primary/12 text-primary ring-primary/20"
            label={t("welcome.connections")}
            value={conns.length}
          />
          <Stat
            icon={<BotIcon className="size-4" />}
            toneClass="bg-success/12 text-success ring-success/20"
            label={t("welcome.exposed")}
            value={conns.filter((c) => c.exposed_to_mcp).length}
          />
          <Stat
            icon={<ServerCogIcon className="size-4" />}
            toneClass="bg-info/12 text-info ring-info/20"
            label={t("welcome.remoteHosts")}
            value={remoteHosts}
          />
        </div>

        {/* Recent connections & Shortcuts */}
        <div className="grid grid-cols-1 gap-4 lg:grid-cols-[1.65fr_1fr]">
          <Card className="overflow-hidden">
            <CardHeader>{t("welcome.quickStart")}</CardHeader>
            {conns.length === 0 ? (
              <CardContent className="py-8 text-center text-[13px] text-muted-foreground">
                {t("welcome.noConnections")}
              </CardContent>
            ) : (
              <ul className="divide-y divide-border/65">
                {conns.slice(0, 6).map((c) => (
                  <li
                    key={c.id}
                    className="group flex cursor-default items-center gap-3 px-4 py-2.5 transition-colors hover:bg-primary/[0.04] dark:hover:bg-white/[0.03]"
                    onClick={() => props.onOpen(c.id)}
                  >
                    <span className="flex size-8 shrink-0 items-center justify-center rounded-lg border border-border/75 bg-muted/45 text-muted-foreground transition-colors group-hover:border-primary/25 group-hover:bg-primary/10 group-hover:text-primary">
                      <ModeIcon mode={c.mode} className="size-4 text-current" />
                    </span>
                    <div className="min-w-0 flex-1">
                      <div className="flex items-center gap-2 text-[13px] font-medium">
                        <span className="truncate">{connLabel(c)}</span>
                        <StatusDot status={props.statuses[c.id]?.state} />
                        {c.env && <Badge variant="secondary" className="px-1.5 py-0 text-[10px]">{c.env}</Badge>}
                        {c.production && (
                          <Badge variant="destructive" className="px-1.5 py-0 text-[10px]">
                            {t("shell.sidebar.prod")}
                          </Badge>
                        )}
                      </div>
                      <div className="truncate text-xs text-muted-foreground">
                        {MODE_LABELS[c.mode as Mode] ?? c.mode} · <span className="font-mono text-[11px]">{maskedTarget(c)}</span>
                      </div>
                    </div>
                    {/* the click reaches the row; the button makes it work from the keyboard */}
                    <Button variant="ghost" size="icon-sm" aria-label={`${t("welcome.open")} ${connLabel(c)}`}>
                      <ArrowRightIcon className="text-muted-foreground/50 transition-transform group-hover:translate-x-0.5 group-hover:text-primary" />
                    </Button>
                  </li>
                ))}
              </ul>
            )}
          </Card>

          <Card className="flex flex-col">
            <CardHeader>{t("welcome.shortcuts")}</CardHeader>
            <CardContent className="flex flex-1 flex-col gap-1 p-2.5">
              <Button variant="ghost" size="sm" className="justify-start" onClick={props.onNewConnection}>
                <PlusIcon className="text-primary" /> {t("shell.toolbar.newConnection")}
              </Button>
              <Button variant="ghost" size="sm" className="justify-start" onClick={props.onImport}>
                <FileDownIcon className="text-muted-foreground" /> {t("shell.toolbar.importKubeconfig")}
              </Button>
              <Button variant="ghost" size="sm" className="justify-start" onClick={props.onMCP}>
                <BotIcon className="text-muted-foreground" /> {t("welcome.mcpPermissions")}
              </Button>
              <Button variant="ghost" size="sm" className="justify-start" onClick={props.onSettings}>
                <SettingsIcon className="text-muted-foreground" /> {t("common.settings")}
              </Button>
              <div className="mt-auto pt-2">
                <p className="rounded-lg border border-border/65 bg-muted/45 px-3 py-2 text-xs leading-relaxed text-muted-foreground">
                  {t("welcome.testHint")}
                </p>
              </div>
            </CardContent>
          </Card>
        </div>

        {/* AI Agent MCP setup */}
        <Card>
          <CardContent className="flex flex-col gap-2.5">
            <div className="flex items-center gap-2 text-[13px] font-semibold tracking-tight">
              <span className="flex size-6 items-center justify-center rounded-md bg-primary/12 text-primary">
                <BotIcon className="size-3.5" />
              </span>
              {t("welcome.aiTitle")}
            </div>
            <p className="text-[13px] leading-relaxed text-muted-foreground">{t("welcome.aiHint")}</p>
            {props.mcp && !props.mcp.installed && (
              <p className="text-xs text-warning">
                {t("welcome.notInstalled")}{" "}
                <Button variant="link" size="xs" className="h-auto p-0 text-xs" onClick={props.onSettings}>
                  {props.mcp.can_install ? t("welcome.installFromSettings") : t("welcome.seeSettings")}
                </Button>
              </p>
            )}
            {props.mcp && (
              <MCPClientSetup clients={props.mcp.clients ?? []}>
                <Button variant="link" size="xs" onClick={props.onMCP}>
                  {t("welcome.permissions")}
                </Button>
              </MCPClientSetup>
            )}
          </CardContent>
        </Card>

        <p className="text-center font-mono text-[11px] text-muted-foreground/75">Theseus {props.mcp?.app_version ?? ""}</p>
      </div>
    </div>
  );
}
