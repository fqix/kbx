// Details of workloads: pods and their controllers.
import type { ReactNode } from "react";
import { Copyable } from "@/components/common/Copy";
import { Badge } from "@/components/ui/badge";
import { cn } from "@/utils";
import { t, tx, useT } from "@/i18n";
import { age, statusTone, TONE_TEXT, timeWithAge } from "@/utils/k8s";
import { Addresses, Conditions, KeyValues, list, MiniTable, Mono, ObjectLink, quantities, Rows, Section, Status, type DetailProps, type K8sObject, type OpenFn } from "./parts";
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
  const t = useT();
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
            [t("details.shared.status"), <Status value={podStatus(obj)} />],
            [t("details.shared.usage"), live && usageText(sumUsage(live))],
            [
              t("details.shared.node"),
              spec.nodeName && (
                <Copyable value={spec.nodeName}>
                  <ObjectLink target={{ resource: "nodes", kind: "Node", namespace: "", name: spec.nodeName }} onOpen={onOpen} />
                </Copyable>
              ),
            ],
            ["Pod IP", <Addresses values={st.podIPs?.map((p: K8sObject) => p.ip) ?? [st.podIP]} />],
            ["Host IP", st.hostIP && <Addresses values={[st.hostIP]} />],
            ["QoS class", st.qosClass],
            [t("details.shared.started"), timeWithAge(st.startTime)],
            [
              t("details.shared.serviceAccount"),
              spec.serviceAccountName && <ObjectLink target={{ resource: "serviceaccounts", kind: "ServiceAccount", namespace: ns, name: spec.serviceAccountName }} onOpen={onOpen} />,
            ],
            [t("details.pod.priority"), spec.priorityClassName ? `${spec.priorityClassName} (${spec.priority ?? 0})` : spec.priority],
            [t("details.pod.restartPolicy"), spec.restartPolicy],
            [t("details.shared.nodeSelector"), spec.nodeSelector && <KeyValues map={spec.nodeSelector} />],
            [t("details.shared.message"), st.message],
          ]}
        />
      </Section>
      <Section title={t("details.shared.conditions")}>
        <Conditions conditions={st.conditions} />
      </Section>
      {spec.initContainers?.length > 0 && (
        <Section title={t("details.pod.initContainers")}>
          <Containers containers={spec.initContainers} statuses={st.initContainerStatuses} usage={live} namespace={ns} onOpen={onOpen} />
        </Section>
      )}
      <Section title={t("details.pod.containers")}>
        <Containers containers={spec.containers} statuses={st.containerStatuses} usage={live} namespace={ns} onOpen={onOpen} />
      </Section>
      {spec.ephemeralContainers?.length > 0 && (
        <Section title={t("details.pod.debugContainers")}>
          {/* they are never ready, so that is not worth a word */}
          <Containers containers={spec.ephemeralContainers} statuses={(st.ephemeralContainerStatuses ?? []).map((s: K8sObject) => ({ ...s, ready: undefined }))} namespace={ns} onOpen={onOpen} />
        </Section>
      )}
      {spec.volumes?.length > 0 && (
        <Section title={t("details.pod.volumes")} collapsed>
          <Volumes volumes={spec.volumes} namespace={ns} onOpen={onOpen} />
        </Section>
      )}
      {spec.tolerations?.length > 0 && (
        <Section title={t("details.pod.tolerations")} collapsed>
          <Tolerations tolerations={spec.tolerations} />
        </Section>
      )}
    </>
  );
}

