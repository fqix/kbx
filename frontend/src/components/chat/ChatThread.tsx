// The messages of the AI chat: questions, and answers with their reasoning, tool
// calls and changes to confirm.
import { createContext, useContext, useEffect, useState, type ReactNode } from "react";
import { MessagePrimitive, ThreadPrimitive, useAuiState } from "@assistant-ui/react";
import { Clipboard } from "@wailsio/runtime";
import { ArrowDownIcon, BotMessageSquareIcon, BrainIcon, CheckIcon, ChevronRightIcon, CopyIcon, FileDownIcon, FileTextIcon, FoldVerticalIcon, LoaderCircleIcon, PencilIcon, RotateCcwIcon, TriangleAlertIcon, WrenchIcon } from "lucide-react";
import { errorMessage, type ChatItem, type ChatPart } from "@/api";
import { DiffView, Notice } from "@/components/common";
import { Markdown } from "@/components/common/Markdown";
import { Button } from "@/components/ui/button";
import { Textarea } from "@/components/ui/textarea";
import { useT, type MessageKey } from "@/i18n";
import { cn } from "@/utils";

export type ChatActionSet = {
  running: boolean;
  ready: boolean;
  ask: (text: string) => void;
  /** Sends a message in place of an earlier one and what came after it. */
  resend: (index: number, text: string) => void;
  confirm: (call: string, ok: boolean) => Promise<void>;
  exportAnswer: (index: number) => void;
};
export const ChatActions = createContext<ChatActionSet | null>(null);

const SUGGESTIONS = ["unhealthy", "warnings", "usage", "nodes"] as const;

export function ChatThread({ id }: { id: string }) {
  const t = useT();
  return (
    <div className="relative flex min-h-0 flex-1 flex-col">
      <ThreadPrimitive.Viewport key={id} className="flex min-h-0 flex-1 flex-col gap-4 overflow-y-auto p-3">
        <ThreadPrimitive.Empty>
          <Welcome />
        </ThreadPrimitive.Empty>
        <ThreadPrimitive.Messages components={{ UserMessage, AssistantMessage }} />
      </ThreadPrimitive.Viewport>
      <ThreadPrimitive.ScrollToBottom asChild>
        <Button variant="outline" size="icon-sm" aria-label={t("chat.toBottom")} className="absolute bottom-2 left-1/2 -translate-x-1/2 rounded-full shadow-md disabled:hidden">
          <ArrowDownIcon />
        </Button>
      </ThreadPrimitive.ScrollToBottom>
    </div>
  );
}

function Welcome() {
  const t = useT();
  const { ask, ready } = useContext(ChatActions)!;
  return (
    <div className="m-auto flex max-w-md flex-col items-center gap-3 py-8 text-center">
      <span className="flex size-12 items-center justify-center rounded-2xl bg-primary/12 text-primary shadow-2xs ring-1 ring-primary/25">
        <BotMessageSquareIcon className="size-6" />
      </span>
      <div className="text-[15px] font-semibold tracking-tight">{t("chat.welcome")}</div>
      <p className="max-w-xs text-xs leading-relaxed text-muted-foreground">{t("chat.intro")}</p>
      <div className="flex flex-wrap justify-center gap-1.5 pt-1.5">
        {SUGGESTIONS.map((p) => (
          <button
            key={p}
            disabled={!ready}
            className="rounded-lg border border-border/85 bg-card/80 px-3 py-1.5 text-xs font-medium text-foreground/85 shadow-2xs transition-all hover:border-primary/35 hover:bg-primary/8 hover:text-foreground disabled:pointer-events-none disabled:opacity-50"
            onClick={() => ask(t(`chat.prompts.${p}.text`))}
          >
            {t(`chat.prompts.${p}.title`)}
          </button>
        ))}
      </div>
    </div>
  );
}

function useItem() {
  return useAuiState((s) => s.message.metadata.custom) as { item: ChatItem; index: number };
}

