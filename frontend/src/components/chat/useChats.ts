// The state of the AI chats: the one shown and the others that still answer.
// The backend runs and saves them; this follows its events.
import { useEffect, useReducer, useRef } from "react";
import { ChatService, errorMessage, newOpId, onChat, type ChatEvent, type ChatItem, type ChatMessage, type ChatPart, type ChatRecord } from "@/api";

export type Chat = {
  id: string;
  title: string;
  items: ChatItem[];
  seq: number; // of the last event applied
  connId?: string;
  templates: string[];
  skills: string[];
  queue: ChatMessage[]; // to be sent when the answer ends
  held: boolean; // the last answer did not succeed, so the queue waits for the user
};

const MAX_KEPT = 12;

export function isRunning(c: Chat): boolean {
  return !!c.items[c.items.length - 1]?.running;
}

/** A change waits for the user's confirmation. */
export function isWaiting(c: Chat): boolean {
  const last = c.items[c.items.length - 1];
  return !!last?.running && !!last.parts?.some((p) => p.preview !== undefined && !p.decision && !p.done);
}

/** Adds an event to the running answer, the last item (as transcript.apply does in Go). */
function applyEvent(items: ChatItem[], e: ChatEvent): ChatItem[] {
  const last = items[items.length - 1];
  if (last?.role !== "assistant") return items;
  const withLast = (p: Partial<ChatItem>) => [...items.slice(0, -1), { ...last, ...p }];
  const parts = [...(last.parts ?? [])];
  const change = (p: Partial<ChatPart>) => {
    const i = parts.findIndex((x) => x.tool && x.call === e.call);
    if (i >= 0) parts[i] = { ...parts[i], ...p };
  };
  const tail = parts[parts.length - 1];
  const text = e.text ?? "";
  switch (e.type) {
    case "end":
      return withLast({ running: false, ms: e.ms, error: text || undefined });
    case "truncated":
      return withLast({ running: false, ms: e.ms, truncated: true });
    case "stopped":
      return withLast({ running: false, ms: e.ms, stopped: true });
    case "usage":
      return withLast({ input: e.input, output: e.output });
    case "text":
      if (tail?.text) parts[parts.length - 1] = { ...tail, text: tail.text + text };
      else parts.push({ text });
      break;
    case "reasoning":
      if (tail?.reasoning) parts[parts.length - 1] = { ...tail, reasoning: tail.reasoning + text };
      else parts.push({ reasoning: text });
      break;
    case "compacted":
      parts.push({ compacted: true });
      break;
    case "tool_call":
      parts.push({ call: e.call, tool: e.tool, args: text });
      break;
    case "confirm":
      change({ preview: text });
      break;
    case "decision":
      change({ decision: text });
      break;
    case "tool_result":
      change({ result: text, done: true, failed: e.error, ms: e.ms });
      break;
  }
  return withLast({ parts });
}

const fresh = (id = newOpId("chat")): Chat => ({ id, title: "", items: [], seq: 0, templates: [], skills: [], queue: [], held: false });

function fromRecord(r: ChatRecord): Chat {
  return { ...fresh(r.id), title: r.title, items: r.items ?? [], seq: r.seq, connId: r.conn_id, templates: r.templates ?? [], skills: r.skills ?? [] };
}

function titleOf(m: ChatMessage): string {
  const text = m.text.trim() || m.attachments?.[0]?.name || "";
  return Array.from(text.split(/\s+/).join(" ")).slice(0, 60).join("");
}

