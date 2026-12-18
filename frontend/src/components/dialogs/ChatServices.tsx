// Settings > AI chat: the model services. Each is an API with its options, or an
// agent CLI found on this computer; one of them answers.
import { useState, type ReactNode } from "react";
import { CheckIcon, LoaderCircleIcon, PencilIcon, PlusIcon, XIcon } from "lucide-react";
import { ChatService, errorMessage, type ChatConfig, type ChatConfigInput, type ChatConfigView, type ChatPair, type ChatSettingsView, type ChatTest } from "@/api";
import { Field, Notice } from "@/components/common";
import { duration } from "@/components/chat/ChatThread";
import { ModelSelect } from "@/components/chat/ModelSelect";
import { effortLabel, effortsOf, useModels } from "@/components/chat/models";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Select, SelectContent, SelectItem, SelectTrigger, SelectValue } from "@/components/ui/select";
import { useT } from "@/i18n";
import { cn } from "@/utils";

type Kind = "anthropic" | "openai";

/** editing is the service being edited, "new", or null for the list. */
export function ChatServices(props: { view: ChatSettingsView; editing: string | null; onEdit: (id: string | null) => void; onChanged: () => Promise<void> }) {
  const t = useT();
  const { view } = props;
  const [error, setError] = useState("");
  const configs = view.configs ?? [];
  const edited = configs.find((c) => c.id === props.editing);
  if (props.editing === "new" || edited) return <Editor key={props.editing} view={view} config={edited} onClose={() => props.onEdit(null)} onChanged={props.onChanged} />;

  const use = async (c: ChatConfigView) => {
    setError("");
    try {
      await ChatService.SetActive(c.id, c.model ?? "", c.effort ?? "");
      await props.onChanged();
    } catch (e) {
      setError(errorMessage(e));
    }
  };
  return (
    <div>
      <div className="flex items-start gap-2">
        <div className="flex-1">
          <h3 className="font-semibold">{t("chat.settings.service")}</h3>
          <p className="text-xs text-muted-foreground">{t("chat.settings.serviceHint")}</p>
        </div>
        <Button size="sm" variant="outline" onClick={() => props.onEdit("new")}>
          <PlusIcon /> {t("common.add")}
        </Button>
      </div>
      <div className="mt-2 divide-y rounded-lg border" role="radiogroup" aria-label={t("chat.settings.service")}>
        {configs.map((c) => {
          const on = c.id === view.active;
          const detail = c.agent ? c.found || t("chat.settings.agentMissing") : [c.model, c.base_url].filter(Boolean).join(" · ") || (c.ready ? "" : t("chat.settings.incomplete"));
          return (
            <div key={c.id} className={cn("flex items-center gap-1 pr-2 transition-colors", on ? "bg-primary/[0.06]" : "hover:bg-muted/30")}>
              <button role="radio" aria-checked={on} disabled={!c.ready} className="flex min-w-0 flex-1 items-center gap-3 px-3 py-2 text-left disabled:opacity-50" onClick={() => !on && void use(c)}>
                <span className={cn("flex size-4 shrink-0 items-center justify-center rounded-full border", on && "border-primary bg-primary text-primary-foreground")}>{on && <CheckIcon className="size-3" />}</span>
                <span className="min-w-0 flex-1">
                  <span className="flex items-center gap-2 text-sm font-medium">
                    <span className="truncate">{c.name}</span>
                    {c.agent && <Badge>CLI</Badge>}
                  </span>
                  {detail && (
                    <span className="block truncate font-mono text-xs text-muted-foreground" title={detail}>
                      {detail}
                    </span>
                  )}
                </span>
              </button>
              <Button variant="ghost" size="icon-sm" aria-label={`${t("common.edit")} ${c.name}`} onClick={() => props.onEdit(c.id)}>
                <PencilIcon />
              </Button>
            </div>
          );
        })}
      </div>
      {error && (
        <Notice kind="error" className="mt-2">
          {error}
        </Notice>
      )}
    </div>
  );
}

const stored = (names?: string[] | null): ChatPair[] => (names ?? []).map((name) => ({ name, keep: true }));
const number = (text: string) => Math.max(0, Math.floor(Number(text) || 0));
const DEFAULT = "__default"; // Radix allows no empty value

