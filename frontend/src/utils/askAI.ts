// Hands a question to the AI chat from elsewhere in the app: App shows the
// chat, and the chat panel, mounted or not yet, takes the request and opens a
// new chat with the text and attachment in its composer, ready to send.
import type { ChatAttachment } from "@/api";

export type AskAI = { connId: string; text: string; attachment: ChatAttachment };

export const ASK_AI_EVENT = "theseus:ask-ai";

let pending: AskAI | null = null;

export function askAI(a: AskAI) {
  pending = a;
  window.dispatchEvent(new Event(ASK_AI_EVENT));
}

/** Takes the request waiting for the chat panel, if any. */
export function takeAskAI(): AskAI | null {
  const a = pending;
  pending = null;
  return a;
}
