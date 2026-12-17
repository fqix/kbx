// Details of configuration and policy objects: ConfigMaps and Secrets (values
// stay masked), autoscalers, quotas, limit ranges, disruption budgets and
// priority classes.
import { useState, type ReactNode } from "react";
import { kindResource } from "@/utils/k8s";
import { labelSelectorText } from "./network";
import { Conditions, list, MiniTable, Mono, ObjectLink, Rows, Section, type DetailProps, type K8sObject } from "./parts";

export function ConfigMapDetails({ obj }: DetailProps) {
  const data: Record<string, string> = obj.data ?? {};
  const binary: Record<string, string> = obj.binaryData ?? {};
  const keys = Object.keys(data);
  return (
    <Section title={`Data (${keys.length + Object.keys(binary).length})`}>
      <div className="flex flex-col gap-2">
        {keys.map((k) => (
          <DataValue key={k} name={k} value={data[k]} />
        ))}
        {Object.entries(binary).map(([k, v]) => (
          <div key={k} className="text-sm">
            <span className="font-medium">{k}</span> <span className="text-muted-foreground">binary, {Math.floor((v.length * 3) / 4)} bytes</span>
          </div>
        ))}
        {keys.length === 0 && Object.keys(binary).length === 0 && <p className="text-sm text-muted-foreground">No data.</p>}
      </div>
    </Section>
  );
}

function DataValue({ name, value }: { name: string; value: string }) {
  const [open, setOpen] = useState(value.length <= 400);
  return (
    <div className="min-w-0">
      <div className="mb-1 flex items-center gap-2 text-sm">
        <span className="font-medium">{name}</span>
        <span className="text-xs text-muted-foreground">{value.length} chars</span>
        {!open && (
          <button className="text-xs text-info hover:underline" onClick={() => setOpen(true)}>
            show
          </button>
        )}
      </div>
      {open && <pre className="selectable max-h-80 overflow-auto rounded-md bg-muted/40 px-3 py-2 font-mono text-xs whitespace-pre-wrap [font-variant-ligatures:none]">{value}</pre>}
    </div>
  );
}

export function SecretDetails({ obj }: DetailProps) {
  const data: Record<string, string> = obj.data ?? {};
  const keys = Object.keys(data);
  return (
    <>
      <Section title="Secret">
        <Rows rows={[["Type", obj.type ?? "Opaque"], ["Immutable", obj.immutable ? "yes" : ""]]} />
      </Section>
      <Section title={`Data (${keys.length})`}>
        {keys.length === 0 ? (
          <p className="text-sm text-muted-foreground">No data.</p>
        ) : (
          <Rows rows={keys.map((k) => [k, <Mono className="text-muted-foreground">{data[k]}</Mono>])} />
        )}
        <p className="mt-2 text-xs text-muted-foreground">Values are masked; the YAML tab can show them.</p>
      </Section>
    </>
  );
}

/** One autoscaling/v2 metric source as "resource cpu: 50% utilization". */
function metricText(m: K8sObject | undefined, current: boolean): string {
  if (!m) return "";
  const src = m.resource ?? m.containerResource ?? m.pods ?? m.object ?? m.external ?? {};
  const name = src.name ?? src.metric?.name ?? "";
  const t = current ? src.current : src.target;
  if (!t) return name;
  const value =
    t.averageUtilization !== undefined
      ? `${t.averageUtilization}%`
      : t.averageValue !== undefined
        ? `${t.averageValue} avg`
        : t.value !== undefined
          ? `${t.value}`
          : "";
  return current ? value : `${m.type?.toLowerCase() ?? ""} ${name}${src.container ? ` (${src.container})` : ""}: ${value}`;
}