function Editor({ view, config, onClose, onChanged }: { view: ChatSettingsView; config?: ChatConfigView; onClose: () => void; onChanged: () => Promise<void> }) {
  const t = useT();
  const agent = !!config?.agent;
  const [draft, setDraft] = useState<ChatConfig>(() => config ?? { id: "", name: "Anthropic API", kind: "anthropic" });
  const [key, setKey] = useState<{ value?: string; remove?: boolean }>({});
  const [headers, setHeaders] = useState(() => stored(config?.headers));
  const [env, setEnv] = useState(() => stored(config?.env));
  const [more, setMore] = useState(false);
  const [busy, setBusy] = useState<"" | "save" | "test">("");
  const [error, setError] = useState("");
  const [test, setTest] = useState<ChatTest | null>(null);
  const models = useModels(config, !!config && (config.ready || config.kind === "openai"), 0);

  const change = (p: Partial<ChatConfig>) => {
    setDraft((d) => ({ ...d, ...p }));
    setTest(null);
  };
  const setKind = (kind: Kind) => change({ kind, name: ["", "Anthropic API", t("chat.settings.openai")].includes(draft.name) ? (kind === "openai" ? t("chat.settings.openai") : "Anthropic API") : draft.name });
  const openai = draft.kind === "openai";
  const hasKey = !!config?.has_key && !key.remove;
  const input = (): ChatConfigInput => ({ config: draft, key, headers: headers.filter((h) => h.name.trim()), env: env.filter((e) => e.name.trim()) });

  const run = async (what: "save" | "test", f: () => Promise<void>) => {
    setBusy(what);
    setError("");
    try {
      await f();
    } catch (e) {
      setError(errorMessage(e));
    } finally {
      setBusy("");
    }
  };
  const save = () =>
    run("save", async () => {
      await ChatService.SaveConfig(input());
      await onChanged();
      onClose();
    });
  const remove = () =>
    run("save", async () => {
      await ChatService.DeleteConfig(draft.id);
      await onChanged();
      onClose();
    });

  return (
    <div className="flex flex-col gap-4">
      <div>
        <h3 className="font-semibold">{config ? config.name : t("chat.settings.newService")}</h3>
        {agent && <p className="text-xs text-muted-foreground">{t(draft.kind === "agy" ? "chat.settings.agentHintAgy" : "chat.settings.agentHint", { name: draft.name })}</p>}
      </div>
      {!config && (
        <div className="grid grid-cols-2 gap-2">
          {(["anthropic", "openai"] as const).map((k) => (
            <button key={k} onClick={() => setKind(k)} className={cn("min-w-0 rounded-lg border px-3 py-2 text-left", draft.kind === k ? "border-primary bg-accent" : "hover:bg-accent/50")}>
              <div className="text-sm font-medium">{k === "openai" ? t("chat.settings.openai") : "Anthropic API"}</div>
              <div className="text-xs text-muted-foreground">{t(k === "openai" ? "chat.settings.openaiHint" : "chat.settings.anthropicHint")}</div>
            </button>
          ))}
        </div>
      )}
      <div className="grid grid-cols-2 gap-3">
        {!agent && (
          <>
            <Field label={t("common.name")}>
              <Input value={draft.name} onChange={(e) => change({ name: e.target.value })} />
            </Field>
            <Field label={t("chat.settings.baseURL")}>
              <Input className="font-mono text-xs" value={draft.base_url ?? ""} placeholder={openai ? view.default_base_url : "https://api.anthropic.com"} onChange={(e) => change({ base_url: e.target.value })} />
            </Field>
            <Field className="col-span-2" label={t("chat.settings.key")} hint={t(openai ? "chat.settings.keyHintOptional" : "chat.settings.keyHint")}>
              <div className="flex gap-2">
                <Input
                  type="password"
                  autoComplete="off"
                  value={key.value ?? ""}
                  placeholder={hasKey ? t("chat.settings.keyStored") : ""}
                  onChange={(e) => {
                    setKey({ value: e.target.value });
                    setTest(null);
                  }}
                />
                {hasKey && !key.value && (
                  <Button variant="outline" onClick={() => setKey({ remove: true })}>
                    {t("common.remove")}
                  </Button>
                )}
              </div>
            </Field>
          </>
        )}
        <Field label={t("chat.settings.model")}>
          <ModelSelect
            models={models.models}
            loading={models.loading}
            error={models.error}
            value={draft.model ?? ""}
            defaultLabel={agent ? t("chat.settings.agentModelPlaceholder") : openai ? undefined : t("chat.models.defaultOf", { model: view.default_model })}
            placeholder={agent ? t("chat.settings.agentModelPlaceholder") : openai ? t("chat.settings.modelPlaceholder") : view.default_model}
            onChange={(m) => change({ model: m })}
            onReload={() => void models.load(input())}
          />
        </Field>
        <Field label={t("chat.effort.title")} hint={t("chat.effort.hint")}>
          <Select value={draft.effort || DEFAULT} onValueChange={(v) => change({ effort: v === DEFAULT ? "" : v })}>
            <SelectTrigger>
              <SelectValue />
            </SelectTrigger>
            <SelectContent>
              <SelectItem value={DEFAULT}>{t("chat.effort.default")}</SelectItem>
              {effortsOf(draft.kind).map((e) => (
                <SelectItem key={e} value={e}>
                  {effortLabel(t, e)}
                </SelectItem>
              ))}
            </SelectContent>
          </Select>
        </Field>
        {agent && (
          <>
            <Field className="col-span-2" label={t("chat.settings.path")} hint={t("chat.settings.pathHint")}>
              <Input className="font-mono text-xs" value={draft.path ?? ""} placeholder={config?.found || t("chat.settings.agentMissing")} onChange={(e) => change({ path: e.target.value })} />
            </Field>
            <Pairs className="col-span-2" label={t("chat.settings.env")} hint={t("chat.settings.envHint")} stored={config?.env ?? []} pairs={env} onChange={setEnv} />
          </>
        )}
      </div>
      {!agent && !more && (
        <div>
          <Button size="sm" variant="outline" onClick={() => setMore(true)}>
            {t("chat.settings.advanced")}
          </Button>
        </div>
      )}
      {!agent && more && (
        <div className="grid grid-cols-2 gap-3">
          <Field label={t("chat.settings.window")} hint={t("chat.settings.windowHint")}>
            <Input type="number" min={8000} value={draft.window || ""} placeholder={t("chat.settings.automatic")} onChange={(e) => change({ window: number(e.target.value) })} />
          </Field>
          <Field label={t("chat.settings.maxOutput")} hint={t("chat.settings.maxOutputHint")}>
            <Input type="number" min={1} value={draft.max_output || ""} placeholder={t("chat.settings.automatic")} onChange={(e) => change({ max_output: number(e.target.value) })} />
          </Field>
          <Field className="col-span-2" label={t("chat.settings.proxy")} hint={t("chat.settings.proxyHint")}>
            <Input className="font-mono text-xs" value={draft.proxy_url ?? ""} placeholder="http://127.0.0.1:7890" onChange={(e) => change({ proxy_url: e.target.value })} />
          </Field>
          <Pairs className="col-span-2" label={t("chat.settings.headers")} hint={t("chat.settings.headersHint")} stored={config?.headers ?? []} pairs={headers} onChange={setHeaders} />
          <Label className="col-span-2 font-normal">
            <Checkbox checked={!!draft.skip_tls_verify} onCheckedChange={(v) => change({ skip_tls_verify: v === true })} />
            {t("chat.settings.skipTLS")}
          </Label>
        </div>
      )}
      {test && (
        <Notice kind={test.ok ? "success" : "error"} className="selectable">
          {test.ok ? t("chat.settings.testOK", { time: duration(test.ms), text: test.text.slice(0, 200) }) : test.text}
        </Notice>
      )}
      {error && <Notice kind="error">{error}</Notice>}
      <div className="flex items-center gap-2">
        {config && (
          <Button variant="outline" disabled={!!busy} onClick={() => void remove()}>
            {agent ? t("chat.settings.resetService") : t("common.delete")}
          </Button>
        )}
        <div className="flex-1" />
        <Button variant="outline" disabled={!!busy} onClick={() => void run("test", async () => setTest(await ChatService.TestConfig(input())))}>
          {busy === "test" && <LoaderCircleIcon className="animate-spin" />}
          {t("chat.settings.test")}
        </Button>
        <Button variant="outline" disabled={busy === "save"} onClick={onClose}>
          {t("common.cancel")}
        </Button>
        <Button disabled={!!busy} onClick={() => void save()}>
          {t("common.save")}
        </Button>
      </div>
    </div>
  );
}