function UserMessage() {
  const t = useT();
  const { item, index } = useItem();
  const { resend, running, ready } = useContext(ChatActions)!;
  const [draft, setDraft] = useState<string | null>(null);
  const text = item.text ?? "";
  if (draft !== null) {
    const submit = () => {
      if (running || !ready || (!draft.trim() && !item.attachments?.length)) return;
      setDraft(null);
      resend(index, draft.trim());
    };
    return (
      <MessagePrimitive.Root className="flex flex-col gap-2 rounded-lg border p-2">
        <Textarea
          autoFocus
          className="min-h-20 font-sans"
          aria-label={t("chat.edit")}
          value={draft}
          onChange={(e) => setDraft(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Escape") setDraft(null);
            if (e.key === "Enter" && !e.shiftKey && !e.nativeEvent.isComposing) {
              e.preventDefault();
              submit();
            }
          }}
        />
        <div className="flex items-center justify-end gap-2">
          <span className="mr-auto text-xs text-muted-foreground">{t("chat.editHint")}</span>
          <Button size="xs" variant="outline" onClick={() => setDraft(null)}>
            {t("common.cancel")}
          </Button>
          <Button size="xs" disabled={running || !ready} onClick={submit}>
            {t("chat.send")}
          </Button>
        </div>
      </MessagePrimitive.Root>
    );
  }
  return (
    <MessagePrimitive.Root className="group/msg ml-6 flex max-w-2xl flex-col items-end gap-1 self-end">
      {!!item.attachments?.length && (
        <div className="flex flex-wrap items-end justify-end gap-1.5">
          {item.attachments.map((a, i) =>
            a.media_type ? (
              <img key={i} src={`data:${a.media_type};base64,${a.data}`} alt={a.name} title={a.name} className="max-h-40 max-w-full rounded-md border" />
            ) : (
              <span key={i} className="flex min-w-0 items-center gap-1 rounded-md border px-2 py-1 text-xs">
                <FileTextIcon className="size-3.5 shrink-0" />
                <span className="truncate">{a.name}</span>
              </span>
            ),
          )}
        </div>
      )}
      {text && <div className="selectable max-w-full rounded-2xl rounded-br-sm bg-primary px-3.5 py-2 text-[13px] leading-relaxed break-words whitespace-pre-wrap text-primary-foreground shadow-2xs">{withReferences(text)}</div>}
      <Bar>
        <CopyAction text={text} />
        <Action label={t("chat.edit")} disabled={running} onClick={() => setDraft(text)}>
          <PencilIcon />
        </Action>
        <Action label={t("chat.resend")} disabled={running || !ready} onClick={() => resend(index, text)}>
          <RotateCcwIcon />
        </Action>
      </Bar>
    </MessagePrimitive.Root>
  );
}

/** Shows "@pods/kube-system/coredns" as a chip. */
function withReferences(text: string): ReactNode[] {
  return text.split(/(@[a-z][a-z0-9.-]*(?:\/[A-Za-z0-9][\w.:-]*){1,2})/).map((s, i) =>
    i % 2 ? (
      <span key={i} className="rounded bg-primary-foreground/20 px-1 font-mono text-xs" title={s}>
        {s}
      </span>
    ) : (
      s
    ),
  );
}

function AssistantMessage() {
  const t = useT();
  const { item, index } = useItem();
  const { ask, running, ready, exportAnswer } = useContext(ChatActions)!;
  const parts = item.parts ?? [];
  const last = parts[parts.length - 1];
  const text = parts.map((p) => p.text ?? "").join("\n\n").trim();
  return (
    <MessagePrimitive.Root className="group/msg flex w-full max-w-4xl flex-col gap-2">
      {parts.map((p, i) => (
        <Part key={p.call ? `c${p.call}` : i} part={p} running={!!item.running} last={p === last} />
      ))}
      {/* a tool call shows its own progress */}
      {item.running && !(last?.tool && !last.done) && <Working since={item.at} />}
      {item.error && (
        <Notice kind="error" className="selectable">
          {item.error}
        </Notice>
      )}
      {item.stopped && <p className="text-xs text-muted-foreground">{t("chat.stopped")}</p>}
      {item.truncated && (
        <div className="flex items-center gap-2 text-xs text-muted-foreground">
          {t("chat.truncated")}
          <Button size="xs" variant="outline" disabled={running || !ready} onClick={() => ask(t("chat.continueText"))}>
            {t("chat.continue")}
          </Button>
        </div>
      )}
      {!item.running && (
        <div className="flex min-h-6 items-center gap-1 text-xs text-muted-foreground">
          <span className="min-w-0 truncate" title={item.input ? t("chat.tokensHint") : undefined}>
            {[item.model, item.input ? t("chat.tokens", { input: compact(item.input), output: compact(item.output ?? 0) }) : "", item.ms ? duration(item.ms) : ""].filter(Boolean).join(" · ")}
          </span>
          <Bar>
            {text && <CopyAction text={text} />}
            {parts.length > 0 && (
              <Action label={t("chat.exportAnswer")} onClick={() => exportAnswer(index)}>
                <FileDownIcon />
              </Action>
            )}
          </Bar>
        </div>
      )}
    </MessagePrimitive.Root>
  );
}

