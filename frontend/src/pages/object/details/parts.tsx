// Building blocks of the details panel: sections, label/value rows, badges,
// conditions and links to other objects.
import { useState, type ReactNode } from "react";
import { ChevronDownIcon, ChevronRightIcon } from "lucide-react";
import { Copyable } from "@/components/common/Copy";
import { Badge } from "@/components/ui/badge";
import { useT } from "@/i18n";
import { cn } from "@/utils";
import { kindResource, statusTone, TONE_TEXT, timeWithAge, type ObjectTarget } from "@/utils/k8s";

export type K8sObject = Record<string, any>;

/** Opens another object in the drawer. */
export type OpenFn = (t: ObjectTarget) => void;

export interface DetailProps {
  obj: K8sObject;
  onOpen: OpenFn;
  connId: string;
}

export function Section(props: { title: string; children: ReactNode; aside?: ReactNode; collapsed?: boolean }) {
  const [open, setOpen] = useState(!props.collapsed);
  return (
    <section className="border-b border-border/65 px-4 py-3.5 last:border-b-0">
      <div className="mb-2.5 flex items-center gap-2">
        <button className="flex items-center gap-1 text-[11px] font-semibold tracking-wider text-muted-foreground uppercase transition-colors hover:text-foreground" onClick={() => setOpen((o) => !o)}>
          {open ? <ChevronDownIcon className="size-3" /> : <ChevronRightIcon className="size-3" />}
          {props.title}
        </button>
        <div className="flex-1" />
        {props.aside}
      </div>
      {open && props.children}
    </section>
  );
}

/** Label/value rows; rows with an empty value are left out. */
export function Rows(props: { rows: [string, ReactNode][] }) {
  const rows = props.rows.filter(([, v]) => v !== undefined && v !== null && v !== "" && v !== false && !(Array.isArray(v) && v.length === 0));
  if (rows.length === 0) return null;
  return (
    <dl className="grid grid-cols-[minmax(120px,max-content)_1fr] gap-x-4 gap-y-1.5 text-[13px]">
      {rows.map(([k, v]) => (
        <div key={k} className="contents">
          <dt className="text-muted-foreground">{k}</dt>
          <dd className="selectable min-w-0 break-words">{v}</dd>
        </div>
      ))}
    </dl>
  );
}

export function Mono(props: { children: ReactNode; className?: string }) {
  return <span className={cn("font-mono text-xs [font-variant-ligatures:none]", props.className)}>{props.children}</span>;
}

/** Addresses, each with a button to copy it. */
export function Addresses(props: { values: (string | undefined | null)[] | undefined | null }) {
  return (
    <Mono className="flex flex-wrap gap-x-3">
      {(props.values ?? []).map((v, i) => v && <Copyable key={i} value={v} />)}
    </Mono>
  );
}

/** A status word colored by how it reads, shown as a subtle pill badge. */
export function Status(props: { value: string | undefined | null }) {
  if (!props.value) return null;
  const tone = statusTone(props.value);
  if (tone === "muted") return <span className="text-muted-foreground">{props.value}</span>;
  return (
    <span
      className={cn(
        "inline-flex items-center gap-1.5 rounded-md border px-1.5 py-0.5 text-[11.5px] font-medium",
        tone === "success" && "border-success/20 bg-success/10 text-success",
        tone === "warning" && "border-warning/25 bg-warning/10 text-warning",
        tone === "error" && "border-destructive/20 bg-destructive/10 text-destructive",
        tone === "info" && "border-info/20 bg-info/10 text-info",
      )}
    >
      <span
        className={cn(
          "size-1.5 rounded-full",
          tone === "success" && "bg-success",
          tone === "warning" && "bg-warning",
          tone === "error" && "bg-destructive",
          tone === "info" && "bg-info",
        )}
      />
      {props.value}
    </span>
  );
}

/** key=value badges, as for labels and selectors. */
export function KeyValues(props: { map: Record<string, string> | undefined | null; empty?: string }) {
  const entries = Object.entries(props.map ?? {});
  if (entries.length === 0) return props.empty ? <span className="text-muted-foreground">{props.empty}</span> : null;
  return (
    <div className="flex flex-wrap gap-1">
      {entries.map(([k, v]) => (
        <Badge key={k} variant="secondary" className="max-w-full font-mono font-normal break-all whitespace-normal">
          {k}
          {v !== "" ? `=${v}` : ""}
        </Badge>
      ))}
    </div>
  );
}

/** Long annotation values are folded. */
export function Annotations(props: { map: Record<string, string> | undefined | null }) {
  const entries = Object.entries(props.map ?? {});
  if (entries.length === 0) return null;
  return (
    <div className="flex flex-col gap-1">
      {entries.map(([k, v]) => (
        <Annotation key={k} k={k} v={v} />
      ))}
    </div>
  );
}

function Annotation({ k, v }: { k: string; v: string }) {
  const t = useT();
  const [open, setOpen] = useState(false);
  const long = v.length > 120 || v.includes("\n");
  return (
    <div className="min-w-0 font-mono text-xs [font-variant-ligatures:none]">
      <span className="text-muted-foreground">{k}</span>
      {"="}
      {long && !open ? (
        <button className="text-left break-all" onClick={() => setOpen(true)} title={t("common.showAll")}>
          {v.slice(0, 120)}… <span className="text-info">{t("object.details.more")}</span>
        </button>
      ) : (
        <span className="break-all whitespace-pre-wrap">{v}</span>
      )}
    </div>
  );
}