/** model answers the messages sent next; onError reports a queued one that could not be sent. */
export function useChats(model: string, onError: (text: string) => void) {
  const [, render] = useReducer((n: number) => n + 1, 0);
  const chats = useRef<Map<string, Chat>>(null!);
  const current = useRef("");
  if (!chats.current) {
    const first = fresh();
    chats.current = new Map([[first.id, first]]);
    current.current = first.id;
  }
  const opening = useRef(new Map<string, ChatEvent[]>()); // events of chats being opened
  const report = useRef(onError);
  report.current = onError;
  const answering = useRef(model);
  answering.current = model;

  const update = (id: string, p: Partial<Chat>) => {
    const c = chats.current.get(id);
    if (!c) return;
    chats.current.set(id, { ...c, ...p });
    render();
  };
  const show = (c: Chat) => {
    chats.current.set(c.id, c);
    current.current = c.id;
    for (const [id, o] of chats.current) {
      if (chats.current.size <= MAX_KEPT) break;
      if (id !== c.id && !isRunning(o) && o.queue.length === 0) chats.current.delete(id); // the backend has it
    }
    render();
  };

  /** Sends a message now; returns why it could not be sent, or "". */
  const deliver = async (m: ChatMessage): Promise<string> => {
    const before = chats.current.get(m.chat);
    if (!before) return "";
    const at = new Date().toISOString();
    const kept = typeof m.replace === "number" ? before.items.slice(0, m.replace) : before.items;
    update(m.chat, {
      title: before.title || titleOf(m),
      items: [...kept, { role: "user", text: m.text, attachments: m.attachments, at }, { role: "assistant", running: true, at, model: answering.current }],
      held: false,
      connId: m.conn_id,
      templates: m.templates ?? [],
      skills: m.skills ?? [],
    });
    try {
      await ChatService.Send(m);
      return "";
    } catch (e) {
      // nothing was sent, so no event ends it
      update(m.chat, { items: before.items, title: before.title });
      return errorMessage(e);
    }
  };
  const next = async (id: string) => {
    const c = chats.current.get(id);
    if (!c || !c.queue.length || isRunning(c)) return;
    const [m, ...rest] = c.queue;
    update(id, { queue: rest });
    const error = await deliver(m);
    if (error) {
      update(id, { queue: [m, ...(chats.current.get(id)?.queue ?? [])], held: true });
      report.current(error);
    }
  };
  const receive = useRef((_: ChatEvent) => {});
  receive.current = (e) => {
    opening.current.get(e.chat)?.push(e);
    const c = chats.current.get(e.chat);
    if (!c || e.seq <= c.seq) return;
    const ended = e.type === "end" || e.type === "stopped" || e.type === "truncated";
    const well = e.type === "end" && !e.text;
    update(e.chat, { items: applyEvent(c.items, e), seq: e.seq, ...(ended && { held: !well && c.queue.length > 0 }) });
    if (well) void next(e.chat);
  };
  useEffect(() => onChat((e) => receive.current(e)), []);

  const chat = chats.current.get(current.current)!;
  return {
    chat,
    live: [...chats.current.values()].filter((c) => c.items.length > 0),
    create: () => show(fresh()),
    open: async (id: string): Promise<Chat> => {
      const known = chats.current.get(id);
      if (known) {
        show(known);
        return known;
      }
      opening.current.set(id, []);
      try {
        let c = fromRecord(await ChatService.Open(id));
        for (const e of opening.current.get(id) ?? []) if (e.seq > c.seq) c = { ...c, items: applyEvent(c.items, e), seq: e.seq };
        show(c);
        return c;
      } finally {
        opening.current.delete(id);
      }
    },
    /** Sends a message, or queues it behind the running answer. */
    send: async (m: ChatMessage): Promise<string> => {
      const c = chats.current.get(m.chat);
      if (!c) return "";
      if (isRunning(c)) {
        update(c.id, { queue: [...c.queue, m] });
        return "";
      }
      return deliver(m);
    },
    sendQueued: () => void next(current.current),
    dropQueued: (i: number) => update(current.current, { queue: chats.current.get(current.current)!.queue.filter((_, j) => j !== i) }),
    rename: async (id: string, title: string) => {
      await ChatService.Rename(id, title);
      update(id, { title });
    },
    remove: async (id: string) => {
      await ChatService.Delete(id);
      chats.current.delete(id);
      if (id === current.current) show(fresh());
      else render();
    },
  };
}
