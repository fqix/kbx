// Details of workloads: pods and their controllers.
import type { ReactNode } from "react";
import { Badge } from "@/components/ui/badge";
import { cn } from "@/utils";
import { age, statusTone, TONE_TEXT, timeWithAge } from "@/utils/k8s";
import { Conditions, KeyValues, list, MiniTable, Mono, ObjectLink, quantities, Rows, Section, Status, type DetailProps, type K8sObject, type OpenFn } from "./parts";
import { sumUsage, useContainerUsage, usageText, type UsageMap } from "./usage";

/** A pod's status the way kubectl get shows it: the phase, or the reason a container is stuck. */
export function podStatus(pod: K8sObject): string {
  if (pod.metadata?.deletionTimestamp) return "Terminating";
  const st = pod.status ?? {};
  const all = [...(st.initContainerStatuses ?? []), ...(st.containerStatuses ?? [])];
  for (const c of all) {
    const reason = c.state?.waiting?.reason ?? (c.state?.terminated?.exitCode ? c.state.terminated.reason : undefined);
    if (reason) return reason;
  }
  return st.reason ?? st.phase ?? "Unknown";
}

export function PodDetails({ obj, onOpen, connId }: DetailProps) {
  const spec = obj.spec ?? {};
  const st = obj.status ?? {};
  const ns = obj.metadata?.namespace ?? "";
  const usage = useContainerUsage(connId, ns, obj.metadata?.name ?? "");
  const live = (usage?.available && usage.items) || undefined;
  return (
    <>
      <Section title="Pod">
        <Rows
          rows={[
            ["Status", <Status value={podStatus(obj)} />],
            ["Usage", live && usageText(sumUsage(live))],
            ["Node", spec.nodeName && <ObjectLink target={{ resource: "nodes", kind: "Node", namespace: "", name: spec.nodeName }} onOpen={onOpen} />],
            ["Pod IP", <Mono>{list((st.podIPs ?? []).map((p: K8sObject) => p.ip)) || st.podIP}</Mono>],
            ["Host IP", st.hostIP && <Mono>{st.hostIP}</Mono>],
            ["QoS class", st.qosClass],
            ["Started", timeWithAge(st.startTime)],
            [
              "Service account",
              spec.serviceAccountName && <ObjectLink target={{ resource: "serviceaccounts", kind: "ServiceAccount", namespace: ns, name: spec.serviceAccountName }} onOpen={onOpen} />,
            ],
            ["Priority", spec.priorityClassName ? `${spec.priorityClassName} (${spec.priority ?? 0})` : spec.priority],
            ["Restart policy", spec.restartPolicy],
            ["Node selector", spec.nodeSelector && <KeyValues map={spec.nodeSelector} />],
            ["Message", st.message],
          ]}
        />
      </Section>
      <Section title="Conditions">
        <Conditions conditions={st.conditions} />
      </Section>
      {spec.initContainers?.length > 0 && (
        <Section title="Init containers">
          <Containers containers={spec.initContainers} statuses={st.initContainerStatuses} usage={live} namespace={ns} onOpen={onOpen} />
        </Section>
      )}
      <Section title="Containers">
        <Containers containers={spec.containers} statuses={st.containerStatuses} usage={live} namespace={ns} onOpen={onOpen} />
      </Section>
      {spec.volumes?.length > 0 && (
        <Section title="Volumes" collapsed>
          <Volumes volumes={spec.volumes} namespace={ns} onOpen={onOpen} />
        </Section>
      )}
      {spec.tolerations?.length > 0 && (
        <Section title="Tolerations" collapsed>
          <Tolerations tolerations={spec.tolerations} />
        </Section>
      )}
    </>
  );
}

