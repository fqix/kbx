// The input of the AI chat: text with @ references and / prompts, what goes with
// it, and below it the mode, the model and the connection.
import { useEffect, useMemo, useRef, useState, type ReactNode } from "react";
import { ComposerPrimitive, useAui, useAuiState, type DirectiveFormatter, type TriggerAdapter, type TriggerItem } from "@assistant-ui/react";
import { ArrowUpIcon, AtSignIcon, BookOpenIcon, CheckIcon, ChevronDownIcon, FileTextIcon, ImageIcon, ListPlusIcon, LoaderCircleIcon, NotebookPenIcon, PaperclipIcon, PlayIcon, PlusIcon, ScrollTextIcon, ServerIcon, SettingsIcon, SquareIcon, XIcon } from "lucide-react";
import { ChatService, errorMessage, type ChatAttachment, type ChatConfigView, type ChatMessage, type ChatObject, type ChatSettingsView, type ChatSkill, type ConnectionView } from "@/api";
import { addFiles } from "@/components/chat/attachments";
import { COMPACT_MENU } from "@/components/chat/menu";
import { ModelMenu } from "@/components/chat/ModelMenu";
import { Button } from "@/components/ui/button";
import { DropdownMenu, DropdownMenuCheckboxItem, DropdownMenuContent, DropdownMenuItem, DropdownMenuSeparator, DropdownMenuTrigger } from "@/components/ui/dropdown-menu";
import { Tip } from "@/components/ui/tooltip";
import { useT, type MessageKey } from "@/i18n";
import { cn } from "@/utils";
import { connLabel } from "@/utils/connection";
import { useOpenObject } from "@/utils/openObject";

/** Whether execute mode can be used with the connection: "ask" when the user has to allow it first. */
export type ExecuteState = "yes" | "ask" | "production" | "readOnly" | "noConnection";
export type ChatTarget = { conn?: ConnectionView; pinned: boolean };

const PROMPTS = ["unhealthy", "warnings", "usage", "nodes", "rollouts", "storage"] as const;
const MENU_ITEMS = 30;

