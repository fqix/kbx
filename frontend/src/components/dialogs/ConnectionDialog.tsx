// Create / edit a connection: Basic, Access, Cluster and MCP tabs, or the same
// settings as YAML or JSON text, with a draft connection test in the footer
// (DBX connection dialog layout).
import { useRef, useState } from "react";
import { LoaderCircleIcon, PlugZapIcon } from "lucide-react";
import {
  ConnectionService,
  RemoteService,
  errorMessage,
  type AuthConfig,
  type ClusterAccess,
  type Connection,
  type ConnectionView,
  type ContextInfo,
  type TestResult,
} from "@/api";
import { Field, Notice, ProgressSteps, SuggestInput } from "@/components/common";
import { YamlEditor } from "@/components/common/YamlEditor";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsContent, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { Textarea } from "@/components/ui/textarea";
import { useLoad, useProgressOp } from "@/hooks";
import { useT } from "@/i18n";
import { AUTH_LABELS, MODES, MODE_LABELS, type AuthType, type Mode } from "@/types";
import { base64ToText, cn, joinList, splitArgs, splitList, textToBase64 } from "@/utils";
import { connLabel } from "@/utils/connection";

interface Secrets {
  token: string;
  clientKey: string;
  mcpToken: string;
  mcpClientKey: string;
}

type View = "form" | "yaml" | "json";

const emptyCluster = (): ClusterAccess => ({ server: "", auth: { type: "token" } });

// Fills in the sub-objects a mode needs so the form can bind to them.
function normalize(c: Connection): Connection {
  const n: Connection = { ...c };
  if (n.mode === "ssh-remote") n.ssh = n.ssh ?? { host: "" };
  if (n.mode === "tsh-remote") n.tsh = n.tsh ?? { node: "" };
  if (n.mode !== "direct") n.remote = n.remote ?? { cred_source: "remote_kubeconfig" };
  if (n.mode === "direct" || n.remote?.cred_source === "kbx") n.cluster = n.cluster ?? emptyCluster();
  return n;
}