/** Containers with their state, image, ports, environment, mounts, resources, live usage and probes. */
export function Containers(props: { containers: K8sObject[] | undefined; statuses?: K8sObject[]; usage?: UsageMap; namespace: string; onOpen: OpenFn }) {
  const statusOf = (name: string) => (props.statuses ?? []).find((s) => s.name === name);
  return (
    <div className="flex flex-col gap-3">
      {(props.containers ?? []).map((c) => {
        const s = statusOf(c.name);
        return (
          <div key={c.name} className="rounded-md border p-3">
            <div className="mb-2 flex items-center gap-2">
              <span className="font-medium">{c.name}</span>
              {s && <ContainerState status={s} />}
              {s && s.restartCount > 0 && <Badge variant="warning">{s.restartCount} restarts</Badge>}
              {c.restartPolicy === "Always" && <Badge>sidecar</Badge>}
            </div>
            <Rows
              rows={[
                ["Image", <Mono className="break-all">{c.image}</Mono>],
                ["Image ID", s?.imageID && <Mono className="break-all text-muted-foreground">{s.imageID}</Mono>],
                ["Last state", s?.lastState?.terminated && lastState(s.lastState.terminated)],
                ["Command", c.command && <Mono>{c.command.join(" ")}</Mono>],
                ["Args", c.args && <Mono>{c.args.join(" ")}</Mono>],
                ["Ports", list((c.ports ?? []).map((p: K8sObject) => `${p.name ? p.name + ": " : ""}${p.containerPort}/${p.protocol ?? "TCP"}`))],
                ["Requests", quantities(c.resources?.requests)],
                ["Limits", quantities(c.resources?.limits)],
                ["Usage", props.usage?.[c.name] && usageText(props.usage[c.name]!)],
                ["Liveness", probe(c.livenessProbe)],
                ["Readiness", probe(c.readinessProbe)],
                ["Startup", probe(c.startupProbe)],
                ["Mounts", c.volumeMounts?.length > 0 && <Mounts mounts={c.volumeMounts} />],
                ["Environment", (c.env?.length > 0 || c.envFrom?.length > 0) && <Env env={c.env} envFrom={c.envFrom} namespace={props.namespace} onOpen={props.onOpen} />],
              ]}
            />
          </div>
        );
      })}
    </div>
  );
}

function ContainerState({ status }: { status: K8sObject }) {
  const st = status.state ?? {};
  let text = "unknown";
  let title = "";
  if (st.running) {
    text = status.ready === false ? "running, not ready" : "running";
    title = `since ${timeWithAge(st.running.startedAt)}`;
  } else if (st.waiting) {
    text = st.waiting.reason ?? "waiting";
    title = st.waiting.message ?? "";
  } else if (st.terminated) {
    text = `${st.terminated.reason ?? "terminated"} (exit ${st.terminated.exitCode})`;
    title = st.terminated.message ?? "";
  }
  const tone = st.running ? (status.ready === false ? "warning" : "success") : st.terminated?.exitCode === 0 ? "muted" : statusTone(text) === "muted" ? "warning" : statusTone(text);
  return (
    <span className={cn("text-xs font-medium", TONE_TEXT[tone])} title={title}>
      {text}
    </span>
  );
}

function lastState(t: K8sObject): string {
  return `${t.reason ?? "Terminated"}, exit ${t.exitCode}${t.finishedAt ? `, ${age(t.finishedAt)} ago` : ""}`;
}

function probe(p: K8sObject | undefined): string {
  if (!p) return "";
  let what = "";
  if (p.httpGet) what = `http-get ${p.httpGet.scheme === "HTTPS" ? "https" : "http"}://:${p.httpGet.port}${p.httpGet.path ?? "/"}`;
  else if (p.tcpSocket) what = `tcp-socket :${p.tcpSocket.port}`;
  else if (p.grpc) what = `grpc :${p.grpc.port}${p.grpc.service ? ` ${p.grpc.service}` : ""}`;
  else if (p.exec) what = `exec [${(p.exec.command ?? []).join(" ")}]`;
  const opts = [
    p.initialDelaySeconds ? `delay=${p.initialDelaySeconds}s` : "",
    `timeout=${p.timeoutSeconds ?? 1}s`,
    `period=${p.periodSeconds ?? 10}s`,
    `#success=${p.successThreshold ?? 1}`,
    `#failure=${p.failureThreshold ?? 3}`,
  ].filter(Boolean);
  return `${what} ${opts.join(" ")}`;
}

function Mounts({ mounts }: { mounts: K8sObject[] }) {
  return (
    <div className="flex flex-col gap-0.5">
      {mounts.map((m, i) => (
        <Mono key={i}>
          {m.mountPath}
          <span className="text-muted-foreground">
            {" "}
            from {m.name}
            {m.subPath ? ` (${m.subPath})` : ""}
            {m.readOnly ? " (ro)" : ""}
          </span>
        </Mono>
      ))}
    </div>
  );
}

