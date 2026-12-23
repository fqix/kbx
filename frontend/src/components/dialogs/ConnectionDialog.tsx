// Create or edit a connection: its cluster and credentials as a kubeconfig, how
// to reach it, and the rest under More settings, with a draft connection test
// in the footer.
import { useEffect, useRef, useState } from "react";
import { ChevronDownIcon, ChevronRightIcon, LoaderCircleIcon, PlugZapIcon } from "lucide-react";
import { ConnectionService, errorMessage, type Connection, type ConnectionView, type Environment, type PastedContext, type TestResult } from "@/api";
import { Field, Notice } from "@/components/common";
import { YamlEditor } from "@/components/common/YamlEditor";
import { CommandFields, DraftTest, HostFields, RoutePicker, useModeOptions } from "@/components/dialogs/ConnectionTarget";
import { EnvironmentField } from "@/components/dialogs/EnvironmentField";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Dialog, DialogContent, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { Switch } from "@/components/ui/switch";
import { Tabs, TabsList, TabsTrigger } from "@/components/ui/tabs";
import { useProgressOp } from "@/hooks";
import { useT } from "@/i18n";
import type { Mode } from "@/types";
import { connLabel } from "@/utils/connection";
import { isProductionEnv } from "@/utils/environment";

interface Secrets {
  token: string;
  clientKey: string;
}

type Format = "yaml" | "json";

const PLACEHOLDER = `apiVersion: v1
kind: Config
clusters: …
users: …
contexts: …`;

// Fills in the SSH host the form binds to.
const normalize = (c: Connection): Connection => (c.mode === "direct" ? c : { ...c, ssh: c.ssh ?? { host: "" } });

const blank = (env?: string): ConnectionView => ({
  id: "",
  name: "",
  env,
  mode: "direct",
  has_token: false,
  has_key: false,
  exposed_to_mcp: false,
});

/** The context to take: the chosen one, else the current one, else the first that works. */
function pick(contexts: PastedContext[], chosen: string): PastedContext | undefined {
  const ok = contexts.filter((c) => !c.unsupported);
  return contexts.find((c) => c.context === chosen) ?? ok.find((c) => c.current) ?? ok[0] ?? contexts[0];
}

