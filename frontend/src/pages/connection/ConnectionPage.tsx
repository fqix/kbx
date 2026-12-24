// Detail view of the selected connection: settings summary and connection test.
import { BotIcon, PencilIcon, PlugIcon, PlugZapIcon, RefreshCwIcon, Trash2Icon, UnplugIcon } from "lucide-react";
import type { ConnectionView } from "@/api";
import { ModeIcon, Notice, ProgressSteps, RetryIn, StatusDot } from "@/components/common";
import { SavedForwardsCard } from "@/components/layout/PortForwards";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader } from "@/components/ui/card";
import { useT } from "@/i18n";
import { AUTH_LABELS, MODE_LABELS, type AuthType, type ConnStatus, type Mode } from "@/types";
import { connLabel, describeTarget, isReadOnly, withoutPassword } from "@/utils/connection";

function Row(props: { label: string; value?: React.ReactNode }) {
  if (props.value === undefined || props.value === "" || props.value === null) return null;
  return (
    <div className="grid grid-cols-[170px_1fr] gap-3 px-4 py-2.5 text-[13px] transition-colors hover:bg-muted/25">
      <span className="text-muted-foreground">{props.label}</span>
      <span className="selectable min-w-0 break-words">{props.value}</span>
    </div>
  );
}

export function ConnectionPage(props: {
  conn: ConnectionView;
  status?: ConnStatus;
  steps: string[];
  testing: boolean;
  connected: boolean;
  entered: boolean; // the sidebar shows its menu already
  onConnect: () => void;
  onDisconnect: () => void;
  onTest: () => void;
  onEdit: () => void;
  onDelete: () => void;
}) {
  const t = useT();
  const c = props.conn;
  const res = props.status?.result;
  const connecting = props.status?.state === "connecting";
  const auth = c.cluster?.auth.type as AuthType | undefined;
  return (
    <div className="mx-auto flex w-full max-w-[960px] flex-col gap-5 px-8 py-8">
      <div className="flex flex-wrap items-center gap-3">
        <span className="flex size-10 shrink-0 items-center justify-center rounded-xl bg-primary/12 text-primary ring-1 ring-primary/25">
          <ModeIcon mode={c.mode} className="size-5 text-current" />
        </span>
        <div className="min-w-0">
          <div className="flex flex-wrap items-center gap-2">
            <h1 className="truncate font-display text-xl font-semibold tracking-tight">{connLabel(c)}</h1>
            <StatusDot status={props.status?.state} />
            {c.production && <Badge variant="destructive">{t("connection.page.production")}</Badge>}
            {!c.production && isReadOnly(c) && <Badge variant="secondary">{t("common.readOnly")}</Badge>}
            {c.exposed_to_mcp && (
              <Badge variant="success">
                <BotIcon /> MCP
              </Badge>
            )}
          </div>
          <div className="truncate font-mono text-xs text-muted-foreground">{describeTarget(c)}</div>
        </div>
        <div className="flex-1" />
        <div className="flex items-center gap-1.5">
          {props.connected && props.status?.state === "error" && (
            <Button size="sm" onClick={props.onConnect}>
              <RefreshCwIcon /> {t("shell.sidebar.reconnect")}
            </Button>
          )}
          {props.connected ? (
            <Button variant="outline" size="sm" title={t("shell.sidebar.disconnectTip")} onClick={props.onDisconnect}>
              <UnplugIcon /> {t("shell.sidebar.disconnect")}
            </Button>
          ) : (
            <Button size="sm" onClick={props.onConnect}>
              <PlugIcon /> {t("shell.sidebar.connect")}
            </Button>
          )}
          <Button variant="outline" size="sm" onClick={props.onTest} disabled={props.testing}>
            <PlugZapIcon /> {t("connection.page.test")}
          </Button>
          <Button variant="outline" size="sm" onClick={props.onEdit}>
            <PencilIcon /> {t("common.edit")}
          </Button>
          <Button variant="ghost" size="icon-sm" className="text-destructive hover:bg-destructive/10 hover:text-destructive" aria-label={t("common.delete")} onClick={props.onDelete}>
            <Trash2Icon />
          </Button>
        </div>
      </div>

      {(connecting || props.testing || props.steps.length > 0 || res) && (
        <Card>
          <CardHeader>{t(props.testing || props.steps.length > 0 ? "connection.page.testTitle" : "connection.page.statusTitle")}</CardHeader>
          <CardContent className="flex flex-col gap-3">
            <ProgressSteps steps={props.steps} running={props.testing} />
            {connecting && (
              <div className="flex items-center gap-2 text-[13px] text-muted-foreground">
                <StatusDot status="connecting" /> {t("shell.app.connecting", { name: connLabel(c) })}
              </div>
            )}
            {res?.ok && (
              <Notice kind="success">
                {t("connection.page.connectedIn", { version: res.version, platform: res.platform, seconds: res.seconds.toFixed(1) })}
              </Notice>
            )}
            {res && !res.ok && (
              <Notice kind="error">
                <pre className="selectable font-mono text-xs whitespace-pre-wrap">{res.error}</pre>
                {props.connected && props.status?.retry && (
                  <p className="mt-1 text-xs">
                    <RetryIn at={props.status.retry.at} />
                  </p>
                )}
              </Notice>
            )}
          </CardContent>
        </Card>
      )}

      <Card className="overflow-hidden">
        <CardHeader>{t("connection.page.title")}</CardHeader>
        <CardContent className="divide-y divide-border/65 p-0">
          {c.alias && <Row label={t("connection.page.name")} value={c.name} />}
          <Row label={t("connection.page.mode")} value={MODE_LABELS[c.mode as Mode] ?? c.mode} />
          <Row label={t("connection.page.target")} value={<span className="font-mono text-xs">{describeTarget(c)}</span>} />
          <Row label={t("connection.page.environment")} value={c.env} />
          <Row label={t("connection.page.defaultNamespace")} value={c.default_namespace} />
          {auth && <Row label={t("connection.page.authentication")} value={AUTH_LABELS[auth] ?? auth} />}
          {c.cluster?.auth.exec && (
            <Row
              label={t("connection.page.execCommand")}
              value={<span className="rounded bg-muted/70 px-1.5 py-0.5 font-mono text-xs">{[c.cluster.auth.exec.command, ...(c.cluster.auth.exec.args ?? [])].join(" ")}</span>}
            />
          )}
          {c.cluster?.insecure_skip_tls && (
            <Row label={t("connection.page.tls")} value={<span className="text-warning">{t("connection.page.verificationDisabled")}</span>} />
          )}
          {c.cluster?.proxy_url && <Row label={t("connection.page.proxy")} value={withoutPassword(c.cluster.proxy_url)} />}
          {c.ssh?.proxy_command && (
            <Row label={t("connection.dialog.proxyCommand")} value={<span className="rounded bg-muted/70 px-1.5 py-0.5 font-mono text-xs">{c.ssh.proxy_command}</span>} />
          )}
          {c.connect_command && (
            <Row label={t("connection.dialog.connectCommand")} value={<span className="rounded bg-muted/70 px-1.5 py-0.5 font-mono text-xs">{c.connect_command}</span>} />
          )}
          {c.disconnect_command && (
            <Row label={t("connection.dialog.disconnectCommand")} value={<span className="rounded bg-muted/70 px-1.5 py-0.5 font-mono text-xs">{c.disconnect_command}</span>} />
          )}
          <Row label={t("connection.page.note")} value={c.note} />
        </CardContent>
      </Card>

      <SavedForwardsCard conn={c} />

      {!props.entered && <Notice kind="info">{t("connection.page.browseHint")}</Notice>}
    </div>
  );
}
