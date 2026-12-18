// Detail view of the selected connection: settings summary and connection test.
// M4 adds the resource browser here.
import { BotIcon, PencilIcon, PlugIcon, PlugZapIcon, Trash2Icon, UnplugIcon } from "lucide-react";
import type { ConnectionView } from "@/api";
import { ModeIcon, Notice, ProgressSteps, StatusDot } from "@/components/common";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader } from "@/components/ui/card";
import { useT } from "@/i18n";
import { AUTH_LABELS, MODE_LABELS, type AuthType, type ConnStatus, type Mode } from "@/types";
import { connLabel, describeTarget, withoutPassword } from "@/utils/connection";

function Row(props: { label: string; value?: React.ReactNode }) {
  if (props.value === undefined || props.value === "" || props.value === null) return null;
  return (
    <div className="grid grid-cols-[160px_1fr] gap-2 py-1.5 text-sm">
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
  onConnect: () => void;
  onDisconnect: () => void;
  onTest: () => void;
  onEdit: () => void;
  onDelete: () => void;
}) {
  const t = useT();
  const c = props.conn;
  const res = props.status?.result;
  const auth = c.cluster?.auth.type as AuthType | undefined;
  return (
    <div className="mx-auto flex w-full max-w-[960px] flex-col gap-5 px-8 py-8">
      <div className="flex items-center gap-3">
        <ModeIcon mode={c.mode} className="size-5" />
        <h1 className="text-xl font-semibold">{connLabel(c)}</h1>
        <StatusDot status={props.status?.state} />
        {c.production && <Badge variant="destructive">{t("connection.page.production")}</Badge>}
        {c.exposed_to_mcp && (
          <Badge variant="success">
            <BotIcon /> MCP
          </Badge>
        )}
        <div className="flex-1" />
        {props.connected ? (
          <Button variant="outline" size="sm" title={t("shell.sidebar.disconnectTip")} onClick={props.onDisconnect}>
            <UnplugIcon /> {t("shell.sidebar.disconnect")}
          </Button>
        ) : (
          <Button variant="outline" size="sm" onClick={props.onConnect}>
            <PlugIcon /> {t("shell.sidebar.connect")}
          </Button>
        )}
        <Button variant="outline" size="sm" onClick={props.onTest} disabled={props.testing}>
          <PlugZapIcon /> {t("connection.page.test")}
        </Button>
        <Button variant="outline" size="sm" onClick={props.onEdit}>
          <PencilIcon /> {t("common.edit")}
        </Button>
        <Button variant="ghost" size="sm" className="text-destructive" onClick={props.onDelete}>
          <Trash2Icon />
        </Button>
      </div>

      {(props.testing || props.steps.length > 0 || res) && (
        <Card>
          <CardHeader>{t("connection.page.testTitle")}</CardHeader>
          <CardContent className="flex flex-col gap-3">
            <ProgressSteps steps={props.steps} running={props.testing} />
            {res?.ok && (
              <Notice kind="success">
                {t("connection.page.connectedIn", { version: res.version, platform: res.platform, seconds: res.seconds.toFixed(1) })}
              </Notice>
            )}
            {res && !res.ok && (
              <Notice kind="error">
                <pre className="selectable font-mono text-xs whitespace-pre-wrap">{res.error}</pre>
              </Notice>
            )}
          </CardContent>
        </Card>
      )}

      <Card>
        <CardHeader>{t("connection.page.title")}</CardHeader>
        <CardContent className="divide-y py-1">
          {c.alias && <Row label={t("connection.page.name")} value={c.name} />}
          <Row label={t("connection.page.mode")} value={MODE_LABELS[c.mode as Mode] ?? c.mode} />
          <Row label={t("connection.page.target")} value={<span className="font-mono text-xs">{describeTarget(c)}</span>} />
          <Row label={t("connection.page.environment")} value={c.env} />
          <Row label={t("connection.page.defaultNamespace")} value={c.default_namespace} />
          {c.remote && (
            <Row
              label={t("connection.page.clusterCredentials")}
              value={c.remote?.cred_source === "kbx" ? t("connection.page.keptByKbx") : t("connection.page.remoteKubeconfig", { path: c.remote?.kubeconfig_path || t("connection.page.remoteKubeconfigDefault") })}
            />
          )}
          {auth && <Row label={t("connection.page.authentication")} value={AUTH_LABELS[auth] ?? auth} />}
          {c.cluster?.auth.exec && <Row label={t("connection.page.execCommand")} value={<span className="font-mono text-xs">{[c.cluster.auth.exec.command, ...(c.cluster.auth.exec.args ?? [])].join(" ")}</span>} />}
          {c.cluster?.insecure_skip_tls && <Row label={t("connection.page.tls")} value={<span className="text-warning">{t("connection.page.verificationDisabled")}</span>} />}
          {c.cluster?.proxy_url && <Row label={t("connection.page.proxy")} value={withoutPassword(c.cluster.proxy_url)} />}
          {c.ssh?.proxy_command && <Row label={t("connection.dialog.proxyCommand")} value={<span className="font-mono text-xs">{c.ssh.proxy_command}</span>} />}
          <Row label={t("connection.page.mcpCredentials")} value={c.mcp_auth ? t("connection.page.separate", { auth: AUTH_LABELS[c.mcp_auth.type as AuthType] }) : undefined} />
          <Row label={t("connection.page.note")} value={c.note} />
        </CardContent>
      </Card>

      <Notice kind="info">{t("connection.page.browseHint")}</Notice>
    </div>
  );
}