export function ChatComposer(props: {
  open: boolean;
  settings: ChatSettingsView;
  active?: ChatConfigView; // the model service that answers
  settingsRev: number;
  running: boolean;
  queue: ChatMessage[];
  held: boolean; // the queue waits for the user
  execute: boolean;
  canExecute: ExecuteState;
  target: ChatTarget;
  connections: ConnectionView[];
  allowed: string[]; // IDs of those exposed to the chat
  attachments: ChatAttachment[];
  templates: string[];
  skills: string[];
  onSend: (text: string, attachments: ChatAttachment[]) => Promise<boolean>;
  onSendQueued: () => void;
  onDropQueued: (index: number) => void;
  onAttachments: (list: ChatAttachment[]) => void;
  onTemplates: (ids: string[]) => void;
  onSkills: (ids: string[]) => void;
  onExecute: (on: boolean) => void;
  onPin: (id: string | null) => void;
  onAllow: (c: ConnectionView) => void; // asks to expose a connection, then picks it
  onActive: (id: string, model: string, effort: string) => void;
  onError: (text: string) => void;
  onSettings: () => void;
  draft?: { text: string; n: number }; // text to put in the composer, when n changes
}) {
  const t = useT();
  const aui = useAui();
  const input = useRef<HTMLTextAreaElement>(null);
  const picker = useRef<HTMLInputElement>(null);
  const [dropping, setDropping] = useState(false);
  useEffect(() => {
    if (props.open) input.current?.focus();
  }, [props.open]);
  useEffect(() => {
    if (!props.draft) return;
    aui.composer.setText(props.draft.text);
    input.current?.focus();
  }, [props.draft?.n]); // eslint-disable-line react-hooks/exhaustive-deps -- each new draft once
  const { running, active, attachments } = props;
  const empty = useAuiState((s) => !s.composer.text.trim()) && attachments.length === 0;
  const canSend = !empty && !!active?.ready;

  const submit = async () => {
    if (!canSend) return;
    const text = aui.composer.getState().text;
    aui.composer.setText("");
    props.onAttachments([]);
    if (await props.onSend(text.trim(), attachments)) return;
    // give it back, unless the user typed on
    if (!aui.composer.getState().text) {
      aui.composer.setText(text);
      props.onAttachments(attachments);
    }
  };
  const attach = async (files: File[]) => {
    const { list, errors } = await addFiles(t, attachments, files, !active || active.image);
    props.onAttachments(list);
    props.onError(errors.join("\n"));
  };

  return (
    <ComposerPrimitive.TriggerPopoverRoot>
      <div className="relative">
        <References conn={props.target.conn} />
        <Prompts />
        {props.queue.length > 0 && (
          <div className="mb-1.5 flex flex-col gap-1">
            {props.queue.map((m, i) => (
              <div key={i} className="flex items-center gap-1.5 rounded-md border border-dashed px-2 py-1 text-xs">
                <ListPlusIcon className="size-3.5 shrink-0 text-muted-foreground" />
                <span className="min-w-0 flex-1 truncate">{m.text || m.attachments?.map((a) => a.name).join(", ")}</span>
                <RemoveButton label={t("common.remove")} onClick={() => props.onDropQueued(i)} />
              </div>
            ))}
            {props.held && !running && (
              <div className="flex items-center gap-2 text-xs text-muted-foreground">
                {t("chat.queue.held")}
                <Button size="xs" variant="outline" onClick={props.onSendQueued}>
                  {t("chat.queue.send")}
                </Button>
              </div>
            )}
          </div>
        )}
        <ComposerPrimitive.Root
          className={cn(
            "flex flex-col gap-1.5 rounded-xl border border-border/85 bg-card/85 p-2 shadow-2xs transition-all focus-within:border-primary/55 focus-within:ring-[3px] focus-within:ring-primary/15",
            props.execute && "border-warning/60 focus-within:border-warning focus-within:ring-warning/15",
            dropping && "border-dashed border-info bg-info/5",
          )}
          onSubmit={(e) => {
            e.preventDefault(); // in place of assistant-ui's own sending
            void submit();
          }}
          onKeyDown={(e) => {
            // while an answer runs the input leaves Enter alone; the message is queued then
            if (e.key !== "Enter" || e.shiftKey || e.defaultPrevented || e.nativeEvent.isComposing || e.target !== input.current) return;
            e.preventDefault();
            void submit();
          }}
          onDragOver={(e) => {
            if (!e.dataTransfer.types.includes("Files")) return;
            e.preventDefault();
            setDropping(true);
          }}
          onDragLeave={() => setDropping(false)}
          onDrop={(e) => {
            setDropping(false);
            if (!e.dataTransfer.files.length) return;
            e.preventDefault();
            void attach([...e.dataTransfer.files]);
          }}
        >
          <Chips {...props} />
          <ComposerPrimitive.Input
            ref={input}
            minRows={2}
            maxRows={10}
            spellCheck={false}
            autoCorrect="off"
            autoCapitalize="off"
            addAttachmentOnPaste={false}
            cancelOnEscape={false}
            placeholder={t(running ? "chat.placeholderQueue" : "chat.placeholder")}
            className="w-full resize-none bg-transparent px-1 text-sm outline-none placeholder:text-muted-foreground"
            onKeyDown={keepHighlightVisible}
            onPaste={(e) => {
              const files = [...e.clipboardData.files];
              if (!files.length || e.clipboardData.types.includes("text/plain")) return;
              e.preventDefault();
              void attach(files);
            }}
          />
          <input
            ref={picker}
            type="file"
            multiple
            hidden
            onChange={(e) => {
              const files = [...(e.target.files ?? [])];
              e.target.value = "";
              if (files.length) void attach(files);
            }}
          />
          <div className="flex items-center gap-0.5">
            <AddMenu {...props} onAttach={() => picker.current?.click()} />
            <ModeMenu execute={props.execute} state={props.canExecute} conn={props.target.conn && connLabel(props.target.conn)} onChange={props.onExecute} />
            <ConnectionMenu {...props} />
            <div className="flex-1" />
            <ModelMenu settings={props.settings} active={active} rev={props.settingsRev} open={props.open} onActive={props.onActive} onSettings={props.onSettings} />
            {running && (
              <ComposerPrimitive.Cancel asChild>
                <Button size="icon-sm" variant="outline" aria-label={t("chat.stop")}>
                  <SquareIcon className="size-3 fill-current" />
                </Button>
              </ComposerPrimitive.Cancel>
            )}
            {(!running || canSend) && (
              <Button type="submit" size="icon-sm" disabled={!canSend} aria-label={t(running ? "chat.queue.add" : "chat.send")} title={running ? t("chat.queue.add") : undefined}>
                {running ? <ListPlusIcon /> : <ArrowUpIcon />}
              </Button>
            )}
          </div>
        </ComposerPrimitive.Root>
      </div>
    </ComposerPrimitive.TriggerPopoverRoot>
  );
}

