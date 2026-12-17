// The Overview tab of the details drawer: metadata, details by kind and the
// objects related to this one.
import { useEffect, useRef, useState, type ComponentType } from "react";
import { LoaderCircleIcon } from "lucide-react";
import { BrowseService, PluginService, errorMessage, type ObjectRef, type PluginPanel, type RelatedGroup } from "@/api";
import { PluginBlocks } from "@/components/common/PluginBlocks";
import { Notice } from "@/components/common";
import { cn } from "@/utils";
import { cellTone, TONE_TEXT, timeWithAge, type ObjectTarget } from "@/utils/k8s";
import { BindingDetails, RoleDetails, ServiceAccountDetails } from "./access";
import { ConfigMapDetails, HPADetails, LimitRangeDetails, PDBDetails, PriorityClassDetails, ResourceQuotaDetails, SecretDetails } from "./config";
import { CRDDetails, NamespaceDetails, NodeDetails, PVCDetails, PVDetails, StorageClassDetails } from "./cluster";
import { EndpointSliceDetails, EndpointsDetails, IngressClassDetails, IngressDetails, NetworkPolicyDetails, ServiceDetails } from "./network";
import { MetricsCharts } from "./MetricsCharts";
import { Annotations, Conditions, KeyValues, list, Mono, RefLink, Rows, Section, ValueTree, type DetailProps, type K8sObject, type OpenFn } from "./parts";
import { CronJobDetails, DaemonSetDetails, DeploymentDetails, JobDetails, PodDetails, ReplicaSetDetails, StatefulSetDetails } from "./workloads";

// Details by group/kind; a kind not listed (custom resources, mostly) gets the
// metadata, its conditions and its spec and status as a tree.
const DETAILS: Record<string, ComponentType<DetailProps>> = {
  "/Pod": PodDetails,
  "apps/Deployment": DeploymentDetails,
  "apps/StatefulSet": StatefulSetDetails,
  "apps/DaemonSet": DaemonSetDetails,
  "apps/ReplicaSet": ReplicaSetDetails,
  "/ReplicationController": ReplicaSetDetails,
  "batch/Job": JobDetails,
  "batch/CronJob": CronJobDetails,
  "/Service": ServiceDetails,
  "networking.k8s.io/Ingress": IngressDetails,
  "/ConfigMap": ConfigMapDetails,
  "/Secret": SecretDetails,
  "/Node": NodeDetails,
  "/Namespace": NamespaceDetails,
  "/PersistentVolumeClaim": PVCDetails,
  "/PersistentVolume": PVDetails,
  "/Endpoints": EndpointsDetails,
  "discovery.k8s.io/EndpointSlice": EndpointSliceDetails,
  "networking.k8s.io/NetworkPolicy": NetworkPolicyDetails,
  "networking.k8s.io/IngressClass": IngressClassDetails,
  "autoscaling/HorizontalPodAutoscaler": HPADetails,
  "/ResourceQuota": ResourceQuotaDetails,
  "/LimitRange": LimitRangeDetails,
  "policy/PodDisruptionBudget": PDBDetails,
  "scheduling.k8s.io/PriorityClass": PriorityClassDetails,
  "/ServiceAccount": ServiceAccountDetails,
  "rbac.authorization.k8s.io/Role": RoleDetails,
  "rbac.authorization.k8s.io/ClusterRole": RoleDetails,
  "rbac.authorization.k8s.io/RoleBinding": BindingDetails,
  "rbac.authorization.k8s.io/ClusterRoleBinding": BindingDetails,
  "storage.k8s.io/StorageClass": StorageClassDetails,
  "apiextensions.k8s.io/CustomResourceDefinition": CRDDetails,
};

function detailsFor(obj: K8sObject): ComponentType<DetailProps> | undefined {
  const apiVersion: string = obj.apiVersion ?? "";
  const group = apiVersion.includes("/") ? apiVersion.slice(0, apiVersion.indexOf("/")) : "";
  return DETAILS[`${group}/${obj.kind}`];
}

/**
 * Loads the object and its related objects; version bumps reload both (the
 * list behind the drawer changed, or the object was written). The drawer
 * mounts a new one per object.
 */