/** A link that opens an object in the drawer. */
export function ObjectLink(props: { target: ObjectTarget; onOpen: OpenFn; children?: ReactNode }) {
  return (
    <button className="text-left font-medium text-primary hover:underline" onClick={() => props.onOpen(props.target)}>
      {props.children ?? props.target.name}
    </button>
  );
}

/** A link to an object named by apiVersion and kind, such as an owner reference. */
export function RefLink(props: { apiVersion?: string; kind: string; name: string; namespace?: string; onOpen: OpenFn }) {
  return (
    <span>
      <span className="text-muted-foreground">{props.kind} </span>
      <ObjectLink
        onOpen={props.onOpen}
        target={{ resource: kindResource(props.apiVersion, props.kind), kind: props.kind, namespace: props.namespace ?? "", name: props.name }}
      />
    </span>
  );
}

export function Conditions(props: { conditions: K8sObject[] | undefined | null }) {
  const t = useT();
  const conds = props.conditions ?? [];
  if (conds.length === 0) return null;
  return (
    <table className="w-full text-sm">
      <thead className="text-left text-xs text-muted-foreground">
        <tr>
          <th className="py-1 pr-3 font-medium">{t("common.type")}</th>
          <th className="py-1 pr-3 font-medium">{t("common.status")}</th>
          <th className="py-1 pr-3 font-medium">{t("common.reason")}</th>
          <th className="py-1 font-medium">{t("common.message")}</th>
        </tr>
      </thead>
      <tbody>
        {conds.map((c, i) => (
          <tr key={i} className="border-t border-border/60 align-top">
            <td className="py-1 pr-3 whitespace-nowrap">{c.type}</td>
            <td className="py-1 pr-3">
              <ConditionStatus type={c.type} status={c.status} />
            </td>
            <td className="py-1 pr-3 whitespace-nowrap text-muted-foreground">{c.reason}</td>
            <td className="selectable py-1 text-xs break-words" title={c.lastTransitionTime ? t("object.details.since", { time: timeWithAge(c.lastTransitionTime) }) : undefined}>
              {c.message}
            </td>
          </tr>
        ))}
      </tbody>
    </table>
  );
}

// Node pressure conditions are healthy when False.
const NEGATIVE = new Set(["MemoryPressure", "DiskPressure", "PIDPressure", "NetworkUnavailable", "ReplicaFailure", "Failed", "Stalled"]);

function ConditionStatus({ type, status }: { type: string; status: string }) {
  const good = NEGATIVE.has(type) ? status === "False" : status === "True";
  return <span className={cn("font-medium", status === "Unknown" ? "text-muted-foreground" : good ? "text-success" : "text-warning")}>{status}</span>;
}

/** A small table of strings. */
/** The effect of a device taint: None only informs, the others keep pods away. */
export function TaintEffect({ effect }: { effect: string }) {
  const blocks = effect === "NoSchedule" || effect === "NoExecute";
  return <span className={cn("text-xs font-medium", blocks ? TONE_TEXT.error : TONE_TEXT.muted)}>{effect}</span>;
}

export function MiniTable(props: { head: string[]; rows: ReactNode[][]; className?: string }) {
  if (props.rows.length === 0) return null;
  return (
    <table className={cn("w-full text-sm", props.className)}>
      <thead className="text-left text-xs text-muted-foreground">
        <tr>
          {props.head.map((h) => (
            <th key={h} className="py-1 pr-3 font-medium whitespace-nowrap">
              {h}
            </th>
          ))}
        </tr>
      </thead>
      <tbody>
        {props.rows.map((r, i) => (
          <tr key={i} className="border-t border-border/60 align-top">
            {r.map((c, j) => (
              <td key={j} className="selectable py-1 pr-3 break-words">
                {c}
              </td>
            ))}
          </tr>
        ))}
      </tbody>
    </table>
  );
}

/** "a, b, c" or nothing. */
export function list(items: (string | undefined | null)[] | undefined | null): string {
  return (items ?? []).filter(Boolean).join(", ");
}

/** Renders a resource list such as {cpu: "100m", memory: "64Mi"}. */
export function quantities(map: Record<string, string> | undefined | null): string {
  return Object.entries(map ?? {})
    .map(([k, v]) => `${k}: ${v}`)
    .join(", ");
}

/** Any JSON value as nested label/value rows, for kinds without their own details. */
export function ValueTree({ value }: { value: unknown }) {
  if (value === null || value === undefined) return <span className="text-muted-foreground">null</span>;
  if (typeof value !== "object") return <Mono className="break-all">{String(value)}</Mono>;
  if (Array.isArray(value)) {
    if (value.length === 0) return <span className="text-muted-foreground">[]</span>;
    if (value.every((v) => v === null || typeof v !== "object")) return <Mono className="break-all">{value.map(String).join(", ")}</Mono>;
    return (
      <div className="flex flex-col gap-1.5">
        {value.map((v, i) => (
          <div key={i} className="border-l-2 pl-2">
            <ValueTree value={v} />
          </div>
        ))}
      </div>
    );
  }
  const entries = Object.entries(value as Record<string, unknown>);
  if (entries.length === 0) return <span className="text-muted-foreground">{"{}"}</span>;
  return (
    <dl className="grid grid-cols-[minmax(90px,max-content)_1fr] gap-x-3 gap-y-1 text-sm">
      {entries.map(([k, v]) => (
        <div key={k} className="contents">
          <dt className="text-muted-foreground">{k}</dt>
          <dd className="selectable min-w-0 break-words">
            <ValueTree value={v} />
          </dd>
        </div>
      ))}
    </dl>
  );
}
