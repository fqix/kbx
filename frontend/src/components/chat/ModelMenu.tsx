// Picks what answers, like the model picker of the Claude apps: the main models
// with a line about each, and submenus for the reasoning effort, the other
// models and the model service.
import { useState, type ReactNode } from "react";
import { CheckIcon, ChevronDownIcon, LoaderCircleIcon, SettingsIcon } from "lucide-react";
import type { ChatConfigView, ChatModel, ChatSettingsView } from "@/api";
import { effortLabel, effortsOf, familyOf, modelName, useModels } from "@/components/chat/models";
import { Button } from "@/components/ui/button";
import {
  DropdownMenu,
  DropdownMenuContent,
  DropdownMenuItem,
  DropdownMenuSeparator,
  DropdownMenuSub,
  DropdownMenuSubContent,
  DropdownMenuSubTrigger,
  DropdownMenuTrigger,
} from "@/components/ui/dropdown-menu";
import { COMPACT_MENU } from "@/components/chat/menu";
import { useT } from "@/i18n";
import { cn } from "@/utils";

const MAIN_MODELS = 5;

/** The models to show first: the newest Claude of each kind, else the first few; and the rest. */
function split(models: ChatModel[], current: string): [ChatModel[], ChatModel[]] {
  if (models.length <= MAIN_MODELS) return [models, []];
  const families = new Set<string>();
  let main = models.filter((m) => {
    const f = familyOf(m.id);
    if (!f || families.has(f)) return false;
    families.add(f);
    return true;
  });
  if (families.size < 2) main = models.slice(0, MAIN_MODELS - 1);
  const picked = models.find((m) => m.id === current);
  if (picked && !main.includes(picked)) main = [...main, picked];
  return [main, models.filter((m) => !main.includes(m))];
}

export function ModelMenu(props: {
  settings: ChatSettingsView;
  active?: ChatConfigView;
  rev: number;
  open: boolean; // the panel is shown
  onActive: (id: string, model: string, effort: string) => void;
  onSettings: () => void;
}) {
  const t = useT();
  const { active } = props;
  const [menu, setMenu] = useState(false);
  const { models, loading, error } = useModels(active, props.open && !!active && (active.ready || active.kind === "openai"), props.rev);
  const configs = (props.settings.configs ?? []).filter((c) => c.ready || c.id === active?.id);
  const model = active?.model ?? "";
  const effort = active?.effort ?? "";
  const nameOf = (id: string) => modelName(models.find((m) => m.id === id) ?? { id });
  const fallback = active?.kind === "anthropic" ? nameOf(props.settings.default_model) : t("chat.models.default");
  const label = !active ? t("chat.models.none") : model ? nameOf(model) : active.kind === "openai" ? t("chat.models.pick") : fallback;
  const [main, more] = split(models, model);
  const about = (m: ChatModel) => {
    const f = familyOf(m.id);
    return f ? t(`chat.models.about.${f}`) : m.name && m.name !== m.id ? m.id : undefined;
  };
  const row = (m: ChatModel) => <Row key={m.id} checked={m.id === model} label={modelName(m)} detail={about(m)} onSelect={() => active && props.onActive(active.id, m.id, effort)} />;

  return (
    <DropdownMenu open={menu} onOpenChange={setMenu}>
      <DropdownMenuTrigger asChild>
        <Button type="button" variant="ghost" size="xs" title={active ? `${active.name} · ${label}` : label} aria-label={`${t("chat.settings.model")}: ${label}`} className="min-w-0 shrink gap-1 px-1.5 font-normal">
          <span className="truncate">{label}</span>
          {effort && <span className="shrink-0 text-muted-foreground">{effortLabel(t, effort)}</span>}
          <ChevronDownIcon className="size-3! text-muted-foreground" />
        </Button>
      </DropdownMenuTrigger>
      <DropdownMenuContent align="end" side="top" className={cn(COMPACT_MENU, "max-h-80 w-52")}>
        {active && (
          <>
            {active.kind !== "openai" && (
              <Row
                checked={!model}
                label={t("chat.models.default")}
                detail={active.kind === "anthropic" ? fallback : t("chat.models.defaultAgent", { name: active.name })}
                onSelect={() => props.onActive(active.id, "", effort)}
              />
            )}
            {model && !models.some((m) => m.id === model) && row({ id: model })}
            {main.map(row)}
            {loading && (
              <p className="flex items-center gap-1.5 px-2 py-1 text-xs text-muted-foreground">
                <LoaderCircleIcon className="size-3 animate-spin" /> {t("common.loading")}
              </p>
            )}
            {error && <p className="px-2 py-1 text-xs break-words text-warning">{t("chat.models.failed", { error })}</p>}
            <DropdownMenuSeparator />
            <Sub label={t("chat.effort.title")} value={effort ? effortLabel(t, effort) : t("chat.effort.default")}>
              <Row checked={!effort} label={t("chat.effort.default")} onSelect={() => props.onActive(active.id, model, "")} />
              {effortsOf(active.kind).map((e) => (
                <Row key={e} checked={e === effort} label={effortLabel(t, e)} onSelect={() => props.onActive(active.id, model, e)} />
              ))}
            </Sub>
            {more.length > 0 && <Sub label={t("chat.models.more")}>{more.map(row)}</Sub>}
          </>
        )}
        {configs.length > 0 && (
          <Sub label={t("chat.models.service")} value={active?.name}>
            {configs.map((c) => (
              <Row key={c.id} checked={c.id === active?.id} label={c.name} detail={c.agent ? undefined : c.base_url} onSelect={() => c.id !== active?.id && props.onActive(c.id, c.model ?? "", c.effort ?? "")} />
            ))}
          </Sub>
        )}
        <DropdownMenuSeparator />
        <DropdownMenuItem onSelect={props.onSettings}>
          <SettingsIcon /> {t("chat.openSettings")}
        </DropdownMenuItem>
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

function Row(props: { checked: boolean; label: string; detail?: string; onSelect: () => void }) {
  return (
    <DropdownMenuItem role="menuitemradio" aria-checked={props.checked} onSelect={props.onSelect}>
      <span className="flex min-w-0 flex-1 flex-col">
        <span className="truncate">{props.label}</span>
        {props.detail && (
          <span className="truncate text-[11px] leading-tight text-muted-foreground" title={props.detail}>
            {props.detail}
          </span>
        )}
      </span>
      {props.checked && <CheckIcon className="shrink-0 text-info!" />}
    </DropdownMenuItem>
  );
}

function Sub({ label, value, children }: { label: string; value?: string; children: ReactNode }) {
  return (
    <DropdownMenuSub>
      <DropdownMenuSubTrigger>
        <span className="shrink-0">{label}</span>
        <span className="min-w-0 flex-1 truncate text-right text-muted-foreground">{value}</span>
      </DropdownMenuSubTrigger>
      <DropdownMenuSubContent className={cn(COMPACT_MENU, "max-h-64 w-44")}>{children}</DropdownMenuSubContent>
    </DropdownMenuSub>
  );
}