export function ObjectDetails(props: { objRef: ObjectRef; version: number; onOpen: OpenFn }) {
  const { objRef } = props;
  const [obj, setObj] = useState<K8sObject | null>(null);
  const [related, setRelated] = useState<RelatedGroup[]>([]);
  const [error, setError] = useState("");
  const [relatedError, setRelatedError] = useState("");
  const [panels, setPanels] = useState<PluginPanel[]>([]);
  const request = useRef(0);

  useEffect(() => {
    const id = ++request.current;
    BrowseService.Object(objRef)
      .then((o) => {
        if (id !== request.current) return;
        setObj(o ?? null);
        setError("");
      })
      .catch((e) => id === request.current && setError(errorMessage(e)));
    PluginService.Panels(objRef)
      .then((p) => id === request.current && setPanels(p ?? []))
      .catch(() => id === request.current && setPanels([]));
    BrowseService.Related(objRef)
      .then((r) => {
        if (id !== request.current) return;
        setRelated(r ?? []);
        setRelatedError("");
      })
      .catch((e) => id === request.current && setRelatedError(errorMessage(e)));
  }, [objRef.conn_id, objRef.resource, objRef.namespace, objRef.name, props.version]); // eslint-disable-line react-hooks/exhaustive-deps

  if (error && !obj) return <Notice kind="error" className="m-4">{error}</Notice>;
  if (!obj) {
    return (
      <div className="flex items-center gap-2 p-4 text-sm text-muted-foreground">
        <LoaderCircleIcon className="size-4 animate-spin" /> Loading…
      </div>
    );
  }
  const Details = detailsFor(obj);
  return (
    <div className="h-full overflow-y-auto">
      {error && <Notice kind="error" className="m-3">{error}</Notice>}
      <Metadata obj={obj} onOpen={props.onOpen} connId={objRef.conn_id} />
      {Details ? <Details obj={obj} onOpen={props.onOpen} connId={objRef.conn_id} /> : <GenericDetails obj={obj} onOpen={props.onOpen} connId={objRef.conn_id} />}
      {panels.map((p) => (
        <Section key={p.plugin + p.title} title={p.title} aside={<span className="text-[10px] text-muted-foreground">plugin {p.plugin}</span>}>
          {p.error ? <Notice kind="error">{p.error}</Notice> : <PluginBlocks blocks={p.blocks ?? []} onOpen={props.onOpen} />}
        </Section>
      ))}
      <ObjectMetrics obj={obj} connId={objRef.conn_id} related={related} />
      {relatedError && <Notice kind="warning" className="m-3">Related objects: {relatedError}</Notice>}
      {related.map((g) => (
        <Section key={g.title} title={`${g.title} (${g.table.rows?.length ?? 0})`}>
          <RelatedTable group={g} onOpen={props.onOpen} />
        </Section>
      ))}
    </div>
  );
}

function Metadata({ obj, onOpen }: DetailProps) {
  const md = obj.metadata ?? {};
  const owners: K8sObject[] = md.ownerReferences ?? [];
  return (
    <Section title="Metadata">
      <Rows
        rows={[
          ["Created", timeWithAge(md.creationTimestamp)],
          ["Deleting", md.deletionTimestamp && <span className="text-warning">since {timeWithAge(md.deletionTimestamp)}</span>],
          [
            "Controlled by",
            owners.length > 0 && (
              <div className="flex flex-col">
                {owners.map((o) => (
                  <RefLink key={o.uid} apiVersion={o.apiVersion} kind={o.kind} name={o.name} namespace={md.namespace} onOpen={onOpen} />
                ))}
              </div>
            ),
          ],
          ["Labels", <KeyValues map={md.labels} />],
          ["Annotations", <Annotations map={md.annotations} />],
          ["Finalizers", list(md.finalizers)],
          ["UID", <Mono className="text-muted-foreground">{md.uid}</Mono>],
        ]}
      />
    </Section>
  );
}

const MAX_RELATED_COLUMNS = 6;