/** Without initial it creates a connection, in the environment env. */
export function ConnectionDialog(props: { initial?: ConnectionView; env?: string; envs: Environment[]; onClose: () => void; onSaved: (id: string) => Promise<void> }) {
  const t = useT();
  const creating = !props.initial;
  const [view] = useState(() => props.initial ?? blank(props.env));
  const [conn, setConn] = useState<Connection>(() => normalize(view));
  const [secrets, setSecrets] = useState<Secrets>({ token: "", clientKey: "" });
  const [more, setMore] = useState(false);
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const [testResult, setTestResult] = useState<TestResult | null>(null);
  const testOp = useProgressOp();
  const modes = useModeOptions();

  const [kubeconfig, setKubeconfig] = useState<string | null>(view.cluster ? null : ""); // null: being written from the saved cluster
  const latest = useRef(""); // the same, for a click that comes before the last edit is rendered
  const [hostText, setHostText] = useState<string | null>(null); // the kubeconfig on the SSH host, as shown here: without credentials
  const [hostLoading, setHostLoading] = useState(view.mode === "ssh-kubectl" && !view.cluster);
  const [format, setFormat] = useState<Format>("yaml");
  const [contexts, setContexts] = useState<PastedContext[]>([]);
  const [chosen, setChosen] = useState("");
  const [kubeconfigError, setKubeconfigError] = useState("");
  // the text and context that conn has the cluster of, and the name and namespace taken from them
  const filled = useRef({ key: "", name: "", namespace: "" });
  const keyOf = (text: string) => `${chosen}\n${text}`;

  const set = (patch: Partial<Connection>) => setConn((c) => normalize({ ...c, ...patch }));
  const mode = conn.mode as Mode;
  const remote = mode === "ssh-kubectl";
  const productionEnv = isProductionEnv(props.envs, conn.env ?? ""); // its connections are all production
  const onHost = hostText !== null && kubeconfig === hostText;
  const hostConfig = remote && (onHost || !kubeconfig?.trim()); // without one of its own, kubectl uses the one on the SSH host
  const edit = (text: string) => {
    latest.current = text;
    setError("");
    setKubeconfig(text);
  };

  useEffect(() => {
    if (!view.cluster) return;
    ConnectionService.FormatKubeconfig(view).then(
      (text) => {
        filled.current.key = keyOf(text); // untouched, it changes nothing
        edit(text);
      },
      (e) => {
        setKubeconfigError(errorMessage(e));
        edit("");
      },
    );
  }, []); // eslint-disable-line react-hooks/exhaustive-deps -- once, for the connection the dialog was opened with

  // shows the kubeconfig on the SSH host, unless something was typed meanwhile
  useEffect(() => {
    if (!hostLoading) return;
    let live = true;
    ConnectionService.HostKubeconfig(view.id)
      .then(
        (text) => {
          if (!live || latest.current) return;
          setHostText(text);
          edit(text);
        },
        (e) => live && setKubeconfigError(errorMessage(e)),
      )
      .finally(() => live && setHostLoading(false));
    return () => {
      live = false;
    };
  }, []); // eslint-disable-line react-hooks/exhaustive-deps -- once, for the connection the dialog was opened with

  const setHost = (patch: Partial<Connection>) => {
    set(patch);
    if (!patch.kubectl && patch.ssh?.host === conn.ssh?.host) return;
    setHostLoading(false);
    if (onHost) edit(""); // it is another one now
    setHostText(null);
  };

  // Takes the cluster of a context, and its name and namespace unless the user
  // typed others. A secret shown as stored is empty here, so the stored one stays.
  const fillConn = (old: Connection, c: PastedContext, auto: { name: string; namespace: string }): Connection => {
    const from = c.input.connection;
    const stored = view.cluster?.auth;
    return {
      ...old,
      name: old.name === auto.name ? c.context : old.name,
      default_namespace: (old.default_namespace ?? "") === auto.namespace ? from.default_namespace : old.default_namespace,
      cluster: from.cluster && {
        ...from.cluster,
        use_env_proxy: old.cluster?.use_env_proxy, // not in a kubeconfig
        auth: { ...from.cluster.auth, token_ref: stored?.token_ref, key_ref: stored?.key_ref },
      },
    };
  };
  const fillSecrets = (c: PastedContext): Secrets => ({ token: c.input.token ?? "", clientKey: c.input.client_key ?? "" });

  // read the kubeconfig once typing pauses
  useEffect(() => {
    if (kubeconfig === null || filled.current.key === keyOf(kubeconfig)) return;
    if (!kubeconfig.trim() || onHost) {
      setContexts([]);
      setKubeconfigError("");
      return;
    }
    let live = true;
    const timer = setTimeout(() => {
      ConnectionService.ReadKubeconfig(kubeconfig).then(
        (list) => {
          if (!live) return;
          setContexts(list ?? []);
          setKubeconfigError("");
          const c = pick(list ?? [], chosen);
          if (!c || c.unsupported) return;
          const auto = filled.current;
          // a saved connection keeps its name, and its namespace if it has one
          const ns = c.input.connection.default_namespace ?? "";
          filled.current = { key: keyOf(kubeconfig), name: creating ? c.context : "", namespace: creating || !view.default_namespace ? ns : "" };
          setConn((old) => fillConn(old, c, auto));
          setSecrets(fillSecrets(c));
        },
        (e) => {
          if (!live) return;
          filled.current.key = ""; // read it again, even if the edit is undone
          setContexts([]);
          setKubeconfigError(errorMessage(e));
        },
      );
    }, 300);
    return () => {
      live = false;
      clearTimeout(timer);
    };
  }, [kubeconfig, chosen]); // eslint-disable-line react-hooks/exhaustive-deps -- an edit of the form must not fill it in again

  const convert = async (next: Format) => {
    const text = latest.current;
    if (text.trim()) {
      try {
        const out = await ConnectionService.ConvertKubeconfig(text, next);
        if (filled.current.key === keyOf(text)) filled.current.key = keyOf(out);
        if (text === hostText) setHostText(out);
        edit(out);
      } catch (e) {
        setKubeconfigError(errorMessage(e)); // stay until it can be read
        return;
      }
    }
    setFormat(next);
  };

  // What the form says now, with a kubeconfig that is not filled in yet or cannot be.
  const input = async () => {
    let c = conn;
    let s = secrets;
    const text = latest.current;
    if (!text.trim() || text === hostText) {
      if (!remote) throw new Error(t(text.trim() ? "connection.new.hostOnly" : "connection.new.empty"));
      c = { ...conn, cluster: null };
    } else if (filled.current.key !== keyOf(text)) {
      const from = pick((await ConnectionService.ReadKubeconfig(text)) ?? [], chosen);
      if (from?.unsupported) throw new Error(`${from.context}: ${from.unsupported}`);
      if (from) [c, s] = [fillConn(conn, from, filled.current), fillSecrets(from)];
    }
    return { connection: c, token: s.token, client_key: s.clientKey };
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
      await props.onSaved(await ConnectionService.Save(await input()));
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setSaving(false);
    }
  };

  const loading = kubeconfig === null;
  const context = pick(contexts, chosen);
  const kubeconfigHint = [
    hostLoading ? t("connection.new.hostLoading") : onHost ? t("connection.new.onHost") : remote && t("connection.new.kubeconfigRemote"),
    view.has_token || view.has_key ? t("connection.new.kubeconfigStored") : !remote && !onHost && t("connection.new.kubeconfigHint"),
  ];
  return (
    <Dialog open onOpenChange={(o) => !o && props.onClose()}>
      <DialogContent className="sm:max-w-[640px]" onInteractOutside={(e) => e.preventDefault()}>
        <DialogHeader>
          <DialogTitle>{creating ? t("connection.dialog.newTitle") : t("connection.dialog.editTitle", { name: connLabel(view) })}</DialogTitle>
        </DialogHeader>

        <div className="-mr-2 flex min-h-0 flex-col gap-4 overflow-y-auto pr-2">
          {conn.synced && <Notice kind="info">{t("connection.dialog.synced", { context: conn.synced.context, path: conn.synced.path })}</Notice>}
          <div className="flex flex-col gap-1.5">
            <div className="flex items-center justify-between">
              <Label>{t("connection.new.kubeconfig")}</Label>
              <Tabs value={format} onValueChange={(v) => void convert(v as Format)}>
                <TabsList>
                  <TabsTrigger value="yaml">YAML</TabsTrigger>
                  <TabsTrigger value="json">JSON</TabsTrigger>
                </TabsList>
              </Tabs>
            </div>
            <YamlEditor className="h-44 shrink-0 rounded-lg border border-border/85" value={kubeconfig ?? ""} placeholder={PLACEHOLDER} onChange={edit} />
            <p className="text-xs text-muted-foreground">{kubeconfigHint.filter(Boolean).join(" ")}</p>
            {kubeconfigError && <Notice kind="error">{kubeconfigError}</Notice>}
            {context && <ContextRow contexts={contexts} context={context} onChoose={setChosen} />}
          </div>

          <Field label={t("connection.dialog.access")}>
            <RoutePicker value={mode} onChange={(m) => set({ mode: m })} options={modes} />
          </Field>
          <HostFields conn={conn} set={setHost} hostConfig={hostConfig} />
          <CommandFields conn={conn} set={set} />

          <div className="grid grid-cols-3 gap-4">
            <Field label={t("connection.dialog.name")}>
              <Input value={conn.name} onChange={(e) => set({ name: e.target.value })} />
            </Field>
            <EnvironmentField value={conn.env ?? ""} envs={props.envs} onChange={(env) => set({ env })} />
            <Field label={t("connection.dialog.defaultNamespace")}>
              <Input value={conn.default_namespace ?? ""} placeholder="default" onChange={(e) => set({ default_namespace: e.target.value })} />
            </Field>
          </div>

          <Button variant="ghost" size="sm" className="-ml-2 self-start" aria-expanded={more} onClick={() => setMore(!more)}>
            {more ? <ChevronDownIcon /> : <ChevronRightIcon />} {t("connection.dialog.more")}
          </Button>
          {more && (
            <>
              <Field label={t("connection.dialog.alias")} hint={t("connection.dialog.aliasHint")}>
                <Input value={conn.alias ?? ""} onChange={(e) => set({ alias: e.target.value })} />
              </Field>
              <Label className="font-normal">
                <Switch checked={conn.production || productionEnv} disabled={productionEnv} onCheckedChange={(v) => set({ production: v })} />
                {t("connection.dialog.production")}
                {productionEnv && <span className="text-xs text-muted-foreground">{t("connection.dialog.productionEnv", { env: conn.env?.trim() ?? "" })}</span>}
              </Label>
              <Field label={t("connection.dialog.note")} hint={t("connection.dialog.noteHint")}>
                <Input value={conn.note ?? ""} onChange={(e) => set({ note: e.target.value })} />
              </Field>
              {mode === "direct" && conn.cluster && (
                <Label className="font-normal">
                  <Checkbox checked={!!conn.cluster.use_env_proxy} onCheckedChange={(v) => setConn((c) => ({ ...c, cluster: c.cluster && { ...c.cluster, use_env_proxy: v === true } }))} />
                  {t("connection.dialog.envProxy")}
                </Label>
              )}
            </>
          )}
        </div>

        <DraftTest steps={testOp.steps} running={testOp.running} result={testResult} />
        {error && <Notice kind="error">{error}</Notice>}

        <DialogFooter>
          <Button variant="outline" className="mr-auto" disabled={testOp.running || loading} onClick={() => void test()}>
            {testOp.running ? <LoaderCircleIcon className="animate-spin" /> : <PlugZapIcon />} {t("connection.page.test")}
          </Button>
          <Button variant="outline" onClick={props.onClose}>
            {t("common.cancel")}
          </Button>
          <Button disabled={saving || loading} onClick={() => void save()}>
            {saving ? t("common.saving") : t("common.save")}
          </Button>
        </DialogFooter>
      </DialogContent>
    </Dialog>
  );
}

/** The context taken from the kubeconfig, and what is wrong with it. */
function ContextRow({ contexts, context, onChoose }: { contexts: PastedContext[]; context: PastedContext; onChoose: (context: string) => void }) {
  const t = useT();
  return (
    <>
      <div className="flex items-center gap-3 text-sm">
        <span className="shrink-0 text-muted-foreground">{t("connection.import.context")}</span>
        {contexts.length > 1 ? (
          <Select value={context.context} onValueChange={onChoose}>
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
      {context.unsupported && <Notice kind="error">{context.unsupported}</Notice>}
      {(context.warnings ?? []).map((w) => (
        <Notice key={w} kind="warning">
          {w}
        </Notice>
      ))}
    </>
  );
}