// ---- what goes with the message

type Extras = {
  settings: ChatSettingsView;
  active?: ChatConfigView;
  attachments: ChatAttachment[];
  templates: string[];
  skills: string[];
  onAttachments: (list: ChatAttachment[]) => void;
  onTemplates: (ids: string[]) => void;
  onSkills: (ids: string[]) => void;
  onSettings: () => void;
};

const toggled = (ids: string[], id: string) => (ids.includes(id) ? ids.filter((x) => x !== id) : [...ids, id]);

function Chips(p: Extras) {
  const t = useT();
  const templates = (p.settings.settings.templates ?? []).filter((x) => p.templates.includes(x.id));
  const skills = p.active?.agent ? [] : p.skills;
  if (!p.attachments.length && !templates.length && !skills.length) return null;
  return (
    <div className="flex flex-wrap gap-1 px-0.5">
      {p.attachments.map((a, i) => (
        <Chip key={`a${i}`} icon={a.media_type ? <ImageIcon /> : <FileTextIcon />} label={a.name} title={a.truncated ? t("chat.attach.truncated", { name: a.name }) : a.name} warn={a.truncated} onRemove={() => p.onAttachments(p.attachments.filter((_, j) => j !== i))} />
      ))}
      {templates.map((x) => (
        <Chip key={x.id} icon={<ScrollTextIcon />} label={x.name} title={x.content} onRemove={() => p.onTemplates(toggled(p.templates, x.id))} />
      ))}
      {skills.map((id) => (
        <Chip key={id} icon={<BookOpenIcon />} label={id.replace(/^custom:/, "")} title={id} onRemove={() => p.onSkills(toggled(p.skills, id))} />
      ))}
    </div>
  );
}

function Chip(p: { icon: ReactNode; label: string; title: string; warn?: boolean; onRemove: () => void }) {
  const t = useT();
  return (
    <span title={p.title} className={cn("flex max-w-48 items-center gap-1 rounded border bg-muted/50 py-0.5 pr-0.5 pl-1.5 text-xs [&_svg]:size-3 [&_svg]:shrink-0", p.warn && "border-warning/60")}>
      {p.icon}
      <span className="truncate">{p.label}</span>
      <RemoveButton label={`${t("common.remove")} ${p.label}`} onClick={p.onRemove} />
    </span>
  );
}

function RemoveButton({ label, onClick }: { label: string; onClick: () => void }) {
  return (
    <button type="button" aria-label={label} className="shrink-0 rounded p-0.5 text-muted-foreground hover:bg-accent hover:text-foreground" onClick={onClick}>
      <XIcon className="size-3" />
    </button>
  );
}