function RelatedTable({ group, onOpen }: { group: RelatedGroup; onOpen: OpenFn }) {
  const t = group.table;
  const rows = t.rows ?? [];
  if (rows.length === 0) return <p className="text-sm text-muted-foreground">None.</p>;
  const cols = (t.columns ?? []).slice(0, MAX_RELATED_COLUMNS);
  const showNS = rows.some((r) => r.namespace !== rows[0].namespace);
  const open = (ns: string, name: string): ObjectTarget => ({ resource: group.resource, kind: t.kind, namespace: ns, name });
  return (
    <div className="-mx-1 overflow-x-auto">
      <table className="w-full text-sm">
        <thead className="text-left text-xs text-muted-foreground">
          <tr>
            {showNS && <th className="px-1 py-1 font-medium">Namespace</th>}
            {cols.map((c) => (
              <th key={c} className="px-1 py-1 font-medium whitespace-nowrap">
                {c}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((r) => (
            <tr key={r.namespace + "/" + r.name} className="cursor-default border-t border-border/60 hover:bg-accent/60" onClick={() => onOpen(open(r.namespace, r.name))}>
              {showNS && <td className="px-1 py-1 whitespace-nowrap text-muted-foreground">{r.namespace}</td>}
              {cols.map((c, i) => {
                const cell = r.cells?.[i] ?? "";
                const tone = cellTone(c, cell);
                return (
                  <td key={c} className={cn("max-w-[260px] truncate px-1 py-1 whitespace-nowrap", i === 0 && "font-medium text-info", tone && TONE_TEXT[tone])} title={cell}>
                    {cell}
                  </td>
                );
              })}
            </tr>
          ))}
        </tbody>
      </table>
      {t.more && <p className="mt-1 text-xs text-warning">Only the first 2000 are shown.</p>}
    </div>
  );
}

// Top-level fields that are not the object's payload.
const SKIP = new Set(["apiVersion", "kind", "metadata", "status"]);

/** Conditions, then the payload (spec, or data-like top-level fields) and the rest of the status. */
function GenericDetails({ obj }: DetailProps) {
  const payload = Object.fromEntries(Object.entries(obj).filter(([k]) => !SKIP.has(k)));
  const { conditions, ...status } = (obj.status ?? {}) as K8sObject;
  return (
    <>
      {conditions?.length > 0 && (
        <Section title="Conditions">
          <Conditions conditions={conditions} />
        </Section>
      )}
      {Object.keys(payload).length > 0 && (
        <Section title={Object.keys(payload).length === 1 && payload.spec ? "Spec" : "Fields"}>
          <ValueTree value={Object.keys(payload).length === 1 && payload.spec ? payload.spec : payload} />
        </Section>
      )}
      {Object.keys(status).length > 0 && (
        <Section title="Status">
          <ValueTree value={status} />
        </Section>
      )}
    </>
  );
}

const WORKLOADS = new Set(["Deployment", "StatefulSet", "DaemonSet", "ReplicaSet", "ReplicationController", "Job"]);

/** Metrics history for the kinds that have it: pods, workloads (their pods), nodes and namespaces. */
function ObjectMetrics({ obj, connId, related }: { obj: K8sObject; connId: string; related: RelatedGroup[] }) {
  const ns: string = obj.metadata?.namespace ?? "";
  const name: string = obj.metadata?.name ?? "";
  let request: Parameters<typeof MetricsCharts>[0]["request"] | null = null;
  if (obj.kind === "Pod") request = { conn_id: connId, kind: "pod", namespace: ns, name, pods: [] };
  else if (obj.kind === "Node") request = { conn_id: connId, kind: "node", namespace: "", name, pods: [] };
  else if (obj.kind === "Namespace") request = { conn_id: connId, kind: "namespace", namespace: name, name: "", pods: [] };
  else if (WORKLOADS.has(obj.kind)) {
    const pods = (related.find((g) => g.title === "Pods")?.table.rows ?? []).map((r) => r.name);
    if (pods.length > 0) request = { conn_id: connId, kind: "pods", namespace: ns, name: "", pods };
  }
  if (!request) return null;
  return (
    <Section title="Metrics" collapsed>
      <MetricsCharts request={request} />
    </Section>
  );
}