function Env(props: { env?: K8sObject[]; envFrom?: K8sObject[]; namespace: string; onOpen: OpenFn }) {
  const link = (kind: "ConfigMap" | "Secret", name: string) => (
    <ObjectLink target={{ resource: kind === "Secret" ? "secrets" : "configmaps", kind, namespace: props.namespace, name }} onOpen={props.onOpen}>
      {kind.toLowerCase()} {name}
    </ObjectLink>
  );
  return (
    <div className="flex flex-col gap-0.5 font-mono text-xs [font-variant-ligatures:none]">
      {(props.envFrom ?? []).map((e, i) => (
        <div key={`from-${i}`}>
          <span className="text-muted-foreground">all keys{e.prefix ? ` (prefix ${e.prefix})` : ""} from </span>
          {e.configMapRef ? link("ConfigMap", e.configMapRef.name) : e.secretRef ? link("Secret", e.secretRef.name) : "?"}
        </div>
      ))}
      {(props.env ?? []).map((e, i) => {
        const vf = e.valueFrom;
        let value: ReactNode = <span className="break-all">{e.value ?? ""}</span>;
        if (vf?.secretKeyRef) value = <>key {vf.secretKeyRef.key} of {link("Secret", vf.secretKeyRef.name)}</>;
        else if (vf?.configMapKeyRef) value = <>key {vf.configMapKeyRef.key} of {link("ConfigMap", vf.configMapKeyRef.name)}</>;
        else if (vf?.fieldRef) value = <span className="text-muted-foreground">field {vf.fieldRef.fieldPath}</span>;
        else if (vf?.resourceFieldRef) value = <span className="text-muted-foreground">resource {vf.resourceFieldRef.resource}</span>;
        return (
          <div key={i}>
            {e.name}=<span>{value}</span>
          </div>
        );
      })}
    </div>
  );
}

function Volumes(props: { volumes: K8sObject[]; namespace: string; onOpen: OpenFn }) {
  const source = (v: K8sObject): ReactNode => {
    const ns = props.namespace;
    if (v.persistentVolumeClaim)
      return (
        <>
          PVC <ObjectLink target={{ resource: "persistentvolumeclaims", kind: "PersistentVolumeClaim", namespace: ns, name: v.persistentVolumeClaim.claimName }} onOpen={props.onOpen} />
        </>
      );
    if (v.configMap)
      return (
        <>
          ConfigMap <ObjectLink target={{ resource: "configmaps", kind: "ConfigMap", namespace: ns, name: v.configMap.name }} onOpen={props.onOpen} />
        </>
      );
    if (v.secret)
      return (
        <>
          Secret <ObjectLink target={{ resource: "secrets", kind: "Secret", namespace: ns, name: v.secret.secretName }} onOpen={props.onOpen} />
        </>
      );
    if (v.emptyDir) return `emptyDir${v.emptyDir.medium ? ` (${v.emptyDir.medium})` : ""}${v.emptyDir.sizeLimit ? `, limit ${v.emptyDir.sizeLimit}` : ""}`;
    if (v.hostPath) return `hostPath ${v.hostPath.path}`;
    if (v.projected) return `projected (${(v.projected.sources ?? []).map((s: K8sObject) => Object.keys(s)[0]).join(", ")})`;
    if (v.downwardAPI) return "downwardAPI";
    if (v.ephemeral) return "ephemeral volume claim";
    if (v.csi) return `CSI ${v.csi.driver}`;
    if (v.nfs) return `NFS ${v.nfs.server}:${v.nfs.path}`;
    const key = Object.keys(v).find((k) => k !== "name");
    return key ?? "";
  };
  return <MiniTable head={["Name", "Source"]} rows={props.volumes.map((v) => [v.name, source(v)])} />;
}

function Tolerations({ tolerations }: { tolerations: K8sObject[] }) {
  return (
    <MiniTable
      head={["Key", "Operator", "Value", "Effect", "Seconds"]}
      rows={tolerations.map((t) => [t.key ?? "(all)", t.operator ?? "Equal", t.value ?? "", t.effect ?? "(all)", t.tolerationSeconds ?? ""])}
    />
  );
}

/** The pod template of a controller: its containers and scheduling hints. */
function PodTemplate({ template, namespace, onOpen }: { template: K8sObject | undefined; namespace: string; onOpen: OpenFn }) {
  const spec = template?.spec ?? {};
  return (
    <Section title="Pod template" collapsed>
      <Rows
        rows={[
          ["Labels", <KeyValues map={template?.metadata?.labels} />],
          ["Service account", spec.serviceAccountName],
          ["Node selector", spec.nodeSelector && <KeyValues map={spec.nodeSelector} />],
        ]}
      />
      <div className="mt-3">
        <Containers containers={[...(spec.initContainers ?? []), ...(spec.containers ?? [])]} namespace={namespace} onOpen={onOpen} />
      </div>
    </Section>
  );
}

