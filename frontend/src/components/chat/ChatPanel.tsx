// The AI chat, docked to the right of the main area or in its place. It stays
// mounted while hidden, so answers keep arriving and the chat is there when
// shown again. The backend runs and saves chats; assistant-ui renders them.
import { useEffect, useMemo, useRef, useState, type PointerEvent as ReactPointerEvent } from "react";
import { AssistantRuntimeProvider, ThreadPrimitive, useExternalStoreRuntime, type ThreadMessageLike } from "@assistant-ui/react";
import { FileDownIcon, Maximize2Icon, MessageSquarePlusIcon, Minimize2Icon, Trash2Icon, XIcon } from "lucide-react";
import { ChatService, errorMessage, type ChatAttachment, type ChatItem, type ConnectionView } from "@/api";
import { ChatComposer, type ExecuteState } from "@/components/chat/ChatComposer";
import { ChatHistory } from "@/components/chat/ChatHistory";
import { ChatActions, ChatThread, type ChatActionSet } from "@/components/chat/ChatThread";
import { isRunning, useChats, type Chat } from "@/components/chat/useChats";
import { Notice } from "@/components/common";
import { ManifestContext } from "@/components/common/Markdown";
import { Button } from "@/components/ui/button";
import { Dialog, DialogContent, DialogDescription, DialogFooter, DialogHeader, DialogTitle } from "@/components/ui/dialog";
import { Tip } from "@/components/ui/tooltip";
import { useLoad } from "@/hooks";
import { useT } from "@/i18n";
import { cn } from "@/utils";
import { connLabel, isReadOnly } from "@/utils/connection";

const WIDTH_KEY = "theseus.chat.width";
const MIN_WIDTH = 340;
const MAIN_MIN_WIDTH = 360; // left for the main area while resizing

type Row = { id: string; index: number; item: ChatItem };

/** The messages read their ChatItem from metadata, which has more than assistant-ui's parts. */
function convert({ id, index, item }: Row): ThreadMessageLike {
  const text = item.role === "user" ? (item.text ?? "") : (item.parts ?? []).map((p) => p.text ?? "").join("");
  return { id, role: item.role === "user" ? "user" : "assistant", content: [{ type: "text", text }], metadata: { custom: { item, index } } };
}

