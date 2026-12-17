// Thin wrapper over the generated Wails bindings: re-exports the services and
// models, and adds typed event subscriptions.
import { Events } from "@wailsio/runtime";

export {
  AskpassService,
  BrowseService,
  ConnectionService,
  MCPService,
  RemoteService,
} from "../../bindings/github.com/fqix/kbx/internal/service";
export type {
  AskpassEvent,
  CandidateView,
  Change,
  ContainerInfo,
  EventView,
  LogOptions,
  ObjectRef,
  ResourceType,
  TableRow,
  TableView,
  ConnRef,
  ConnectionView,
  MCPSettings,
  MCPStatus,
  ProgressEvent,
  SaveInput,
  SecretsStatus,
  TestResult,
  TshNode,
} from "../../bindings/github.com/fqix/kbx/internal/service";
export type {
  AuthConfig,
  ClusterAccess,
  ConnPolicy,
  Connection,
  ExecConfig,
  MCPPolicy,
  RemoteKube,
  SSHTarget,
  TshTarget,
} from "../../bindings/github.com/fqix/kbx/internal/model";
export type { ContextInfo } from "../../bindings/github.com/fqix/kbx/internal/agent";

import { KbxAskpass, KbxChanged, KbxLog, KbxProgress } from "../../bindings/events";
import type { AskpassEvent, LogEvent } from "../../bindings/github.com/fqix/kbx/internal/service";

/** Subscribes to progress steps of one operation; returns the unsubscribe function. */
export function onProgress(op: string, cb: (step: string) => void): () => void {
  return Events.On(KbxProgress, (ev) => {
    if (ev.data.op === op) cb(ev.data.step);
  });
}

/** Subscribes to ssh prompts; returns the unsubscribe function. */
export function onAskpass(cb: (req: AskpassEvent) => void): () => void {
  return Events.On(KbxAskpass, (ev) => cb(ev.data));
}

/** Subscribes to change notifications of one watch; ended is true when the server closed it. */
export function onChanged(watch: string, cb: (ended: boolean) => void): () => void {
  return Events.On(KbxChanged, (ev) => {
    if (ev.data.watch === watch) cb(!!ev.data.ended);
  });
}

/** Subscribes to the chunks of one followed log. */
export function onLog(stream: string, cb: (e: LogEvent) => void): () => void {
  return Events.On(KbxLog, (ev) => {
    if (ev.data.stream === stream) cb(ev.data);
  });
}

let opCounter = 0;

/** Returns a new ID that ties progress events to the call that started them. */
export function newOpId(prefix: string): string {
  opCounter += 1;
  return `${prefix}-${Date.now()}-${opCounter}`;
}

/** Extracts a readable message from a rejected binding call. */
export function errorMessage(err: unknown): string {
  if (err instanceof Error) return err.message;
  if (typeof err === "string") return err;
  if (err && typeof err === "object" && "message" in err) return String((err as { message: unknown }).message);
  return String(err);
}