export function HPADetails({ obj, onOpen }: DetailProps) {
  const spec = obj.spec ?? {};
  const st = obj.status ?? {};
  const target = spec.scaleTargetRef;
  const metrics: K8sObject[] = spec.metrics ?? [];
  const currents: K8sObject[] = st.currentMetrics ?? [];
  return (
    <>
      <Section title="HorizontalPodAutoscaler">
        <Rows
          rows={[
            [
              "Target",
              target && (
                <span>
                  <span className="text-muted-foreground">{target.kind} </span>
                  <ObjectLink
                    target={{ resource: kindResource(target.apiVersion, target.kind), kind: target.kind, namespace: obj.metadata?.namespace ?? "", name: target.name }}
                    onOpen={onOpen}
                  />
                </span>
              ),
            ],
            ["Replicas", `${st.currentReplicas ?? 0} current, ${st.desiredReplicas ?? 0} desired (min ${spec.minReplicas ?? 1}, max ${spec.maxReplicas})`],
            ["Last scaled", st.lastScaleTime && new Date(st.lastScaleTime).toLocaleString()],
          ]}
        />
      </Section>
      {metrics.length > 0 && (
        <Section title="Metrics">
          <MiniTable head={["Metric", "Current"]} rows={metrics.map((m, i) => [metricText(m, false), metricText(currents[i], true) || "unknown"])} />
        </Section>
      )}
      <Section title="Conditions">
        <Conditions conditions={st.conditions} />
      </Section>
    </>
  );
}

export function ResourceQuotaDetails({ obj }: DetailProps) {
  const hard: Record<string, string> = obj.status?.hard ?? obj.spec?.hard ?? {};
  const used: Record<string, string> = obj.status?.used ?? {};
  return (
    <>
      <Section title="Quota">
        <MiniTable head={["Resource", "Used", "Hard"]} rows={Object.keys(hard).map((k) => [k, used[k] ?? "0", hard[k]])} />
      </Section>
      {(obj.spec?.scopes?.length > 0 || obj.spec?.scopeSelector) && (
        <Section title="Scopes">
          <Rows
            rows={[
              ["Scopes", list(obj.spec.scopes)],
              [
                "Scope selector",
                list(((obj.spec.scopeSelector?.matchExpressions ?? []) as K8sObject[]).map((e) => `${e.scopeName} ${e.operator} ${list(e.values)}`)),
              ],
            ]}
          />
        </Section>
      )}
    </>
  );
}

export function LimitRangeDetails({ obj }: DetailProps) {
  const rows: ReactNode[][] = [];
  for (const l of (obj.spec?.limits ?? []) as K8sObject[]) {
    const names = new Set([
      ...Object.keys(l.min ?? {}),
      ...Object.keys(l.max ?? {}),
      ...Object.keys(l.default ?? {}),
      ...Object.keys(l.defaultRequest ?? {}),
      ...Object.keys(l.maxLimitRequestRatio ?? {}),
    ]);
    for (const r of names) {
      rows.push([l.type, r, l.min?.[r] ?? "", l.max?.[r] ?? "", l.defaultRequest?.[r] ?? "", l.default?.[r] ?? "", l.maxLimitRequestRatio?.[r] ?? ""]);
    }
  }
  return (
    <Section title="Limits">
      <MiniTable head={["Type", "Resource", "Min", "Max", "Default request", "Default limit", "Max ratio"]} rows={rows} />
    </Section>
  );
}

export function PDBDetails({ obj }: DetailProps) {
  const spec = obj.spec ?? {};
  const st = obj.status ?? {};
  return (
    <>
      <Section title="PodDisruptionBudget">
        <Rows
          rows={[
            ["Selector", <Mono>{spec.selector ? labelSelectorText(spec.selector) || "all pods in the namespace" : "none"}</Mono>],
            ["Min available", spec.minAvailable],
            ["Max unavailable", spec.maxUnavailable],
            ["Pods", `${st.currentHealthy ?? 0} healthy of ${st.expectedPods ?? 0}, ${st.desiredHealthy ?? 0} needed`],
            ["Disruptions allowed", <span className={(st.disruptionsAllowed ?? 0) > 0 ? "text-success" : "text-warning"}>{st.disruptionsAllowed ?? 0}</span>],
            ["Unhealthy pod eviction", spec.unhealthyPodEvictionPolicy],
          ]}
        />
      </Section>
      <Section title="Conditions">
        <Conditions conditions={st.conditions} />
      </Section>
    </>
  );
}

export function PriorityClassDetails({ obj }: DetailProps) {
  return (
    <Section title="PriorityClass">
      <Rows
        rows={[
          ["Value", obj.value ?? 0],
          ["Global default", obj.globalDefault ? "yes" : "no"],
          ["Preemption", obj.preemptionPolicy ?? "PreemptLowerPriority"],
          ["Description", obj.description],
        ]}
      />
    </Section>
  );
}