function selectorText(sel: K8sObject | undefined): ReactNode {
  if (!sel) return null;
  const exprs = (sel.matchExpressions ?? []).map((e: K8sObject) => `${e.key} ${e.operator} ${e.values ? `(${e.values.join(", ")})` : ""}`.trim());
  return (
    <div className="flex flex-col gap-1">
      <KeyValues map={sel.matchLabels} />
      {exprs.length > 0 && <Mono>{exprs.join("; ")}</Mono>}
    </div>
  );
}

function strategy(s: K8sObject | undefined): string {
  if (!s) return "";
  const ru = s.rollingUpdate;
  if (!ru) return s.type ?? "";
  const parts = [ru.maxUnavailable !== undefined && `max unavailable ${ru.maxUnavailable}`, ru.maxSurge !== undefined && `max surge ${ru.maxSurge}`, ru.partition && `partition ${ru.partition}`].filter(Boolean);
  return `${s.type ?? "RollingUpdate"}${parts.length ? ` (${parts.join(", ")})` : ""}`;
}

function replicas(desired: number | undefined, st: K8sObject, fields: [string, string][]): string {
  return [`${desired ?? 1} desired`, ...fields.map(([key, label]) => `${st[key] ?? 0} ${label}`)].join(", ");
}

export function DeploymentDetails({ obj, onOpen }: DetailProps) {
  const spec = obj.spec ?? {};
  const st = obj.status ?? {};
  return (
    <>
      <Section title="Deployment">
        <Rows
          rows={[
            ["Replicas", replicas(spec.replicas, st, [["updatedReplicas", "updated"], ["readyReplicas", "ready"], ["availableReplicas", "available"]])],
            ["Selector", selectorText(spec.selector)],
            ["Strategy", strategy(spec.strategy)],
            ["Min ready", spec.minReadySeconds ? `${spec.minReadySeconds}s` : ""],
            ["History limit", spec.revisionHistoryLimit],
            ["Paused", spec.paused ? "yes" : ""],
          ]}
        />
      </Section>
      <Section title="Conditions">
        <Conditions conditions={st.conditions} />
      </Section>
      <PodTemplate template={spec.template} namespace={obj.metadata?.namespace} onOpen={onOpen} />
    </>
  );
}

export function StatefulSetDetails({ obj, onOpen }: DetailProps) {
  const spec = obj.spec ?? {};
  const st = obj.status ?? {};
  const ns = obj.metadata?.namespace ?? "";
  return (
    <>
      <Section title="StatefulSet">
        <Rows
          rows={[
            ["Replicas", replicas(spec.replicas, st, [["currentReplicas", "current"], ["updatedReplicas", "updated"], ["readyReplicas", "ready"]])],
            ["Selector", selectorText(spec.selector)],
            ["Service", spec.serviceName && <ObjectLink target={{ resource: "services", kind: "Service", namespace: ns, name: spec.serviceName }} onOpen={onOpen} />],
            ["Update strategy", strategy(spec.updateStrategy)],
            ["Pod management", spec.podManagementPolicy],
            [
              "Volume claims",
              list((spec.volumeClaimTemplates ?? []).map((t: K8sObject) => `${t.metadata?.name} (${t.spec?.resources?.requests?.storage ?? "?"}${t.spec?.storageClassName ? `, ${t.spec.storageClassName}` : ""})`)),
            ],
            ["Revision", st.updateRevision && st.updateRevision !== st.currentRevision ? `${st.currentRevision} → ${st.updateRevision}` : st.currentRevision],
          ]}
        />
      </Section>
      <Section title="Conditions">
        <Conditions conditions={st.conditions} />
      </Section>
      <PodTemplate template={spec.template} namespace={ns} onOpen={onOpen} />
    </>
  );
}

export function DaemonSetDetails({ obj, onOpen }: DetailProps) {
  const spec = obj.spec ?? {};
  const st = obj.status ?? {};
  return (
    <>
      <Section title="DaemonSet">
        <Rows
          rows={[
            [
              "Pods",
              `${st.desiredNumberScheduled ?? 0} desired, ${st.currentNumberScheduled ?? 0} current, ${st.updatedNumberScheduled ?? 0} updated, ${st.numberReady ?? 0} ready, ${st.numberAvailable ?? 0} available`,
            ],
            ["Misscheduled", st.numberMisscheduled || ""],
            ["Selector", selectorText(spec.selector)],
            ["Update strategy", strategy(spec.updateStrategy)],
            ["Node selector", spec.template?.spec?.nodeSelector && <KeyValues map={spec.template.spec.nodeSelector} />],
          ]}
        />
      </Section>
      <Section title="Conditions">
        <Conditions conditions={st.conditions} />
      </Section>
      <PodTemplate template={spec.template} namespace={obj.metadata?.namespace} onOpen={onOpen} />
    </>
  );
}