/** Containers with their state, image, ports, environment, mounts, resources, live usage and probes. */
export function Containers(props: { containers: K8sObject[] | undefined; statuses?: K8sObject[]; usage?: UsageMap; namespace: string; onOpen: OpenFn }) {
  const t = useT();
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
              {s && s.restartCount > 0 && <Badge variant="warning">{t("details.container.restarts", { count: s.restartCount })}</Badge>}
              {c.restartPolicy === "Always" && <Badge>sidecar</Badge>}
            </div>
            <Rows
              rows={[
                [t("details.shared.image"), c.image && <Mono className="break-all"><Copyable value={c.image} /></Mono>],
                [t("details.container.debugTarget"), c.targetContainerName],
                [t("details.container.imageID"), s?.imageID && <Mono className="break-all text-muted-foreground">{s.imageID}</Mono>],
                [t("details.container.lastState"), s?.lastState?.terminated && lastState(s.lastState.terminated)],
                [t("details.container.command"), c.command && <Mono>{c.command.join(" ")}</Mono>],
                [t("details.container.args"), c.args && <Mono>{c.args.join(" ")}</Mono>],
                [t("details.shared.ports"), list((c.ports ?? []).map((p: K8sObject) => `${p.name ? p.name + ": " : ""}${p.containerPort}/${p.protocol ?? "TCP"}`))],
                ["Requests", quantities(c.resources?.requests)],
                ["Limits", quantities(c.resources?.limits)],
                [t("details.container.devices"), s?.allocatedResourcesStatus?.length > 0 && <Devices status={s!.allocatedResourcesStatus} />],
                [t("details.shared.usage"), props.usage?.[c.name] && usageText(props.usage[c.name]!)],
                [t("details.container.liveness"), probe(c.livenessProbe)],
                [t("details.container.readiness"), probe(c.readinessProbe)],
                [t("details.container.startup"), probe(c.startupProbe)],
                [t("details.container.mounts"), c.volumeMounts?.length > 0 && <Mounts mounts={c.volumeMounts} />],
                [t("details.container.environment"), (c.env?.length > 0 || c.envFrom?.length > 0) && <Env env={c.env} envFrom={c.envFrom} namespace={props.namespace} onOpen={props.onOpen} />],
              ]}
            />
          </div>
        );
      })}
    </div>
  );
}

/** The health of a container's devices as the kubelet reports it; Unknown is also what it says of drivers that do not report any. */
function Devices({ status }: { status: K8sObject[] }) {
  return (
    <div className="flex flex-col gap-1">
      {status.flatMap((r) =>
        ((r.resources ?? []) as K8sObject[]).map((d) => (
          <div key={`${r.name}/${d.resourceID}`}>
            <Mono className="break-all">
              {r.name} {d.resourceID}
            </Mono>{" "}
            <span className={cn("text-xs font-medium", d.health === "Unhealthy" ? TONE_TEXT.error : d.health === "Healthy" ? TONE_TEXT.success : TONE_TEXT.muted)}>{d.health}</span>
            {d.message && <span className="block text-xs wrap-anywhere text-muted-foreground">{d.message}</span>}
          </div>
        )),
      )}
    </div>
  );
}

