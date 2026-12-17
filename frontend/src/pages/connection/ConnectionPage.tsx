// Detail view of the selected connection: settings summary and connection test.
// M4 adds the resource browser here.
import { BotIcon, PencilIcon, PlugZapIcon, Trash2Icon } from "lucide-react";
import type { ConnectionView } from "@/api";
import { ModeIcon, Notice, ProgressSteps, StatusDot } from "@/components/common";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Card, CardContent, CardHeader } from "@/components/ui/card";
import { AUTH_LABELS, MODE_LABELS, type AuthType, type ConnStatus, type Mode } from "@/types";
import { describeTarget } from "@/utils/connection";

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
  onTest: () => void;
  onEdit: () => void;
  onDelete: () => void;
}) {
  const c = props.conn;
  const res = props.status?.result;
  const auth = c.cluster?.auth.type as AuthType | undefined;
  return (
    <div className="mx-auto flex w-full max-w-[960px] flex-col gap-5 px-8 py-8">
      <div className="flex items-center gap-3">
        <ModeIcon mode={c.mode} className="size-5" />
        <h1 className="text-xl font-semibold">{c.name}</h1>
        <StatusDot status={props.status?.state} />
        {c.production && <Badge variant="destructive">production</Badge>}
        {c.exposed_to_mcp && (
          <Badge variant="success">
            <BotIcon /> MCP
          </Badge>
        )}
        <div className="flex-1" />
        <Button variant="outline" size="sm" onClick={props.onTest} disabled={props.testing}>
          <PlugZapIcon /> Test Connection
        </Button>
        <Button variant="outline" size="sm" onClick={props.onEdit}>
          <PencilIcon /> Edit
        </Button>
        <Button variant="ghost" size="sm" className="text-destructive" onClick={props.onDelete}>
          <Trash2Icon />
        </Button>
      </div>

      {(props.testing || props.steps.length > 0 || res) && (
        <Card>
          <CardHeader>Connection test</CardHeader>
          <CardContent className="flex flex-col gap-3">
            <ProgressSteps steps={props.steps} running={props.testing} />
            {res?.ok && (
              <Notice kind="success">
                Connected: Kubernetes {res.version} ({res.platform}) in {res.seconds.toFixed(1)}s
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
        <CardHeader>Connection</CardHeader>
        <CardContent className="divide-y py-1">
          <Row label="Mode" value={MODE_LABELS[c.mode as Mode] ?? c.mode} />
          <Row label="Target" value={<span className="font-mono text-xs">{describeTarget(c)}</span>} />
          <Row label="Environment" value={c.env} />
          <Row label="Default namespace" value={c.default_namespace} />
          {c.mode !== "direct" && (
            <Row label="Cluster credentials" value={c.remote?.cred_source === "kbx" ? "kept by kbx" : `remote kubeconfig ${c.remote?.kubeconfig_path || "(default)"}`} />
          )}
          {auth && <Row label="Authentication" value={AUTH_LABELS[auth] ?? auth} />}
          {c.cluster?.auth.exec && <Row label="Exec command" value={<span className="font-mono text-xs">{[c.cluster.auth.exec.command, ...(c.cluster.auth.exec.args ?? [])].join(" ")}</span>} />}
          {c.cluster?.insecure_skip_tls && <Row label="TLS" value={<span className="text-warning">verification disabled</span>} />}
          {c.cluster?.proxy_url && <Row label="Proxy" value={c.cluster.proxy_url} />}
          <Row label="kbx-mcp credentials" value={c.mcp_auth ? `separate (${AUTH_LABELS[c.mcp_auth.type as AuthType]})` : undefined} />
          <Row label="Note" value={c.note} />
        </CardContent>
      </Card>

      <Notice kind="info">Resource browsing (namespaces, workloads, YAML, logs) arrives in the next milestone.</Notice>
    </div>
  );
}
