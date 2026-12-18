// Create a connection: paste a kubeconfig as YAML or JSON, pick one of its
// contexts, and say how to reach the cluster. Everything else is in the edit dialog.
import { useEffect, useRef, useState } from "react";
import { LoaderCircleIcon, PlugZapIcon } from "lucide-react";
import { ConnectionService, errorMessage, type Connection, type PastedContext, type SaveInput, type TestResult } from "@/api";
import { Field, Notice, SuggestInput } from "@/components/common";
import { YamlEditor } from "@/components/common/YamlEditor";
import { AgentCredentials, DraftTest, HostFields, RoutePicker, useModeOptions, usesAgent } from "@/components/dialogs/ConnectionTarget";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { useProgressOp } from "@/hooks";
import { useT } from "@/i18n";
import type { Mode } from "@/types";

const PLACEHOLDER = `apiVersion: v1
kind: Config
clusters: …
users: …
contexts: …`;

/** The modes, and direct through a SOCKS5 proxy. */
type Route = Mode | "socks5";

/** The context to connect to: the chosen one, else the current one, else the first that works. */
function pick(contexts: PastedContext[], chosen: string): PastedContext | undefined {
  const ok = contexts.filter((c) => !c.unsupported);
  return contexts.find((c) => c.context === chosen) ?? ok.find((c) => c.current) ?? ok[0] ?? contexts[0];
}