function AddMenu(p: Extras & { onAttach: () => void }) {
  const t = useT();
  const [skills, setSkills] = useState<ChatSkill[] | null>(null);
  const [error, setError] = useState("");
  const templates = p.settings.settings.templates ?? [];
  const offersSkills = !p.active?.agent;
  const load = () => {
    setError("");
    ChatService.Skills()
      .then((l) => setSkills(l ?? []))
      .catch((e) => setError(errorMessage(e)));
  };
  return (
    <DropdownMenu onOpenChange={(o) => o && offersSkills && load()}>
      <Tip label={t("chat.add.title")} side="top">
        <DropdownMenuTrigger asChild>
          <Button type="button" variant="ghost" size="icon-sm" aria-label={t("chat.add.title")} className="text-muted-foreground">
            <PlusIcon />
          </Button>
        </DropdownMenuTrigger>
      </Tip>
      <DropdownMenuContent align="start" side="top" className={cn(COMPACT_MENU, "max-h-72 w-60 [&_[role=menuitemcheckbox]]:pl-7")}>
        <DropdownMenuItem onSelect={p.onAttach}>
          <PaperclipIcon /> {t("chat.add.files")}
        </DropdownMenuItem>
        <DropdownMenuSeparator />
        <Heading>{t("chat.add.templates")}</Heading>
        {templates.map((x) => (
          <DropdownMenuCheckboxItem key={x.id} checked={p.templates.includes(x.id)} onSelect={(e) => e.preventDefault()} onCheckedChange={() => p.onTemplates(toggled(p.templates, x.id))}>
            <span className="truncate">{x.name}</span>
          </DropdownMenuCheckboxItem>
        ))}
        {templates.length === 0 && <MenuNote>{t("chat.add.noTemplates")}</MenuNote>}
        <DropdownMenuSeparator />
        <Heading>{t("chat.add.skills")}</Heading>
        {!offersSkills && <MenuNote>{t("chat.add.noAgentSkills")}</MenuNote>}
        {offersSkills && error && <MenuNote>{error}</MenuNote>}
        {offersSkills && skills?.length === 0 && <MenuNote>{t("chat.add.noSkills")}</MenuNote>}
        {offersSkills &&
          skills?.map((k) => (
            <DropdownMenuCheckboxItem key={k.id} checked={p.skills.includes(k.id)} onSelect={(e) => e.preventDefault()} onCheckedChange={() => p.onSkills(toggled(p.skills, k.id))}>
              <span className="flex min-w-0 flex-col" title={k.description}>
                <span className="truncate">{k.name}</span>
                <span className="truncate text-[11px] leading-tight text-muted-foreground">{k.description}</span>
              </span>
            </DropdownMenuCheckboxItem>
          ))}
        <SettingsItem onSettings={p.onSettings} />
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

// ---- @ references and / prompts

const asText: DirectiveFormatter["parse"] = (text) => [{ kind: "text", text }];
const REFERENCE: DirectiveFormatter = { serialize: (item) => `@${item.id}`, parse: asText };
const PROMPT: DirectiveFormatter = { serialize: (item) => String(item.metadata?.prompt ?? ""), parse: asText };

function objectItem(o: { resource: string; namespace?: string; name: string }, open = false): TriggerItem {
  return { id: [o.resource, o.namespace, o.name].filter(Boolean).join("/"), type: o.resource, label: o.name, description: [o.resource, o.namespace].filter(Boolean).join(" · "), metadata: { open } };
}

function References({ conn }: { conn?: ConnectionView }) {
  const t = useT();
  const wanted = useAuiState((s) => s.composer.text.includes("@"));
  const openObject = useOpenObject();
  const [objects, setObjects] = useState<{ connId: string; items: ChatObject[]; error: string } | null>(null);
  const connId = conn?.id;
  // listed anew each time the user starts to refer to something
  useEffect(() => {
    if (!wanted || !connId) return;
    let live = true;
    ChatService.Objects(connId)
      .then((items) => live && setObjects({ connId, items: items ?? [], error: "" }))
      .catch((e) => live && setObjects({ connId, items: [], error: errorMessage(e) }));
    return () => {
      live = false;
    };
  }, [wanted, connId]);
  const known = objects && objects.connId === connId ? objects : null;
  const adapter = useMemo<TriggerAdapter>(() => {
    const open = openObject && openObject.connId === connId ? objectItem(openObject.target, true) : null;
    const rest = (known?.items ?? []).map((o) => objectItem(o));
    const items = open ? [open, ...rest.filter((i) => i.id !== open.id)] : rest;
    return {
      categories: () => [],
      categoryItems: () => [],
      search: (query) => {
        const words = query.toLowerCase().split("/").filter(Boolean);
        return items.filter((i) => words.every((w) => i.id.toLowerCase().includes(w))).slice(0, MENU_ITEMS);
      },
    };
  }, [known, openObject, connId]);
  const loading = !!connId && !known;
  return (
    <ComposerPrimitive.TriggerPopover char="@" adapter={adapter} isLoading={loading} className={MENU}>
      <ComposerPrimitive.TriggerPopover.Directive formatter={REFERENCE} />
      <ComposerPrimitive.TriggerPopoverItems>
        {(items) => (
          <>
            {items.map((item, i) => (
              <MenuItem key={item.id} item={item} index={i} detail={item.metadata?.open ? `${item.description} · ${t("chat.refs.open")}` : item.description} />
            ))}
            {loading && <MenuNote icon={<LoaderCircleIcon className="size-3 animate-spin" />}>{t("common.loading")}</MenuNote>}
            {!loading && items.length === 0 && <MenuNote>{!connId ? t("chat.refs.noConnection") : known?.error || t("chat.refs.none")}</MenuNote>}
          </>
        )}
      </ComposerPrimitive.TriggerPopoverItems>
    </ComposerPrimitive.TriggerPopover>
  );
}

function Prompts() {
  const t = useT();
  const adapter = useMemo<TriggerAdapter>(() => {
    const items = PROMPTS.map((p): TriggerItem => ({ id: p, type: "prompt", label: t(`chat.prompts.${p}.title` as MessageKey), metadata: { prompt: t(`chat.prompts.${p}.text` as MessageKey) } }));
    return {
      categories: () => [],
      categoryItems: () => [],
      search: (query) => items.filter((i) => `${i.id} ${i.label}`.toLowerCase().includes(query.toLowerCase())),
    };
  }, [t]);
  return (
    <ComposerPrimitive.TriggerPopover
      char="/"
      adapter={adapter}
      className={MENU}
      // only as the first character: paths and references have slashes too
      matcher={(text, char, cursor) => (text.startsWith(char) && !/\s/.test(text.slice(0, cursor)) ? { query: text.slice(1, cursor), offset: 0, endOffset: cursor } : null)}
    >
      <ComposerPrimitive.TriggerPopover.Directive formatter={PROMPT} />
      <ComposerPrimitive.TriggerPopoverItems>
        {(items) => items.map((item, i) => <MenuItem key={item.id} item={item} index={i} detail={String(item.metadata?.prompt ?? "")} />)}
      </ComposerPrimitive.TriggerPopoverItems>
    </ComposerPrimitive.TriggerPopover>
  );
}

const MENU = "chat-menu absolute inset-x-0 bottom-full z-40 mb-1 max-h-52 overflow-y-auto rounded-md border bg-popover p-1 text-popover-foreground shadow-md empty:hidden";

function MenuItem({ item, index, detail }: { item: TriggerItem; index: number; detail?: string }) {
  return (
    <ComposerPrimitive.TriggerPopoverItem item={item} index={index} className="flex w-full min-w-0 items-baseline gap-2 rounded-sm px-2 py-1 text-left text-xs hover:bg-accent/60 data-[highlighted]:bg-accent">
      <span className="max-w-[60%] shrink-0 truncate">{item.label}</span>
      {detail && <span className="min-w-0 flex-1 truncate text-right text-[11px] text-muted-foreground">{detail}</span>}
    </ComposerPrimitive.TriggerPopoverItem>
  );
}

function MenuNote({ icon, children }: { icon?: ReactNode; children: ReactNode }) {
  return (
    <div className="flex items-center gap-1.5 px-2 py-1 text-xs text-muted-foreground">
      {icon}
      {children}
    </div>
  );
}

/** The menus move their highlight with the arrow keys but do not scroll to it. */
function keepHighlightVisible(e: React.KeyboardEvent) {
  if (e.key !== "ArrowDown" && e.key !== "ArrowUp") return;
  requestAnimationFrame(() => document.querySelector(".chat-menu [data-highlighted]")?.scrollIntoView({ block: "nearest" }));
}

// ---- the bar below the text

function BarMenu({ icon, label, title, disabled, className, children }: { icon: ReactNode; label: string; title: string; disabled?: boolean; className?: string; children: ReactNode }) {
  return (
    <DropdownMenu>
      <Tip label={title} side="top">
        <DropdownMenuTrigger asChild>
          <Button type="button" variant="ghost" size="xs" disabled={disabled} aria-label={title} className={cn("min-w-0 shrink gap-1 px-1.5 text-muted-foreground [&_svg]:size-3.5", className)}>
            {icon}
            <span className="truncate">{label}</span>
            <ChevronDownIcon className="size-3! opacity-60" />
          </Button>
        </DropdownMenuTrigger>
      </Tip>
      <DropdownMenuContent align="start" side="top" className={cn(COMPACT_MENU, "max-h-64")}>
        {children}
      </DropdownMenuContent>
    </DropdownMenu>
  );
}

/** note is shown beside the label, detail below it. */
function Choice(props: { checked: boolean; label: string; note?: string; detail?: string; title?: string; disabled?: boolean; onSelect: () => void }) {
  return (
    <DropdownMenuItem disabled={props.disabled} title={props.title} onSelect={props.onSelect}>
      <span className="flex min-w-0 flex-1 flex-col">
        <span className="flex gap-3">
          <span className="min-w-0 flex-1 truncate">{props.label}</span>
          {props.note && <span className="shrink-0 text-muted-foreground">{props.note}</span>}
        </span>
        {props.detail && <span className="text-[11px] leading-tight text-muted-foreground">{props.detail}</span>}
      </span>
      <CheckIcon className={cn("shrink-0 text-info!", !props.checked && "invisible")} />
    </DropdownMenuItem>
  );
}

function Heading({ children }: { children: ReactNode }) {
  return <div className="px-2 py-1 text-[11px] text-muted-foreground">{children}</div>;
}

function SettingsItem({ onSettings }: { onSettings: () => void }) {
  const t = useT();
  return (
    <>
      <DropdownMenuSeparator />
      <DropdownMenuItem onSelect={onSettings}>
        <SettingsIcon /> {t("chat.openSettings")}
      </DropdownMenuItem>
    </>
  );
}

function ModeMenu(props: { execute: boolean; state: ExecuteState; conn?: string; onChange: (on: boolean) => void }) {
  const t = useT();
  return (
    <BarMenu
      icon={props.execute ? <PlayIcon /> : <NotebookPenIcon />}
      label={t(props.execute ? "chat.mode.execute" : "chat.mode.plan")}
      title={t("chat.mode.title")}
      className={cn("shrink-0", props.execute && "text-warning")}
    >
      <Choice checked={!props.execute} label={t("chat.mode.plan")} detail={t("chat.mode.planHint")} onSelect={() => props.onChange(false)} />
      <Choice
        checked={props.execute}
        disabled={props.state === "production" || props.state === "readOnly" || props.state === "noConnection"}
        label={t("chat.mode.execute")}
        detail={t(`chat.mode.executeState.${props.state}`, { name: props.conn })}
        onSelect={() => props.onChange(true)}
      />
    </BarMenu>
  );
}

function ConnectionMenu(props: { target: ChatTarget; connections: ConnectionView[]; allowed: string[]; onPin: (id: string | null) => void; onAllow: (c: ConnectionView) => void; onSettings: () => void }) {
  const t = useT();
  const { conn, pinned } = props.target;
  return (
    <BarMenu icon={pinned ? <AtSignIcon /> : <ServerIcon />} label={conn ? connLabel(conn) : t("chat.target.none")} title={t("chat.target.title")} className={conn?.production ? "text-destructive" : undefined}>
      <Choice checked={!pinned} label={t("chat.target.follow")} title={t("chat.target.followHint")} onSelect={() => props.onPin(null)} />
      {props.connections.length > 0 && <DropdownMenuSeparator />}
      {props.connections.map((c) => {
        const allowed = props.allowed.includes(c.id);
        return (
          <Choice
            key={c.id}
            checked={pinned && c.id === conn?.id}
            label={connLabel(c)}
            note={[c.env, c.production && t("common.production"), !allowed && t("chat.target.notAllowed")].filter(Boolean).join(" · ") || undefined}
            onSelect={() => (allowed ? props.onPin(c.id) : props.onAllow(c))}
          />
        );
      })}
      <SettingsItem onSettings={props.onSettings} />
    </BarMenu>
  );
}