function Part({ part, running, last }: { part: ChatPart; running: boolean; last: boolean }) {
  const t = useT();
  if (part.tool) return <ToolCall part={part} running={running} />;
  if (part.reasoning) return <Reasoning text={part.reasoning} active={running && last} />;
  if (part.compacted)
    return (
      <div className="flex items-center gap-1.5 text-xs text-muted-foreground" title={t("chat.compactedHint")}>
        <FoldVerticalIcon className="size-3.5 shrink-0" /> {t("chat.compacted")}
      </div>
    );
  if (!part.text?.trim()) return null;
  return (
    <div className="selectable rounded-xl border border-border/70 bg-card/85 px-3.5 py-2.5 shadow-2xs">
      <Markdown text={part.text} />
    </div>
  );
}

/** The model's reasoning, open while it is being written. */
function Reasoning({ text, active }: { text: string; active: boolean }) {
  const t = useT();
  const [toggled, setToggled] = useState<boolean | null>(null);
  const open = toggled ?? active;
  return (
    <div className="text-xs text-muted-foreground">
      <button className="flex items-center gap-1.5 hover:text-foreground" aria-expanded={open} onClick={() => setToggled(!open)}>
        <BrainIcon className={cn("size-3.5", active && "animate-pulse")} />
        {t(active ? "chat.reasoning.active" : "chat.reasoning.done")}
        <ChevronRightIcon className={cn("size-3 transition-transform", open && "rotate-90")} />
      </button>
      {open && <div className="selectable mt-1 max-h-60 overflow-y-auto border-l-2 pl-3 break-words whitespace-pre-wrap">{text.trim()}</div>}
    </div>
  );
}

function Working({ since }: { since: string }) {
  const t = useT();
  const [, tick] = useState(0);
  useEffect(() => {
    const id = window.setInterval(() => tick((n) => n + 1), 1000);
    return () => window.clearInterval(id);
  }, []);
  const ms = Math.max(Date.now() - new Date(since).getTime(), 0);
  return (
    <div className="flex items-center gap-1.5 text-xs text-muted-foreground">
      <LoaderCircleIcon className="size-3.5 animate-spin" /> {t("common.working")} {ms >= 1000 && duration(ms - (ms % 1000))}
    </div>
  );
}

// ---- message actions, shown on hover and focus

function Bar({ children }: { children: ReactNode }) {
  return <div className="flex shrink-0 opacity-0 transition-opacity group-focus-within/msg:opacity-100 group-hover/msg:opacity-100">{children}</div>;
}

function Action({ label, children, ...rest }: { label: string } & React.ComponentProps<"button">) {
  return (
    <button title={label} aria-label={label} className="rounded p-1 text-muted-foreground hover:bg-accent hover:text-foreground disabled:pointer-events-none disabled:opacity-40 [&_svg]:size-3.5" {...rest}>
      {children}
    </button>
  );
}

function CopyAction({ text }: { text: string }) {
  const t = useT();
  const [copied, setCopied] = useState(false);
  return (
    <Action
      label={t(copied ? "common.copied" : "common.copy")}
      onClick={() => {
        void Clipboard.SetText(text);
        setCopied(true);
        window.setTimeout(() => setCopied(false), 1500);
      }}
    >
      {copied ? <CheckIcon /> : <CopyIcon />}
    </Action>
  );
}

export function duration(ms: number): string {
  if (ms < 1000) return `${ms}ms`;
  const s = ms / 1000;
  if (s < 60) return `${Number(s.toFixed(1))}s`;
  return `${Math.floor(s / 60)}m${Math.round(s % 60)}s`;
}

/** 1234 -> "1.2k" */
export function compact(n: number): string {
  return n < 1000 ? String(n) : n < 1_000_000 ? `${Number((n / 1000).toFixed(1))}k` : `${Number((n / 1_000_000).toFixed(1))}M`;
}

