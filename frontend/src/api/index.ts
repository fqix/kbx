// Thin wrapper over the generated Wails bindings: re-exports the services and
// models, and adds typed event subscriptions.
import { Events } from "@wailsio/runtime";

export {
  AppService,
  AskpassService,
  BrowseService,
  ChatService,
  ConnectionService,
  DevService,
  MCPService,
  PluginService,
  UpdateService,
} from "../../bindings/github.com/fqix/theseus/internal/service";
export type {
  AppSettingsView,
  AskpassEvent,
  CandidateView,
  ChatAttachment,
  ChatConfigInput,
  ChatConfigView,
  ChatEvent,
  ChatItem,
  ChatMessage,
  ChatObject,
  ChatPair,
  ChatPart,
  ChatRecord,
  ChatSettingsView,
  ChatSkill,
  ChatSummary,
  ChatTest,
  Change,
  ContainerDir,
  ContainerInfo,
  EventView,
  ExecRequest,
  GPUNode,
  GPUTotal,
  GPUUsage,
  GPUView,
  Health,
  HealthCheck,
  HelmChart,
  HelmRelease,
  HelmReleaseDetail,
  HelmRepo,
  HelmUpgradeRequest,
  LogOptions,
  MetricsRequest,
  MetricsResult,
  ObjectRef,
  ResourceType,
  TableRow,
  TableView,
  DevOptions,
  DevLeftOut,
  DevStatus,
  InterceptOptions,
  InterceptPort,
  InterceptTest,
  InterceptView,
  LocalPort,
  TakenService,
  Diagnosis,
  ConnRef,
  SecretValue,
  ConnectionView,
  Environment,
  MCPClient,
  MCPSettings,
  MCPStatus,
  NodeStats,
  Overview,
  ActionResult,
  CommandResult,
  PastedContext,
  ActionOption,
  PluginAction,
  PluginCommand,
  PluginPage,
  PluginPanel,
  PluginView,
  PortForwardRequest,
  PortForwardView,
  ProgressEvent,
  RelatedGroup,
  SavedForward,
  Revision,
  SaveInput,
  SecretsStatus,
  StatusCount,
  SyncResult,
  TermEvent,
  TestResult,
  TransferStart,
  TransferView,
  Usage,
  UsageList,
  UpdateStatus,
  UsageValue,
  WarningEvent,
  WorkloadLogStatus,
  WorkloadStats,
} from "../../bindings/github.com/fqix/theseus/internal/service";
export type {
  AppSettings,
  AuthConfig,
  ChatConfig,
  ChatSettings,
  ChatTemplate,
  ClusterAccess,
  ConnPolicy,
  Connection,
  ExecConfig,
  MCPPolicy,
  SSHTarget,
} from "../../bindings/github.com/fqix/theseus/internal/model";
export type { Plan as InterceptPlan } from "../../bindings/github.com/fqix/theseus/internal/intercept";
export type { Platform } from "../../bindings/github.com/fqix/theseus/internal/policy";
export type { Model as ChatModel } from "../../bindings/github.com/fqix/theseus/internal/chat";
export type { Hook as HelmHook, Resource as HelmResource } from "../../bindings/github.com/fqix/theseus/internal/helm";
export type { Series as MetricSeries, GPUDevice, GPUPodUsage } from "../../bindings/github.com/fqix/theseus/internal/prom";
export type { GPUNodeResource, GPUPod, HealthProblem, Finding, PodDiagnosis, TaintedDevice } from "../../bindings/github.com/fqix/theseus/internal/kube";

import { TheseusAskpass, TheseusChanged, TheseusChat, TheseusConnections, TheseusDevnetwork, TheseusForwards, TheseusIntercepts, TheseusLog, TheseusPluginProgress, TheseusProgress, TheseusTerm, TheseusTransfers, TheseusUpdate } from "../../bindings/events";
import type { AskpassEvent, ChatEvent, LogEvent, TermEvent, UpdateStatus } from "../../bindings/github.com/fqix/theseus/internal/service";

/** Subscribes to progress steps of one operation; returns the unsubscribe function. */
export function onProgress(op: string, cb: (step: string) => void): () => void {
  return Events.On(TheseusProgress, (ev) => {
    if (ev.data.op === op) cb(ev.data.step);
  });
}

/** Subscribes to ssh prompts; returns the unsubscribe function. */
export function onAskpass(cb: (req: AskpassEvent) => void): () => void {
  return Events.On(TheseusAskpass, (ev) => cb(ev.data));
}

/** Subscribes to change notifications of one watch; ended is true when the server closed it. */
export function onChanged(watch: string, cb: (ended: boolean) => void): () => void {
  return Events.On(TheseusChanged, (ev) => {
    if (ev.data.watch === watch) cb(!!ev.data.ended);
  });
}

/** Subscribes to the chunks of one followed log. */
export function onLog(stream: string, cb: (e: LogEvent) => void): () => void {
  return Events.On(TheseusLog, (ev) => {
    if (ev.data.stream === stream) cb(ev.data);
  });
}

/** Subscribes to the answers of all AI chats. */
export function onChat(cb: (e: ChatEvent) => void): () => void {
  return Events.On(TheseusChat, (ev) => cb(ev.data));
}

/** Subscribes to the output and end of one terminal. */
export function onTerm(stream: string, cb: (e: TermEvent) => void): () => void {
  return Events.On(TheseusTerm, (ev) => {
    if (ev.data.stream === stream) cb(ev.data);
  });
}

/** Subscribes to connection list changes made outside the GUI's calls (a kubeconfig sync). */
export function onConnections(cb: () => void): () => void {
  return Events.On(TheseusConnections, () => cb());
}

/** Subscribes to the progress lines plugins report. */
export function onPluginProgress(cb: (plugin: string, text: string) => void): () => void {
  return Events.On(TheseusPluginProgress, (ev) => cb(ev.data.plugin, ev.data.text));
}

/** Subscribes to changes of the update status. */
export function onUpdate(cb: (s: UpdateStatus) => void): () => void {
  return Events.On(TheseusUpdate, (ev) => cb(ev.data.status));
}

/** Subscribes to changes of the port forward list. */
export function onForwards(cb: () => void): () => void {
  return Events.On(TheseusForwards, () => cb());
}

/** Subscribes to changes of the cluster network that this computer is connected to. */
export function onDevNetwork(cb: () => void): () => void {
  return Events.On(TheseusDevnetwork, () => cb());
}

/** Subscribes to changes of the requests that are sent to this computer. */
export function onIntercepts(cb: () => void): () => void {
  return Events.On(TheseusIntercepts, () => cb());
}

/** Subscribes to changes of the file transfer list, including progress. */
export function onTransfers(cb: () => void): () => void {
  return Events.On(TheseusTransfers, () => cb());
}

let opCounter = 0;

/** Returns a new ID that ties progress events to the call that started them. */
export function newOpId(prefix: string): string {
  opCounter += 1;
  return `${prefix}-${Date.now()}-${opCounter}`;
}

/** Whether a call failed because the cluster could not be reached (unreachableError in browse.go): trying again later may work. */
export function isUnreachable(err: unknown): boolean {
  return !!(err as { cause?: { unreachable?: boolean } } | undefined)?.cause?.unreachable;
}

/** Extracts a readable message from a rejected binding call. */
export function errorMessage(err: unknown): string {
  if (err instanceof Error) return err.message;
  if (typeof err === "string") return err;
  if (err && typeof err === "object" && "message" in err) return String((err as { message: unknown }).message);
  return String(err);
}