/** Names with values; stored values are not shown, only kept or replaced. */
function Pairs(props: { label: string; hint: ReactNode; stored: string[]; pairs: ChatPair[]; onChange: (p: ChatPair[]) => void; className?: string }) {
  const t = useT();
  const set = (i: number, p: ChatPair) => props.onChange(props.pairs.map((x, j) => (j === i ? p : x)));
  return (
    <div className={cn("flex flex-col gap-1.5", props.className)}>
      <span className="text-sm font-medium">{props.label}</span>
      {props.pairs.map((p, i) => (
        <div key={i} className="flex gap-2">
          <Input className="flex-1 font-mono text-xs" aria-label={t("common.name")} placeholder={t("common.name")} disabled={p.keep} value={p.name} onChange={(e) => set(i, { ...p, name: e.target.value })} />
          <Input
            className="flex-[2] font-mono text-xs"
            type="password"
            autoComplete="off"
            aria-label={t("chat.settings.value")}
            placeholder={p.keep ? t("chat.settings.keyStored") : t("chat.settings.value")}
            value={p.value ?? ""}
            onChange={(e) => set(i, !e.target.value && props.stored.includes(p.name) ? { name: p.name, keep: true } : { name: p.name, value: e.target.value })}
          />
          <Button variant="ghost" size="icon" aria-label={t("common.remove")} onClick={() => props.onChange(props.pairs.filter((_, j) => j !== i))}>
            <XIcon />
          </Button>
        </div>
      ))}
      <div>
        <Button size="sm" variant="outline" onClick={() => props.onChange([...props.pairs, { name: "", value: "" }])}>
          <PlusIcon /> {t("common.add")}
        </Button>
      </div>
      <p className="text-xs text-muted-foreground">{props.hint}</p>
    </div>
  );
}