export function ConnectionDialog(props: { initial?: ConnectionView; env?: string; envs: string[]; onClose: () => void; onSaved: (id: string) => void }) {
  const t = useT();
  const editing = !!props.initial;
  const view = props.initial;
  const [conn, setConn] = useState<Connection>(() => normalize(props.initial ?? { id: "", name: "", env: props.env, mode: "direct", cluster: emptyCluster() }));
  const [secrets, setSecrets] = useState<Secrets>({ token: "", clientKey: "", mcpToken: "", mcpClientKey: "" });
  const [tab, setTab] = useState("basic");
  const [shown, setShown] = useState<View>("form");
  const [source, setSource] = useState(""); // the text, while shown as YAML or JSON
  const latest = useRef(""); // the same, for a click that comes before the last edit is rendered
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const [contexts, setContexts] = useState<ContextInfo[]>([]);
  const [tshNodes, setTshNodes] = useState<string[]>([]);
  const [testResult, setTestResult] = useState<TestResult | null>(null);
  const ctxOp = useProgressOp();
  const testOp = useProgressOp();
  const sshHosts = useLoad(() => RemoteService.SSHHosts());

  const set = (patch: Partial<Connection>) => setConn((c) => normalize({ ...c, ...patch }));
  const setCluster = (patch: Partial<ClusterAccess>) => setConn((c) => ({ ...c, cluster: { ...(c.cluster ?? emptyCluster()), ...patch } }));
  const setAuth = (patch: Partial<AuthConfig>) =>
    setConn((c) => {
      const cl = c.cluster ?? emptyCluster();
      return { ...c, cluster: { ...cl, auth: { ...cl.auth, ...patch } } };
    });
  const setMCPAuth = (patch: Partial<AuthConfig> | null) =>
    setConn((c) => ({ ...c, mcp_auth: patch === null ? null : { ...(c.mcp_auth ?? { type: "token" }), ...patch } }));

  const mode = conn.mode as Mode;
  const usesCluster = mode === "direct" || conn.remote?.cred_source === "kbx";
  const cluster = conn.cluster ?? emptyCluster();
  const edit = (text: string) => {
    latest.current = text;
    setSource(text);
  };

  // What the form or the text says now. Secrets missing from the text keep what was typed before.
  const current = async (): Promise<{ conn: Connection; secrets: Secrets }> => {
    if (shown === "form") return { conn, secrets };
    const p = await ConnectionService.ParseSource(latest.current, props.initial ?? { id: "", name: "", mode: "direct" });
    return {
      conn: normalize(p.connection),
      secrets: {
        token: p.token || secrets.token,
        clientKey: p.client_key || secrets.clientKey,
        mcpToken: p.mcp_token || secrets.mcpToken,
        mcpClientKey: p.mcp_client_key || secrets.mcpClientKey,
      },
    };
  };
  const input = async () => {
    const { conn: connection, secrets: s } = await current();
    return { connection, token: s.token, client_key: s.clientKey, mcp_token: s.mcpToken, mcp_client_key: s.mcpClientKey };
  };

  const show = async (next: View) => {
    setError("");
    try {
      const c = await current();
      if (next !== "form") edit(await ConnectionService.FormatSource(c.conn, next));
      setConn(c.conn);
      setSecrets(c.secrets);
      setShown(next);
    } catch (e) {
      setError(errorMessage(e)); // stay on the text until it can be read
    }
  };

  const keepHint = (stored: boolean | undefined) => (stored ? t("connection.dialog.keepStored") : undefined);

  const loadContexts = async () => {
    setError("");
    try {
      setContexts((await ctxOp.run("contexts", (op) => RemoteService.RemoteContexts(op, conn, conn.remote?.kubeconfig_path ?? ""))) ?? []);
    } catch (e) {
      setError(errorMessage(e));
    }
  };

  const loadTshNodes = async () => {
    setError("");
    try {
      setTshNodes(((await RemoteService.TshNodes(conn.tsh?.proxy ?? "", conn.tsh?.cluster ?? "")) ?? []).map((n) => n.hostname));
    } catch (e) {
      setError(errorMessage(e));
    }
  };

  const test = async () => {
    setTestResult(null);
    try {
      const draft = await input();
      setTestResult(await testOp.run("draft", async (op) => ConnectionService.TestDraft(op, draft)));
    } catch (e) {
      setTestResult({ ok: false, error: errorMessage(e), seconds: 0 });
    }
  };

  const save = async () => {
    setSaving(true);
    setError("");
    try {
      props.onSaved(await ConnectionService.Save(await input()));
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Dialog open onOpenChange={(o) => !o && props.onClose()}>
      <DialogContent className="h-[540px] sm:max-w-[640px]" onInteractOutside={(e) => e.preventDefault()}>
        <DialogHeader>
          <DialogTitle>{editing ? t("connection.dialog.editTitle", { name: connLabel(view!) }) : t("connection.dialog.newTitle")}</DialogTitle>
        </DialogHeader>

        <Tabs value={tab} onValueChange={setTab} className="min-h-0 flex-1">
          <div className="flex items-center justify-between gap-3">
            {shown === "form" ? (
              <TabsList>
                <TabsTrigger value="basic">{t("connection.dialog.tabBasic")}</TabsTrigger>
                <TabsTrigger value="access">{t("connection.dialog.tabAccess")}</TabsTrigger>
                {usesCluster && <TabsTrigger value="cluster">{t("connection.dialog.tabCluster")}</TabsTrigger>}
                {usesCluster && <TabsTrigger value="mcp">{t("connection.dialog.tabMCP")}</TabsTrigger>}
              </TabsList>
            ) : (
              <span className="text-xs text-muted-foreground">{t("connection.dialog.sourceHint")}</span>
            )}
            <Tabs value={shown} onValueChange={(v) => void show(v as View)}>
              <TabsList>
                <TabsTrigger value="form">{t("connection.dialog.viewForm")}</TabsTrigger>
                <TabsTrigger value="yaml">YAML</TabsTrigger>
                <TabsTrigger value="json">JSON</TabsTrigger>
              </TabsList>
            </Tabs>
          </div>

          {shown !== "form" && <YamlEditor className="flex-1 rounded-md border" value={source} onChange={edit} />}

          <div className={cn("min-h-0 flex-1 overflow-y-auto pr-1", shown !== "form" && "hidden")}>
            <TabsContent value="basic" className="flex flex-col gap-4">
              {conn.synced && (
                <Notice kind="info">{t("connection.dialog.synced", { context: conn.synced.context, path: conn.synced.path })}</Notice>
              )}
              <div className="grid grid-cols-2 gap-4">
                <Field label={t("connection.dialog.name")}>
                  <Input value={conn.name} autoFocus onChange={(e) => set({ name: e.target.value })} />
                </Field>
                <Field label={t("connection.dialog.alias")} hint={t("connection.dialog.aliasHint")}>
                  <Input value={conn.alias ?? ""} onChange={(e) => set({ alias: e.target.value })} />
                </Field>
                <Field label={t("connection.dialog.environment")} hint={t("connection.dialog.environmentHint")}>
                  <SuggestInput id="envs" value={conn.env ?? ""} options={[...new Set([...props.envs, "dev", "test", "staging", "prod"])]} onChange={(v) => set({ env: v })} />
                </Field>
                <Field label={t("connection.dialog.defaultNamespace")}>
                  <Input value={conn.default_namespace ?? ""} placeholder="default" onChange={(e) => set({ default_namespace: e.target.value })} />
                </Field>
              </div>
              <Field label={t("connection.dialog.mode")}>
                <div className="grid grid-cols-3 gap-2">
                  {MODES.map((m) => (
                    <button
                      key={m}
                      onClick={() => set({ mode: m })}
                      className={`rounded-lg border px-3 py-2 text-left text-sm transition-colors ${m === mode ? "border-primary bg-accent" : "hover:bg-accent/50"}`}
                    >
                      <div className="font-medium">{MODE_LABELS[m]}</div>
                      <div className="text-xs text-muted-foreground">
                        {m === "direct" ? t("connection.modes.directHint") : m === "ssh-remote" ? t("connection.modes.sshHint") : t("connection.modes.teleportHint")}
                      </div>
                    </button>
                  ))}
                </div>
              </Field>
              <Label className="font-normal">
                <Switch checked={!!conn.production} onCheckedChange={(v) => set({ production: v })} />
                {t("connection.dialog.production")}
              </Label>
              <Field label={t("connection.dialog.note")} hint={t("connection.dialog.noteHint")}>
                <Input value={conn.note ?? ""} onChange={(e) => set({ note: e.target.value })} />
              </Field>
              <div className="grid grid-cols-[1fr_12rem] gap-4">
                <Field label={t("connection.dialog.prometheus")} hint={t("connection.dialog.prometheusHint")}>
                  <Input
                    className="font-mono text-xs"
                    placeholder="monitoring/prometheus-k8s:web"
                    disabled={!!conn.prometheus?.disabled}
                    value={conn.prometheus?.service ?? ""}
                    onChange={(e) => set({ prometheus: { ...conn.prometheus, service: e.target.value.trim() } })}
                  />
                </Field>
                <Field label={t("connection.dialog.pathPrefix")} hint={t("connection.dialog.pathPrefixHint")}>
                  <Input
                    className="font-mono text-xs"
                    placeholder="/prometheus"
                    disabled={!!conn.prometheus?.disabled}
                    value={conn.prometheus?.path_prefix ?? ""}
                    onChange={(e) => set({ prometheus: { ...conn.prometheus, path_prefix: e.target.value.trim() } })}
                  />
                </Field>
              </div>
              <Label className="-mt-2 font-normal">
                <Switch checked={!!conn.prometheus?.disabled} onCheckedChange={(v) => set({ prometheus: { ...conn.prometheus, disabled: v } })} />
                {t("connection.dialog.noMetrics")}
              </Label>
            </TabsContent>

            <TabsContent value="access" className="flex flex-col gap-4">
              {mode === "direct" && <Notice kind="info">{t("connection.dialog.directNotice")}</Notice>}

              {mode === "ssh-remote" && (
                <div className="grid grid-cols-2 gap-4">
                  <Field label={t("connection.dialog.sshHost")} hint={t("connection.dialog.sshHostHint")}>
                    <SuggestInput id="ssh-hosts" value={conn.ssh?.host ?? ""} options={sshHosts.data ?? []} onChange={(v) => set({ ssh: { ...conn.ssh!, host: v } })} />
                  </Field>
                  <Field label={t("connection.dialog.port")} hint={t("connection.dialog.portHint")}>
                    <Input inputMode="numeric" value={conn.ssh?.port || ""} onChange={(e) => set({ ssh: { ...conn.ssh!, port: Number(e.target.value) || 0 } })} />
                  </Field>
                  <Field label={t("connection.dialog.sshArgs")} hint={t("connection.dialog.sshArgsHint")} className="col-span-2">
                    <Input value={(conn.ssh?.extra_args ?? []).join(" ")} onChange={(e) => set({ ssh: { ...conn.ssh!, extra_args: splitArgs(e.target.value) } })} />
                  </Field>
                </div>
              )}

              {mode === "tsh-remote" && (
                <div className="grid grid-cols-2 gap-4">
                  <Field label={t("connection.dialog.node")} hint={t("connection.dialog.nodeHint")}>
                    <div className="flex gap-2">
                      <SuggestInput id="tsh-nodes" value={conn.tsh?.node ?? ""} options={tshNodes} onChange={(v) => set({ tsh: { ...conn.tsh!, node: v } })} />
                      <Button variant="outline" onClick={() => void loadTshNodes()}>
                        {t("connection.dialog.list")}
                      </Button>
                    </div>
                  </Field>
                  <Field label={t("connection.dialog.login")}>
                    <Input value={conn.tsh?.login ?? ""} onChange={(e) => set({ tsh: { ...conn.tsh!, login: e.target.value } })} />
                  </Field>
                  <Field label={t("connection.dialog.proxy")} hint={t("connection.dialog.proxyHint")}>
                    <Input value={conn.tsh?.proxy ?? ""} onChange={(e) => set({ tsh: { ...conn.tsh!, proxy: e.target.value } })} />
                  </Field>
                  <Field label={t("connection.dialog.leafCluster")}>
                    <Input value={conn.tsh?.cluster ?? ""} onChange={(e) => set({ tsh: { ...conn.tsh!, cluster: e.target.value } })} />
                  </Field>
                </div>
              )}

              {mode !== "direct" && (
                <>
                  <Field label={t("connection.dialog.clusterCredentials")}>
                    <Tabs value={conn.remote?.cred_source ?? "remote_kubeconfig"} onValueChange={(v) => set({ remote: { ...conn.remote!, cred_source: v } })}>
                      <TabsList className="w-full">
                        <TabsTrigger value="remote_kubeconfig">{t("connection.dialog.credRemote")}</TabsTrigger>
                        <TabsTrigger value="kbx">{t("connection.dialog.credKbx")}</TabsTrigger>
                      </TabsList>
                    </Tabs>
                  </Field>
                  {conn.remote?.cred_source === "remote_kubeconfig" ? (
                    <div className="grid grid-cols-2 gap-4">
                      <Field label={t("connection.dialog.remoteKubeconfig")} hint={t("connection.dialog.remoteKubeconfigHint")}>
                        <Input value={conn.remote?.kubeconfig_path ?? ""} onChange={(e) => set({ remote: { ...conn.remote!, kubeconfig_path: e.target.value } })} />
                      </Field>
                      <Field label={t("connection.dialog.context")} hint={t("connection.dialog.contextHint")}>
                        <div className="flex gap-2">
                          <SuggestInput id="remote-contexts" value={conn.remote?.context ?? ""} options={contexts.map((c) => c.name)} onChange={(v) => set({ remote: { ...conn.remote!, context: v } })} />
                          <Button variant="outline" disabled={ctxOp.running} onClick={() => void loadContexts()}>
                            {ctxOp.running && <LoaderCircleIcon className="animate-spin" />} {t("connection.dialog.load")}
                          </Button>
                        </div>
                      </Field>
                      <div className="col-span-2">
                        <ProgressSteps steps={ctxOp.steps} running={ctxOp.running} />
                        {contexts.length > 0 && (
                          <ul className="mt-2 space-y-1 text-xs">
                            {contexts.map((c) => (
                              <li key={c.name} className="flex gap-2">
                                <span className="font-medium">{c.name}</span>
                                {c.current && <span className="text-muted-foreground">{t("connection.dialog.current")}</span>}
                                <span className="truncate font-mono text-muted-foreground">{c.server}</span>
                              </li>
                            ))}
                          </ul>
                        )}
                      </div>
                    </div>
                  ) : (
                    <Notice kind="info">{t("connection.dialog.kbxCredNotice")}</Notice>
                  )}
                </>
              )}
            </TabsContent>

            {usesCluster && (
              <TabsContent value="cluster" className="flex flex-col gap-4">
                <div className="grid grid-cols-2 gap-4">
                  <Field label={t("connection.dialog.apiServer")}>
                    <Input value={cluster.server} placeholder="https://host:6443" onChange={(e) => setCluster({ server: e.target.value })} />
                  </Field>
                  <Field label={t("connection.dialog.tlsServerName")} hint={t("connection.dialog.tlsServerNameHint")}>
                    <Input value={cluster.tls_server_name ?? ""} onChange={(e) => setCluster({ tls_server_name: e.target.value })} />
                  </Field>
                </div>
                <Field label={t("connection.dialog.ca")}>
                  <Textarea rows={3} value={base64ToText(cluster.ca_data)} onChange={(e) => setCluster({ ca_data: textToBase64(e.target.value) })} />
                </Field>
                <Label className="font-normal">
                  <Checkbox checked={!!cluster.insecure_skip_tls} onCheckedChange={(v) => setCluster({ insecure_skip_tls: v === true })} />
                  {t("connection.dialog.skipTLS")}
                </Label>
                {mode === "direct" && (
                  <div className="grid grid-cols-2 gap-4">
                    <Field label={t("connection.dialog.proxyURL")} hint={t("connection.dialog.proxyURLHint")}>
                      <Input value={cluster.proxy_url ?? ""} onChange={(e) => setCluster({ proxy_url: e.target.value })} />
                    </Field>
                    <div className="flex items-end pb-2">
                      <Label className="font-normal">
                        <Checkbox checked={!!cluster.use_env_proxy} onCheckedChange={(v) => setCluster({ use_env_proxy: v === true })} />
                        {t("connection.dialog.envProxy")}
                      </Label>
                    </div>
                  </div>
                )}
                <Field label={t("connection.dialog.authentication")}>
                  <Select value={cluster.auth.type} onValueChange={(v) => setAuth({ type: v })}>
                    <SelectTrigger>
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {(mode === "direct" ? (["token", "client_cert", "exec"] as AuthType[]) : (["token", "client_cert"] as AuthType[])).map((a) => (
                        <SelectItem key={a} value={a}>
                          {AUTH_LABELS[a]}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                </Field>
                <AuthFields
                  auth={cluster.auth}
                  onChange={setAuth}
                  token={secrets.token}
                  clientKey={secrets.clientKey}
                  onSecrets={(token, clientKey) => setSecrets((s) => ({ ...s, token, clientKey }))}
                  tokenHint={keepHint(view?.has_token)}
                  keyHint={keepHint(view?.has_key)}
                />
              </TabsContent>
            )}

            {usesCluster && (
              <TabsContent value="mcp" className="flex flex-col gap-4">
                <Notice kind="info">{t("connection.dialog.mcpNotice")}</Notice>
                <Label className="font-normal">
                  <Switch checked={!!conn.mcp_auth} onCheckedChange={(v) => setMCPAuth(v ? { type: "token" } : null)} />
                  {t("connection.dialog.mcpSeparate")}
                </Label>
                {conn.mcp_auth && (
                  <>
                    <Field label={t("connection.dialog.mcpAuthentication")}>
                      <Select value={conn.mcp_auth.type} onValueChange={(v) => setMCPAuth({ type: v })}>
                        <SelectTrigger>
                          <SelectValue />
                        </SelectTrigger>
                        <SelectContent>
                          <SelectItem value="token">{AUTH_LABELS.token}</SelectItem>
                          <SelectItem value="client_cert">{AUTH_LABELS.client_cert}</SelectItem>
                        </SelectContent>
                      </Select>
                    </Field>
                    <AuthFields
                      auth={conn.mcp_auth}
                      onChange={(p) => setMCPAuth(p)}
                      token={secrets.mcpToken}
                      clientKey={secrets.mcpClientKey}
                      onSecrets={(mcpToken, mcpClientKey) => setSecrets((s) => ({ ...s, mcpToken, mcpClientKey }))}
                      tokenHint={keepHint(view?.has_mcp_token)}
                      keyHint={keepHint(view?.has_mcp_key)}
                    />
                  </>
                )}
              </TabsContent>
            )}
          </div>
        </Tabs>

        {(testOp.running || testOp.steps.length > 0 || testResult) && (
          <div className="flex flex-col gap-2 rounded-md border p-3">
            <ProgressSteps steps={testOp.steps} running={testOp.running} />
            {testResult?.ok && <Notice kind="success">{t("connection.dialog.connected", { version: testResult.version, platform: testResult.platform })}</Notice>}
            {testResult && !testResult.ok && (
              <Notice kind="error">
                <pre className="selectable max-h-24 overflow-auto font-mono text-xs whitespace-pre-wrap">{testResult.error}</pre>
              </Notice>
            )}
          </div>
        )}
        {error && <Notice kind="error">{error}</Notice>}

        <DialogFooter>
          <Button variant="outline" className="mr-auto" disabled={testOp.running} onClick={() => void test()}>
            {testOp.running ? <LoaderCircleIcon className="animate-spin" /> : <PlugZapIcon />} {t("connection.page.test")}
          </Button>
          <Button variant="outline" onClick={props.onClose}>
            {t("common.cancel")}
          </Button>
          <Button disabled={saving} onClick={() => void save()}>
            {saving ? t("common.saving") : t("common.save")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

function AuthFields(props: {
  auth: AuthConfig;
  onChange: (p: Partial<AuthConfig>) => void;
  token: string;
  clientKey: string;
  onSecrets: (token: string, clientKey: string) => void;
  tokenHint?: string;
  keyHint?: string;
}) {
  const t = useT();
  const { auth } = props;
  if (auth.type === "token") {
    return (
      <Field label={t("connection.dialog.token")} hint={props.tokenHint}>
        <Input type="password" value={props.token} onChange={(e) => props.onSecrets(e.target.value, props.clientKey)} />
      </Field>
    );
  }
  if (auth.type === "client_cert") {
    return (
      <div className="grid grid-cols-2 gap-4">
        <Field label={t("connection.dialog.clientCert")}>
          <Textarea rows={4} value={base64ToText(auth.cert_data)} onChange={(e) => props.onChange({ cert_data: textToBase64(e.target.value) })} />
        </Field>
        <Field label={t("connection.dialog.clientKey")} hint={props.keyHint}>
          <Textarea rows={4} style={{ WebkitTextSecurity: "disc" } as React.CSSProperties} value={props.clientKey} onChange={(e) => props.onSecrets(props.token, e.target.value)} />
        </Field>
      </div>
    );
  }
  const exec = auth.exec ?? { command: "", api_version: "client.authentication.k8s.io/v1" };
  return (
    <div className="grid grid-cols-2 gap-4">
      <Field label={t("connection.dialog.command")} hint={t("connection.dialog.commandHint")}>
        <Input value={exec.command} onChange={(e) => props.onChange({ exec: { ...exec, command: e.target.value } })} />
      </Field>
      <Field label={t("connection.dialog.arguments")} hint={t("connection.dialog.argumentsHint")}>
        <Input value={joinList(exec.args)} onChange={(e) => props.onChange({ exec: { ...exec, args: splitList(e.target.value) } })} />
      </Field>
      <Field label={t("connection.dialog.apiVersion")} className="col-span-2">
        <Input value={exec.api_version} onChange={(e) => props.onChange({ exec: { ...exec, api_version: e.target.value } })} />
      </Field>
    </div>
  );
}