export function NewConnectionDialog(props: { env?: string; envs: string[]; onClose: () => void; onSaved: (id: string) => void }) {
  const t = useT();
  const [text, setText] = useState("");
  const latest = useRef(""); // the same, for a click that comes before the last edit is rendered
  const [contexts, setContexts] = useState<PastedContext[]>([]);
  const [textError, setTextError] = useState("");
  const [chosen, setChosen] = useState("");
  const [name, setName] = useState<string | null>(null); // null: the context's name
  // the target and labels; the cluster comes from the text
  const [conn, setConn] = useState<Connection>({
    id: "",
    name: "",
    env: props.env,
    mode: "direct",
    ssh: { host: "" },
    remote: { cred_source: "kbx" },
  });
  const [route, setRoute] = useState<Route>("direct");
  const [socks, setSocks] = useState(""); // the proxy's address
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const [testResult, setTestResult] = useState<TestResult | null>(null);
  const testOp = useProgressOp();
  const [direct, ...sshModes] = useModeOptions();
  const routes: { value: Route; label: string; hint: string }[] = [
    { ...direct, label: t("connection.new.noTunnel") },
    { value: "socks5", label: t("connection.new.socks5"), hint: t("connection.new.socks5Hint") },
    ...sshModes,
  ];

  const set = (patch: Partial<Connection>) => setConn((c) => ({ ...c, ...patch }));
  const pasted = !usesAgent(conn.mode) || conn.remote?.cred_source === "kbx"; // the credentials are in the text
  const context = pick(contexts, chosen);
  const shownName = name ?? (pasted ? (context?.context ?? "") : "");

  // read the text once typing pauses
  useEffect(() => {
    if (!text.trim()) {
      setContexts([]);
      setTextError("");
      return;
    }
    let live = true;
    const timer = setTimeout(() => {
      ConnectionService.ReadKubeconfig(text).then(
        (list) => {
          if (!live) return;
          setContexts(list ?? []);
          setTextError("");
        },
        (e) => {
          if (!live) return;
          setContexts([]);
          setTextError(errorMessage(e));
        },
      );
    }, 300);
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [text]);

  const input = async (): Promise<SaveInput> => {
    const agent = usesAgent(conn.mode);
    const target: Connection = {
      ...conn,
      ssh: conn.mode === "direct" ? null : conn.ssh,
      remote: agent ? conn.remote : null,
    };
    if (!pasted) return { connection: { ...target, name: shownName } };
    const c = pick((await ConnectionService.ReadKubeconfig(latest.current)) ?? [], chosen);
    if (!c) throw new Error(t("connection.new.empty"));
    if (c.unsupported) throw new Error(`${c.context}: ${c.unsupported}`);
    const connection: Connection = { ...c.input.connection, ...target, name: name ?? c.context };
    if (route === "socks5") {
      const addr = socks.trim();
      if (!addr) throw new Error(t("connection.new.socks5Empty"));
      connection.cluster = { ...connection.cluster!, proxy_url: addr.includes("://") ? addr : `socks5://${addr}` };
    }
    return { ...c.input, connection };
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
      <DialogContent className="sm:max-w-[640px]" onInteractOutside={(e) => e.preventDefault()}>
        <DialogHeader>
          <DialogTitle>{t("connection.dialog.newTitle")}</DialogTitle>
        </DialogHeader>

        <div className="-mr-2 flex min-h-0 flex-col gap-4 overflow-y-auto pr-2">
          {/* hidden, not removed: the text stays when the credentials come from the remote host for a moment */}
          <div className={pasted ? "flex flex-col gap-2" : "hidden"}>
            <Field label={t("connection.new.kubeconfig")} hint={t("connection.new.kubeconfigHint")}>
              <YamlEditor
                className="h-44 rounded-md border"
                value={text}
                placeholder={PLACEHOLDER}
                onChange={(v) => {
                  latest.current = v;
                  setText(v);
                }}
              />
            </Field>
            {textError && <Notice kind="error">{textError}</Notice>}
            {context && (
              <div className="flex items-center gap-3 text-sm">
                <span className="shrink-0 text-muted-foreground">{t("connection.import.context")}</span>
                {contexts.length > 1 ? (
                  <Select value={context.context} onValueChange={setChosen}>
                    <SelectTrigger className="h-8 min-w-0 flex-1" aria-label={t("connection.import.context")}>
                      <SelectValue />
                    </SelectTrigger>
                    <SelectContent>
                      {contexts.map((c) => (
                        <SelectItem key={c.context} value={c.context} disabled={!!c.unsupported}>
                          {c.context}
                        </SelectItem>
                      ))}
                    </SelectContent>
                  </Select>
                ) : (
                  <span className="truncate font-medium">{context.context}</span>
                )}
                <span className="selectable truncate font-mono text-xs text-muted-foreground">{context.server}</span>
              </div>
            )}
            {context?.unsupported && <Notice kind="error">{context.unsupported}</Notice>}
            {(context?.warnings ?? []).map((w) => (
              <Notice key={w} kind="warning">
                {w}
              </Notice>
            ))}
          </div>

          <Field label={t("connection.new.tunnel")}>
            <RoutePicker
              value={route}
              options={routes}
              onChange={(r) => {
                setRoute(r);
                set({ mode: r === "socks5" ? "direct" : r });
              }}
            />
          </Field>
          {route === "socks5" && (
            <Field label={t("connection.new.socks5Address")} hint={t("connection.new.socks5AddressHint")}>
              <Input className="font-mono text-xs" placeholder="127.0.0.1:1080" value={socks} onChange={(e) => setSocks(e.target.value)} />
            </Field>
          )}
          <HostFields conn={conn} set={set} />
          {usesAgent(conn.mode) && <AgentCredentials conn={conn} set={set} kbxLabel={t("connection.new.credPasted")} />}

          <div className="grid grid-cols-2 gap-4">
            <Field label={t("connection.dialog.name")}>
              <Input value={shownName} onChange={(e) => setName(e.target.value)} />
            </Field>
            <Field label={t("connection.dialog.environment")}>
              <SuggestInput id="envs" value={conn.env ?? ""} options={[...new Set([...props.envs, "dev", "test", "staging", "prod"])]} onChange={(v) => set({ env: v })} />
            </Field>
          </div>
          <Label className="font-normal">
            <Switch checked={!!conn.production} onCheckedChange={(v) => set({ production: v })} />
            {t("connection.dialog.production")}
          </Label>
        </div>

        <DraftTest steps={testOp.steps} running={testOp.running} result={testResult} />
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