export function ChatPanel(props: {
  open: boolean;
  maximized: boolean;
  connections: ConnectionView[];
  selected?: ConnectionView; // the connection the user is looking at
  settingsRev: number; // changes when settings were saved
  onToggleMaximized: () => void;
  onClose: () => void;
  onSettings: () => void;
  onCreateResource: (conn: ConnectionView, manifest: string) => void;
}) {
  const t = useT();
  const [modelRev, setModelRev] = useState(0);
  const rev = props.settingsRev;
  const settings = useLoad(() => ChatService.Settings());
  const { reload } = settings;
  useEffect(() => void reload(), [rev, modelRev, reload]);

  const [notice, setNotice] = useState<{ kind: "error" | "info"; text: string } | null>(null);
  const fail = (text: string) => setNotice(text ? { kind: "error", text } : null);
  const activeConfig = settings.data?.configs?.find((c) => c.id === settings.data?.active);
  const chats = useChats(activeConfig?.model ?? "", fail);
  const { chat } = chats;
  const running = isRunning(chat);

  // what the next message is sent with
  const [execute, setExecute] = useState(false);
  const [pinnedId, setPinnedId] = useState<string | null>(null);
  const [templates, setTemplates] = useState<string[]>([]);
  const [skills, setSkills] = useState<string[]>([]);
  const [attachments, setAttachments] = useState<ChatAttachment[]>([]);
  const [allowing, setAllowing] = useState<{ conn: ConnectionView; write: boolean } | null>(null); // asks to let the chat read or change it
  const [deleting, setDeleting] = useState<{ id: string; title: string } | null>(null);

  const cfg = settings.data?.settings;
  const allowed = cfg?.allowed_connections ?? [];
  const exposed = props.connections.filter((c) => allowed.includes(c.id));
  const pinned = exposed.find((c) => c.id === pinnedId);
  const selected = props.selected && allowed.includes(props.selected.id) ? props.selected : undefined;
  const target = { conn: pinned ?? selected, pinned: !!pinned };
  const active = activeConfig;
  const ready = !!active?.ready;
  const writable = cfg?.writable_connections ?? [];
  const canExecute: ExecuteState = !target.conn ? (writable.length ? "yes" : "noConnection") : target.conn.production ? "production" : isReadOnly(target.conn) ? "readOnly" : writable.includes(target.conn.id) ? "yes" : "ask";
  useEffect(() => {
    if (canExecute !== "yes") setExecute(false);
  }, [canExecute]);

  /** Sets the composer up for a chat, which starts in plan mode. */
  const enter = (c?: Chat) => {
    setExecute(false);
    setNotice(null);
    if (c) setPinnedId(c.connId ?? null); // a new chat keeps the connection
    setTemplates(c?.templates ?? []);
    setSkills(c?.skills ?? []);
  };
  const newChat = () => {
    chats.create();
    enter();
  };
  const openChat = async (id: string) => {
    if (id === chat.id) return;
    try {
      enter(await chats.open(id));
    } catch (e) {
      fail(errorMessage(e));
    }
  };

  // the latest chat comes back when Theseus starts, if the user wants that
  const restored = useRef(false);
  useEffect(() => {
    if (!cfg || restored.current) return;
    restored.current = true;
    if (!cfg.restore_last || chat.items.length) return;
    ChatService.History()
      .then((list) => {
        const latest = [...(list ?? [])].sort((a, b) => b.updated.localeCompare(a.updated))[0];
        if (latest) void openChat(latest.id);
      })
      .catch((e) => fail(errorMessage(e)));
  }, [cfg]); // eslint-disable-line react-hooks/exhaustive-deps -- once, when the settings are known

  const send = async (text: string, files: ChatAttachment[], replace?: number) => {
    setNotice(null);
    const error = await chats.send({ chat: chat.id, conn_id: target.conn?.id, execute, text, attachments: files, templates, skills, replace });
    if (error) fail(error);
    return !error;
  };

  const rows = useMemo<Row[]>(() => chat.items.map((item, index) => ({ id: `${chat.id}:${index}`, index, item })), [chat.items, chat.id]);
  const runtime = useExternalStoreRuntime<Row>({
    messages: rows,
    convertMessage: convert,
    isRunning: running,
    onNew: async () => {}, // the composer sends by itself, as messages can be queued
    onCancel: () => ChatService.Stop(chat.id),
  });

  const setActive = async (id: string, model: string, effort: string) => {
    try {
      await ChatService.SetActive(id, model, effort);
      setModelRev((r) => r + 1);
    } catch (e) {
      fail(errorMessage(e));
    }
  };
  const allow = async (c: ConnectionView, write: boolean) => {
    setAllowing(null);
    try {
      const now = (await ChatService.Settings()).settings;
      const key = write ? "writable_connections" : "allowed_connections";
      await ChatService.SaveSettings({ ...now, [key]: [...(now[key] ?? []), c.id] });
      await reload();
      if (write) setExecute(true);
      else setPinnedId(c.id);
    } catch (e) {
      fail(errorMessage(e));
    }
  };
  const exportChat = async (index: number | null) => {
    try {
      const path = await ChatService.Export(chat.id, index, t(index === null ? "chat.export" : "chat.exportAnswer"));
      if (path) setNotice({ kind: "info", text: t("chat.exported", { path }) });
    } catch (e) {
      fail(errorMessage(e));
    }
  };
  const remove = async (id: string) => {
    setDeleting(null);
    try {
      await chats.remove(id);
      if (id === chat.id) enter();
    } catch (e) {
      fail(errorMessage(e));
    }
  };
  const actions: ChatActionSet = {
    running,
    ready,
    ask: (text) => void send(text, []),
    resend: (index, text) => void send(text, chat.items[index]?.attachments ?? [], index),
    confirm: (call, ok) => ChatService.Confirm(chat.id, call, ok),
    exportAnswer: (index) => void exportChat(index),
  };
  const createIn = target.conn ?? props.selected;

  const [width, setWidth] = useState(() => Number(localStorage.getItem(WIDTH_KEY)) || 420);
  const panel = useRef<HTMLElement>(null);
  const startResize = (e: ReactPointerEvent) => {
    e.preventDefault();
    const right = panel.current?.getBoundingClientRect().right ?? window.innerWidth;
    const main = panel.current?.previousElementSibling;
    const max = Math.max(right - (main?.getBoundingClientRect().left ?? 0) - MAIN_MIN_WIDTH, MIN_WIDTH);
    let last = width;
    const move = (ev: PointerEvent) => {
      last = Math.round(Math.min(Math.max(right - ev.clientX, MIN_WIDTH), max));
      setWidth(last);
    };
    const up = () => {
      window.removeEventListener("pointermove", move);
      window.removeEventListener("pointerup", up);
      localStorage.setItem(WIDTH_KEY, String(last));
    };
    window.addEventListener("pointermove", move);
    window.addEventListener("pointerup", up);
  };

  const empty = chat.items.length === 0;
  const hidden = !pinned && props.selected && !selected ? props.selected : undefined;
  return (
    <AssistantRuntimeProvider runtime={runtime}>
      <ChatActions.Provider value={actions}>
        <ThreadPrimitive.Root asChild>
          <aside
            ref={panel}
            hidden={!props.open}
            className={cn(
              "relative min-w-0 flex-col border-l border-border/80 bg-card/40",
              props.open && "flex",
              props.maximized ? "flex-1" : "max-w-[60%] shrink-0",
            )}
            style={props.maximized ? undefined : { width }}
          >
            {!props.maximized && (
              <div
                className="absolute inset-y-0 -left-0.5 z-30 w-1.5 cursor-col-resize transition-colors hover:bg-primary/35"
                onPointerDown={startResize}
              />
            )}
            <div className="flex h-10 shrink-0 items-center gap-0.5 border-b border-border/75 bg-muted/25 pr-1.5 pl-3">
              <span className="mr-1.5 size-2 shrink-0 rounded-full bg-primary/80" />
              <span className="min-w-0 flex-1 truncate text-[13px] font-semibold tracking-tight" title={chat.title}>
                {chat.title || t("chat.newChat")}
              </span>
              <HeaderButton label={t("chat.export")} disabled={empty || running} onClick={() => void exportChat(null)}>
                <FileDownIcon />
              </HeaderButton>
              <HeaderButton label={t("chat.newChat")} disabled={empty} onClick={newChat}>
                <MessageSquarePlusIcon />
              </HeaderButton>
              <ChatHistory current={chat.id} live={chats.live} onOpen={(id) => void openChat(id)} onRename={chats.rename} onDelete={setDeleting} />
              <HeaderButton label={t("chat.delete.button")} disabled={empty} onClick={() => setDeleting(chat)}>
                <Trash2Icon />
              </HeaderButton>
              <HeaderButton label={t(props.maximized ? "chat.restore" : "chat.maximize")} onClick={props.onToggleMaximized}>
                {props.maximized ? <Minimize2Icon /> : <Maximize2Icon />}
              </HeaderButton>
              <HeaderButton label={t("common.close")} onClick={props.onClose}>
                <XIcon />
              </HeaderButton>
            </div>

            <ManifestContext.Provider value={createIn ? (yaml) => props.onCreateResource(createIn, yaml) : null}>
              <ChatThread id={chat.id} />
            </ManifestContext.Provider>

            <div className="flex shrink-0 flex-col gap-2 border-t border-border/75 bg-muted/15 p-2.5">
              {settings.error && <Notice kind="error">{settings.error}</Notice>}
              {notice && <Notice kind={notice.kind}>{notice.text}</Notice>}
              {settings.data && !ready ? (
                <Hint text={t("chat.notConfigured")} action={t("chat.openSettings")} onClick={props.onSettings} />
              ) : (
                hidden && <Hint text={t("chat.notExposed", { name: hidden.name })} action={t("chat.allow.action")} onClick={() => setAllowing({ conn: hidden, write: false })} />
              )}
              {settings.data && (
                <ChatComposer
                  open={props.open}
                  settings={settings.data}
                  active={active}
                  settingsRev={rev}
                  running={running}
                  queue={chat.queue}
                  held={chat.held}
                  execute={execute}
                  target={target}
                  connections={props.connections}
                  allowed={allowed}
                  attachments={attachments}
                  templates={templates}
                  skills={skills}
                  onSend={send}
                  onSendQueued={chats.sendQueued}
                  onDropQueued={chats.dropQueued}
                  onAttachments={setAttachments}
                  onTemplates={setTemplates}
                  onSkills={setSkills}
                  onExecute={(on) => (on && canExecute === "ask" && target.conn ? setAllowing({ conn: target.conn, write: true }) : setExecute(on))}
                  onPin={setPinnedId}
                  onAllow={(conn) => setAllowing({ conn, write: false })}
                  canExecute={canExecute}
                  onActive={(id, model, effort) => void setActive(id, model, effort)}
                  onError={fail}
                  onSettings={props.onSettings}
                />
              )}
            </div>
          </aside>
        </ThreadPrimitive.Root>
      </ChatActions.Provider>
      {allowing && (
        <Dialog open onOpenChange={(o) => !o && setAllowing(null)}>
          <DialogContent showClose={false}>
            <DialogHeader>
              <DialogTitle>{t(allowing.write ? "chat.allow.writeTitle" : "chat.allow.title", { name: connLabel(allowing.conn) })}</DialogTitle>
              <DialogDescription>{t(allowing.write ? "chat.allow.writeDescription" : "chat.allow.description", { service: active?.name ?? t("chat.models.service") })}</DialogDescription>
            </DialogHeader>
            {allowing.conn.production && <Notice kind="warning">{t("chat.allow.production")}</Notice>}
            <DialogFooter>
              <Button variant="outline" onClick={() => setAllowing(null)}>
                {t("common.cancel")}
              </Button>
              <Button onClick={() => void allow(allowing.conn, allowing.write)}>{t(allowing.write ? "chat.allow.writeConfirm" : "chat.allow.confirm")}</Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}
      {deleting && (
        <Dialog open onOpenChange={(o) => !o && setDeleting(null)}>
          <DialogContent showClose={false}>
            <DialogHeader>
              <DialogTitle>{t("chat.delete.title")}</DialogTitle>
              <DialogDescription>{t("chat.delete.description", { title: deleting.title })}</DialogDescription>
            </DialogHeader>
            <DialogFooter>
              <Button variant="outline" onClick={() => setDeleting(null)}>
                {t("common.cancel")}
              </Button>
              <Button variant="destructive" onClick={() => void remove(deleting.id)}>
                {t("common.delete")}
              </Button>
            </DialogFooter>
          </DialogContent>
        </Dialog>
      )}
    </AssistantRuntimeProvider>
  );
}

function HeaderButton({ label, children, ...rest }: { label: string } & React.ComponentProps<"button">) {
  return (
    <Tip label={label}>
      <Button variant="ghost" size="icon-sm" aria-label={label} {...rest}>
        {children}
      </Button>
    </Tip>
  );
}

function Hint(props: { text: string; action: string; onClick: () => void }) {
  return (
    <p className="px-1 text-xs text-muted-foreground">
      {props.text}{" "}
      <button className="text-info hover:underline" onClick={props.onClick}>
        {props.action}
      </button>
    </p>
  );
}