export function ReplicaSetDetails({ obj, onOpen }: DetailProps) {
  const spec = obj.spec ?? {};
  const st = obj.status ?? {};
  return (
    <>
      <Section title={obj.kind === "ReplicationController" ? "ReplicationController" : "ReplicaSet"}>
        <Rows
          rows={[
            ["Replicas", replicas(spec.replicas, st, [["replicas", "current"], ["readyReplicas", "ready"], ["availableReplicas", "available"]])],
            ["Selector", obj.kind === "ReplicationController" ? <KeyValues map={spec.selector} /> : selectorText(spec.selector)],
            ["Revision", obj.metadata?.annotations?.["deployment.kubernetes.io/revision"]],
          ]}
        />
      </Section>
      <Section title="Conditions">
        <Conditions conditions={st.conditions} />
      </Section>
      <PodTemplate template={spec.template} namespace={obj.metadata?.namespace} onOpen={onOpen} />
    </>
  );
}

export function JobDetails({ obj, onOpen }: DetailProps) {
  const spec = obj.spec ?? {};
  const st = obj.status ?? {};
  const took = st.startTime && st.completionTime ? Math.round((new Date(st.completionTime).getTime() - new Date(st.startTime).getTime()) / 1000) : null;
  return (
    <>
      <Section title="Job">
        <Rows
          rows={[
            ["Completions", `${st.succeeded ?? 0} / ${spec.completions ?? 1}${spec.completionMode === "Indexed" ? " (indexed)" : ""}`],
            ["Parallelism", spec.parallelism ?? 1],
            ["Pods", `${st.active ?? 0} active, ${st.ready ?? 0} ready, ${st.succeeded ?? 0} succeeded, ${st.failed ?? 0} failed`],
            ["Backoff limit", spec.backoffLimit ?? 6],
            ["Deadline", spec.activeDeadlineSeconds ? `${spec.activeDeadlineSeconds}s` : ""],
            ["TTL after finish", spec.ttlSecondsAfterFinished !== undefined ? `${spec.ttlSecondsAfterFinished}s` : ""],
            ["Suspended", spec.suspend ? "yes" : ""],
            ["Started", timeWithAge(st.startTime)],
            ["Completed", st.completionTime && `${timeWithAge(st.completionTime)}${took !== null ? `, took ${took}s` : ""}`],
          ]}
        />
      </Section>
      <Section title="Conditions">
        <Conditions conditions={st.conditions} />
      </Section>
      <PodTemplate template={spec.template} namespace={obj.metadata?.namespace} onOpen={onOpen} />
    </>
  );
}

export function CronJobDetails({ obj, onOpen }: DetailProps) {
  const spec = obj.spec ?? {};
  const st = obj.status ?? {};
  const ns = obj.metadata?.namespace ?? "";
  return (
    <>
      <Section title="CronJob">
        <Rows
          rows={[
            ["Schedule", <Mono>{spec.schedule}</Mono>],
            ["Time zone", spec.timeZone],
            ["Suspended", spec.suspend ? "yes" : "no"],
            ["Concurrency", spec.concurrencyPolicy ?? "Allow"],
            ["Starting deadline", spec.startingDeadlineSeconds ? `${spec.startingDeadlineSeconds}s` : ""],
            ["History", `${spec.successfulJobsHistoryLimit ?? 3} successful, ${spec.failedJobsHistoryLimit ?? 1} failed`],
            ["Last scheduled", timeWithAge(st.lastScheduleTime)],
            ["Last successful", timeWithAge(st.lastSuccessfulTime)],
            [
              "Active",
              (st.active ?? []).length > 0 && (
                <div className="flex flex-wrap gap-2">
                  {(st.active as K8sObject[]).map((a) => (
                    <ObjectLink key={a.name} target={{ resource: "jobs.v1.batch", kind: "Job", namespace: a.namespace ?? ns, name: a.name }} onOpen={onOpen} />
                  ))}
                </div>
              ),
            ],
          ]}
        />
      </Section>
      <PodTemplate template={spec.jobTemplate?.spec?.template} namespace={ns} onOpen={onOpen} />
    </>
  );
}
