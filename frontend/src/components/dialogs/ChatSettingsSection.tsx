// Settings > AI chat: what answers the chat, its rules (system prompt,
// templates, skills), its limits and what it may read and change.
import { useEffect, useState } from "react";
import { PlusIcon, XIcon } from "lucide-react";
import { ChatService, errorMessage, type ChatSettings, type ChatTemplate } from "@/api";
import { Field, Notice } from "@/components/common";
import { ChatServices } from "@/components/dialogs/ChatServices";
import { ConnectionAccess } from "@/components/dialogs/ConnectionAccess";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { Textarea } from "@/components/ui/textarea";
import { useLoad } from "@/hooks";
import { useT } from "@/i18n";

export function ChatSettingsSection({ onSaved }: { onSaved: () => void }) {
  const t = useT();
  const view = useLoad(() => ChatService.Settings());
  const [draft, setDraft] = useState<ChatSettings | null>(null);
  const [editing, setEditing] = useState<string | null>(null);
  const [dirty, setDirty] = useState(false);
  const [saved, setSaved] = useState(false);
  const [error, setError] = useState("");

  useEffect(() => {
    // the services are saved on their own, which must not undo other edits
    if (view.data && !dirty) setDraft(structuredClone(view.data.settings));
  }, [view.data]); // eslint-disable-line react-hooks/exhaustive-deps -- only when loaded anew

  if (view.error) return <Notice kind="error">{view.error}</Notice>;
  if (!view.data || !draft) return <p className="text-muted-foreground">{t("common.loading")}</p>;

  const data = view.data;
  const change = (p: Partial<ChatSettings>) => {
    setDirty(true);
    setSaved(false);
    setDraft({ ...draft, ...p });
  };
  const prompt = draft.system_prompt ?? data.default_prompt;
  const templates = draft.templates ?? [];
  const setTemplate = (i: number, p: Partial<ChatTemplate>) => change({ templates: templates.map((x, j) => (j === i ? { ...x, ...p } : x)) });
  const limit = (text: string) => (text === "" ? undefined : Math.max(0, Math.floor(Number(text) || 0)));

  const changed = async () => {
    onSaved();
    await view.reload();
  };
  const save = async () => {
    setError("");
    try {
      await ChatService.SaveSettings(draft);
      setDirty(false);
      setSaved(true);
      onSaved();
      setDraft(structuredClone((await ChatService.Settings()).settings));
    } catch (e) {
      setError(errorMessage(e));
    }
  };

  const services = <ChatServices view={data} editing={editing} onEdit={setEditing} onChanged={changed} />;
  if (editing) return services;
  return (
    <div className="flex flex-col gap-5">
      {services}
      <Field label={t("chat.settings.prompt")} hint={t("chat.settings.promptHint")}>
        <Textarea className="h-48 resize-y font-sans" value={prompt} onChange={(e) => change({ system_prompt: e.target.value })} />
        <div>
          <Button variant="outline" size="sm" disabled={prompt === data.default_prompt} onClick={() => change({ system_prompt: undefined })}>
            {t("chat.settings.promptReset")}
          </Button>
        </div>
      </Field>

      <div className="flex flex-col gap-2">
        <div className="flex items-start gap-2">
          <div className="flex-1">
            <h3 className="font-semibold">{t("chat.settings.templates")}</h3>
            <p className="text-xs text-muted-foreground">{t("chat.settings.templatesHint")}</p>
          </div>
          <Button size="sm" variant="outline" onClick={() => change({ templates: [...templates, { id: "", name: "", content: "" }] })}>
            <PlusIcon /> {t("common.add")}
          </Button>
        </div>
        {templates.map((x, i) => (
          <div key={i} className="flex flex-col gap-2 rounded-lg border p-3">
            <div className="flex gap-2">
              <Input aria-label={t("common.name")} placeholder={t("common.name")} value={x.name} onChange={(e) => setTemplate(i, { name: e.target.value })} />
              <Button variant="ghost" size="icon" aria-label={`${t("common.remove")} ${x.name}`} onClick={() => change({ templates: templates.filter((_, j) => j !== i) })}>
                <XIcon />
              </Button>
            </div>
            <Textarea className="h-24 resize-y font-sans" aria-label={t("chat.settings.templateText")} placeholder={t("chat.settings.templateText")} value={x.content} onChange={(e) => setTemplate(i, { content: e.target.value })} />
          </div>
        ))}
      </div>

      <div className="flex flex-col gap-2">
        <h3 className="font-semibold">Skills</h3>
        <p className="text-xs text-muted-foreground">{t("chat.settings.skillsHint")}</p>
        <Label className="font-normal">
          <Checkbox checked={!!draft.skills_auto} onCheckedChange={(v) => change({ skills_auto: v === true })} />
          {t("chat.settings.skillsAuto")}
        </Label>
        <Field label={t("chat.settings.skillsDir")}>
          <Input className="font-mono text-xs" value={draft.skills_dir ?? ""} placeholder="~/my-skills" onChange={(e) => change({ skills_dir: e.target.value })} />
        </Field>
      </div>

      <div className="flex flex-col gap-3">
        <h3 className="font-semibold">{t("chat.settings.behavior")}</h3>
        <div className="grid grid-cols-2 gap-3">
          <Field label={t("chat.settings.steps")} hint={t("chat.settings.stepsHint")}>
            <Input type="number" min={5} max={500} placeholder={String(data.default_steps)} value={draft.max_steps || ""} onChange={(e) => change({ max_steps: limit(e.target.value) })} />
          </Field>
          <Field label={t("chat.settings.retries")} hint={t("chat.settings.retriesHint")}>
            <Input type="number" min={0} max={10} placeholder={String(data.default_retries)} value={draft.max_retries ?? ""} onChange={(e) => change({ max_retries: limit(e.target.value) })} />
          </Field>
        </div>
        <Label className="font-normal">
          <Checkbox checked={!!draft.restore_last} onCheckedChange={(v) => change({ restore_last: v === true })} />
          {t("chat.settings.restoreLast")}
        </Label>
      </div>

      <ConnectionAccess
        hint={t("chat.settings.connectionsHint")}
        connections={data.connections ?? []}
        clusterScoped={data.default_cluster_scoped}
        allowed={draft.allowed_connections ?? []}
        policies={draft.connections ?? {}}
        onChange={(allowed, policies) => change({ allowed_connections: allowed, connections: policies })}
        writable={draft.writable_connections ?? []}
        onWritable={(ids) => change({ writable_connections: ids })}
      />
      <div className="sticky -bottom-6 -mx-6 -mb-6 flex items-center gap-2 border-t bg-background px-6 py-3">
        {error && <Notice kind="error" className="flex-1 py-1">{error}</Notice>}
        {saved && !error && <span className="flex-1 text-xs text-success">{t("common.saved")}</span>}
        {!saved && !error && <span className="flex-1 text-xs text-muted-foreground">{dirty ? t("settings.unsaved") : ""}</span>}
        <Button disabled={!dirty} onClick={() => void save()}>
          {t("common.save")}
        </Button>
      </div>
    </div>
  );
}