/** A tool call; expanded, it shows exactly what was asked and sent to the model. */
function ToolCall({ part, running }: { part: ChatPart; running: boolean }) {
  const t = useT();
  const [open, setOpen] = useState(false);
  const asking = part.preview !== undefined && !part.decision && !part.done && running;
  const decision: MessageKey | "" = part.decision === "approved" ? "chat.confirm.approved" : part.decision ? "chat.confirm.declined" : "";
  return (
    <div className={cn("overflow-hidden rounded-lg border border-border/80 bg-card/60 text-xs shadow-2xs", asking && "border-warning/60")}>
      <button className="flex w-full items-center gap-1.5 px-2 py-1.5 text-left hover:bg-accent/50" aria-expanded={open} onClick={() => setOpen(!open)}>
        <ChevronRightIcon className={cn("size-3 shrink-0 transition-transform", open && "rotate-90")} />
        {asking ? (
          <TriangleAlertIcon className="size-3 shrink-0 text-warning" />
        ) : !part.done && running ? (
          <LoaderCircleIcon className="size-3 shrink-0 animate-spin" />
        ) : (
          <WrenchIcon className={cn("size-3 shrink-0", part.failed ? "text-destructive" : "text-muted-foreground")} />
        )}
        <span className="shrink-0 font-mono">{part.tool}</span>
        <span className="min-w-0 flex-1 truncate text-muted-foreground">{summary(part.args ?? "")}</span>
        {decision && <span className={cn("shrink-0", part.decision === "approved" ? "text-success" : "text-muted-foreground")}>{t(decision)}</span>}
        {part.done && <span className="shrink-0 text-muted-foreground tabular-nums">{duration(part.ms ?? 0)}</span>}
      </button>
      {asking && <ConfirmChange part={part} />}
      {open && (
        <div className="flex flex-col gap-1 border-t p-2">
          <div className="text-muted-foreground">{t("chat.toolArgs")}</div>
          <pre className="selectable max-h-72 overflow-auto font-mono whitespace-pre-wrap">{pretty(part.args ?? "")}</pre>
          {part.preview !== undefined && part.decision && (
            <>
              <div className="text-muted-foreground">{t("chat.confirm.preview")}</div>
              <DiffView diff={part.preview} className="max-h-72" />
            </>
          )}
          {part.done && (
            <>
              <div className="text-muted-foreground">{t("chat.toolResult")}</div>
              <pre className={cn("selectable max-h-72 overflow-auto font-mono [font-variant-ligatures:none]", part.failed && "text-destructive")}>{part.result}</pre>
            </>
          )}
        </div>
      )}
    </div>
  );
}

/** Asks the user about one change, showing the server's dry run of it. */
function ConfirmChange({ part }: { part: ChatPart }) {
  const t = useT();
  const { confirm } = useContext(ChatActions)!;
  const [sent, setSent] = useState(false);
  const [error, setError] = useState("");
  const args = parse(part.args ?? "");
  const answer = async (approved: boolean) => {
    setSent(true);
    setError("");
    try {
      await confirm(part.call ?? "", approved);
    } catch (e) {
      setError(errorMessage(e));
      setSent(false);
    }
  };
  return (
    <div className="flex flex-col gap-2 border-t p-2">
      <div>
        {t("chat.confirm.question", { conn: String(args.connection ?? "?") })}
        {part.tool === "theseus_delete" && <span className="font-medium text-destructive"> {t("chat.confirm.delete")}</span>}
        {args.force_conflicts === true && <span className="font-medium text-destructive"> {t("chat.confirm.force")}</span>}
      </div>
      <DiffView diff={part.preview ?? ""} className="max-h-72" />
      {error && <Notice kind="error">{error}</Notice>}
      <div className="flex justify-end gap-2">
        <Button size="xs" variant="outline" disabled={sent} onClick={() => void answer(false)}>
          {t("chat.confirm.decline")}
        </Button>
        <Button size="xs" variant={part.tool === "theseus_delete" ? "destructive" : "default"} disabled={sent} onClick={() => void answer(true)}>
          {t("chat.confirm.apply")}
        </Button>
      </div>
    </div>
  );
}

function parse(args: string): Record<string, unknown> {
  try {
    return JSON.parse(args) as Record<string, unknown>;
  } catch {
    return {};
  }
}

/** The argument values on one line, e.g. "dev pods kube-system". */
function summary(args: string): string {
  return Object.values(parse(args))
    .map((v) => (typeof v === "object" ? JSON.stringify(v) : String(v)))
    .join(" ");
}

/** The arguments one a line; multi-line text such as a manifest stays readable. */
function pretty(args: string): string {
  const lines = Object.entries(parse(args)).map(([k, v]) => `${k}: ${typeof v === "string" ? (v.includes("\n") ? `\n${v}` : v) : JSON.stringify(v)}`);
  return lines.length ? lines.join("\n") : args;
}