function ContainerState({ status }: { status: K8sObject }) {
  useT();
  // the state words stay in English, as kubectl prints them; statusTone reads them
  const st = status.state ?? {};
  let text = "unknown";
  let title = "";
  if (st.running) {
    text = status.ready === false ? "running, not ready" : "running";
    title = t("details.container.since", { time: timeWithAge(st.running.startedAt) });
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

function lastState(term: K8sObject): string {
  const params = { reason: term.reason ?? "Terminated", code: term.exitCode };
  return term.finishedAt ? t("details.container.lastStateAgo", { ...params, age: age(term.finishedAt) }) : t("details.container.lastStateText", params);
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
  const t = useT();
  return (
    <div className="flex flex-col gap-0.5">
      {mounts.map((m, i) => (
        <Mono key={i}>
          {m.mountPath}
          <span className="text-muted-foreground">
            {" "}
            {t("details.container.mountFrom", { name: m.name })}
            {m.subPath ? ` (${m.subPath})` : ""}
            {m.readOnly ? ` ${t("details.container.readOnly")}` : ""}
          </span>
        </Mono>
      ))}
    </div>
  );
}

function Env(props: { env?: K8sObject[]; envFrom?: K8sObject[]; namespace: string; onOpen: OpenFn }) {
  useT();
  const link = (kind: "ConfigMap" | "Secret", name: string) => (
    <ObjectLink target={{ resource: kind === "Secret" ? "secrets" : "configmaps", kind, namespace: props.namespace, name }} onOpen={props.onOpen}>
      {kind.toLowerCase()} {name}
    </ObjectLink>
  );
  return (
    <div className="flex flex-col gap-0.5 font-mono text-xs [font-variant-ligatures:none]">
      {(props.envFrom ?? []).map((e, i) => (
        <div key={`from-${i}`}>
          <span className="text-muted-foreground">
            {tx(e.prefix ? "details.container.allKeysPrefix" : "details.container.allKeys", {
              prefix: e.prefix,
              link: e.configMapRef ? link("ConfigMap", e.configMapRef.name) : e.secretRef ? link("Secret", e.secretRef.name) : "?",
            })}
          </span>
        </div>
      ))}
      {(props.env ?? []).map((e, i) => {
        const vf = e.valueFrom;
        let value: ReactNode = <span className="break-all">{e.value ?? ""}</span>;
        if (vf?.secretKeyRef) value = tx("details.container.keyOf", { key: vf.secretKeyRef.key, link: link("Secret", vf.secretKeyRef.name) });
        else if (vf?.configMapKeyRef) value = tx("details.container.keyOf", { key: vf.configMapKeyRef.key, link: link("ConfigMap", vf.configMapKeyRef.name) });
        else if (vf?.fieldRef) value = <span className="text-muted-foreground">{t("details.container.field", { path: vf.fieldRef.fieldPath })}</span>;
        else if (vf?.resourceFieldRef) value = <span className="text-muted-foreground">{t("details.container.resource", { name: vf.resourceFieldRef.resource })}</span>;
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
  const t = useT();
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
    if (v.emptyDir) return `emptyDir${v.emptyDir.medium ? ` (${v.emptyDir.medium})` : ""}${v.emptyDir.sizeLimit ? t("details.pod.emptyDirLimit", { size: v.emptyDir.sizeLimit }) : ""}`;
    if (v.hostPath) return `hostPath ${v.hostPath.path}`;
    if (v.projected) return `projected (${(v.projected.sources ?? []).map((s: K8sObject) => Object.keys(s)[0]).join(", ")})`;
    if (v.downwardAPI) return "downwardAPI";
    if (v.ephemeral) return t("details.pod.ephemeral");
    if (v.csi) return `CSI ${v.csi.driver}`;
    if (v.nfs) return `NFS ${v.nfs.server}:${v.nfs.path}`;
    const key = Object.keys(v).find((k) => k !== "name");
    return key ?? "";
  };
  return <MiniTable head={[t("details.shared.name"), t("details.shared.source")]} rows={props.volumes.map((v) => [v.name, source(v)])} />;
}

function Tolerations({ tolerations }: { tolerations: K8sObject[] }) {
  const t = useT();
  const all = t("details.shared.allSelected");
  return (
    <MiniTable
      head={[t("details.shared.key"), t("details.pod.operator"), t("details.shared.value"), t("details.shared.effect"), t("details.pod.seconds")]}
      rows={tolerations.map((tol) => [tol.key ?? all, tol.operator ?? "Equal", tol.value ?? "", tol.effect ?? all, tol.tolerationSeconds ?? ""])}
    />
  );
}

/** The pod template of a controller: its containers and scheduling hints. */
function PodTemplate({ template, namespace, onOpen }: { template: K8sObject | undefined; namespace: string; onOpen: OpenFn }) {
  const t = useT();
  const spec = template?.spec ?? {};
  return (
    <Section title={t("details.pod.template")} collapsed>
      <Rows
        rows={[
          [t("details.shared.labels"), <KeyValues map={template?.metadata?.labels} />],
          [t("details.shared.serviceAccount"), spec.serviceAccountName],
          [t("details.shared.nodeSelector"), spec.nodeSelector && <KeyValues map={spec.nodeSelector} />],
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
  const parts = [
    ru.maxUnavailable !== undefined && t("details.workload.maxUnavailable", { n: ru.maxUnavailable }),
    ru.maxSurge !== undefined && t("details.workload.maxSurge", { n: ru.maxSurge }),
    ru.partition && t("details.workload.partition", { n: ru.partition }),
  ].filter(Boolean);
  return `${s.type ?? "RollingUpdate"}${parts.length ? ` (${parts.join(", ")})` : ""}`;
}

type CountKey = "details.workload.current" | "details.workload.updated" | "details.workload.ready" | "details.workload.available";

/** "2 desired, 2 updated, …": status fields of a controller, each with its label. */
function replicas(desired: number | undefined, st: K8sObject, fields: [string, CountKey][]): string {
  return [t("details.workload.desired", { n: desired ?? 1 }), ...fields.map(([key, label]) => t(label, { n: st[key] ?? 0 }))].join(t("details.workload.separator"));
}

export function DeploymentDetails({ obj, onOpen }: DetailProps) {
  const t = useT();
  const spec = obj.spec ?? {};
  const st = obj.status ?? {};
  return (
    <>
      <Section title="Deployment">
        <Rows
          rows={[
            [
              t("details.shared.replicas"),
              replicas(spec.replicas, st, [
                ["updatedReplicas", "details.workload.updated"],
                ["readyReplicas", "details.workload.ready"],
                ["availableReplicas", "details.workload.available"],
              ]),
            ],
            [t("details.shared.selector"), selectorText(spec.selector)],
            [t("details.shared.strategy"), strategy(spec.strategy)],
            [t("details.workload.minReady"), spec.minReadySeconds ? `${spec.minReadySeconds}s` : ""],
            [t("details.workload.historyLimit"), spec.revisionHistoryLimit],
            [t("details.workload.paused"), spec.paused ? t("common.yes") : ""],
          ]}
        />
      </Section>
      <Section title={t("details.shared.conditions")}>
        <Conditions conditions={st.conditions} />
      </Section>
      <PodTemplate template={spec.template} namespace={obj.metadata?.namespace} onOpen={onOpen} />
    </>
  );
}

export function StatefulSetDetails({ obj, onOpen }: DetailProps) {
  const t = useT();
  const spec = obj.spec ?? {};
  const st = obj.status ?? {};
  const ns = obj.metadata?.namespace ?? "";
  return (
    <>
      <Section title="StatefulSet">
        <Rows
          rows={[
            [
              t("details.shared.replicas"),
              replicas(spec.replicas, st, [
                ["currentReplicas", "details.workload.current"],
                ["updatedReplicas", "details.workload.updated"],
                ["readyReplicas", "details.workload.ready"],
              ]),
            ],
            [t("details.shared.selector"), selectorText(spec.selector)],
            ["Service", spec.serviceName && <ObjectLink target={{ resource: "services", kind: "Service", namespace: ns, name: spec.serviceName }} onOpen={onOpen} />],
            [t("details.shared.updateStrategy"), strategy(spec.updateStrategy)],
            [t("details.workload.podManagement"), spec.podManagementPolicy],
            [
              t("details.workload.volumeClaims"),
              list((spec.volumeClaimTemplates ?? []).map((vct: K8sObject) => `${vct.metadata?.name} (${vct.spec?.resources?.requests?.storage ?? "?"}${vct.spec?.storageClassName ? `, ${vct.spec.storageClassName}` : ""})`)),
            ],
            [t("details.shared.revision"), st.updateRevision && st.updateRevision !== st.currentRevision ? `${st.currentRevision} → ${st.updateRevision}` : st.currentRevision],
          ]}
        />
      </Section>
      <Section title={t("details.shared.conditions")}>
        <Conditions conditions={st.conditions} />
      </Section>
      <PodTemplate template={spec.template} namespace={ns} onOpen={onOpen} />
    </>
  );
}

export function DaemonSetDetails({ obj, onOpen }: DetailProps) {
  const t = useT();
  const spec = obj.spec ?? {};
  const st = obj.status ?? {};
  return (
    <>
      <Section title="DaemonSet">
        <Rows
          rows={[
            [
              t("details.shared.pods"),
              replicas(st.desiredNumberScheduled ?? 0, st, [
                ["currentNumberScheduled", "details.workload.current"],
                ["updatedNumberScheduled", "details.workload.updated"],
                ["numberReady", "details.workload.ready"],
                ["numberAvailable", "details.workload.available"],
              ]),
            ],
            [t("details.workload.misscheduled"), st.numberMisscheduled || ""],
            [t("details.shared.selector"), selectorText(spec.selector)],
            [t("details.shared.updateStrategy"), strategy(spec.updateStrategy)],
            [t("details.shared.nodeSelector"), spec.template?.spec?.nodeSelector && <KeyValues map={spec.template.spec.nodeSelector} />],
          ]}
        />
      </Section>
      <Section title={t("details.shared.conditions")}>
        <Conditions conditions={st.conditions} />
      </Section>
      <PodTemplate template={spec.template} namespace={obj.metadata?.namespace} onOpen={onOpen} />
    </>
  );
}

export function ReplicaSetDetails({ obj, onOpen }: DetailProps) {
  const t = useT();
  const spec = obj.spec ?? {};
  const st = obj.status ?? {};
  return (
    <>
      <Section title={obj.kind === "ReplicationController" ? "ReplicationController" : "ReplicaSet"}>
        <Rows
          rows={[
            [
              t("details.shared.replicas"),
              replicas(spec.replicas, st, [
                ["replicas", "details.workload.current"],
                ["readyReplicas", "details.workload.ready"],
                ["availableReplicas", "details.workload.available"],
              ]),
            ],
            [t("details.shared.selector"), obj.kind === "ReplicationController" ? <KeyValues map={spec.selector} /> : selectorText(spec.selector)],
            [t("details.shared.revision"), obj.metadata?.annotations?.["deployment.kubernetes.io/revision"]],
          ]}
        />
      </Section>
      <Section title={t("details.shared.conditions")}>
        <Conditions conditions={st.conditions} />
      </Section>
      <PodTemplate template={spec.template} namespace={obj.metadata?.namespace} onOpen={onOpen} />
    </>
  );
}

export function JobDetails({ obj, onOpen }: DetailProps) {
  const t = useT();
  const spec = obj.spec ?? {};
  const st = obj.status ?? {};
  const took = st.startTime && st.completionTime ? Math.round((new Date(st.completionTime).getTime() - new Date(st.startTime).getTime()) / 1000) : null;
  return (
    <>
      <Section title="Job">
        <Rows
          rows={[
            [t("details.job.completions"), `${st.succeeded ?? 0} / ${spec.completions ?? 1}${spec.completionMode === "Indexed" ? t("details.job.indexed") : ""}`],
            [t("details.job.parallelism"), spec.parallelism ?? 1],
            [t("details.shared.pods"), t("details.job.pods", { active: st.active ?? 0, ready: st.ready ?? 0, succeeded: st.succeeded ?? 0, failed: st.failed ?? 0 })],
            [t("details.job.backoffLimit"), spec.backoffLimit ?? 6],
            [t("details.job.deadline"), spec.activeDeadlineSeconds ? `${spec.activeDeadlineSeconds}s` : ""],
            [t("details.job.ttl"), spec.ttlSecondsAfterFinished !== undefined ? `${spec.ttlSecondsAfterFinished}s` : ""],
            [t("details.shared.suspended"), spec.suspend ? t("common.yes") : ""],
            [t("details.shared.started"), timeWithAge(st.startTime)],
            [
              t("details.job.completed"),
              st.completionTime && (took !== null ? t("details.job.took", { time: timeWithAge(st.completionTime), seconds: took }) : timeWithAge(st.completionTime)),
            ],
          ]}
        />
      </Section>
      <Section title={t("details.shared.conditions")}>
        <Conditions conditions={st.conditions} />
      </Section>
      <PodTemplate template={spec.template} namespace={obj.metadata?.namespace} onOpen={onOpen} />
    </>
  );
}

export function CronJobDetails({ obj, onOpen }: DetailProps) {
  const t = useT();
  const spec = obj.spec ?? {};
  const st = obj.status ?? {};
  const ns = obj.metadata?.namespace ?? "";
  return (
    <>
      <Section title="CronJob">
        <Rows
          rows={[
            [t("details.cronjob.schedule"), <Mono>{spec.schedule}</Mono>],
            [t("details.cronjob.timeZone"), spec.timeZone],
            [t("details.shared.suspended"), spec.suspend ? t("common.yes") : t("common.no")],
            [t("details.cronjob.concurrency"), spec.concurrencyPolicy ?? "Allow"],
            [t("details.cronjob.startingDeadline"), spec.startingDeadlineSeconds ? `${spec.startingDeadlineSeconds}s` : ""],
            [t("details.cronjob.history"), t("details.cronjob.historyText", { successful: spec.successfulJobsHistoryLimit ?? 3, failed: spec.failedJobsHistoryLimit ?? 1 })],
            [t("details.cronjob.lastScheduled"), timeWithAge(st.lastScheduleTime)],
            [t("details.cronjob.lastSuccessful"), timeWithAge(st.lastSuccessfulTime)],
            [
              t("details.cronjob.active"),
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
