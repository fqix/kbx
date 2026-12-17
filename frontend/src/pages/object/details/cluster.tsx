// Details of nodes, namespaces and storage.
import { Badge } from "@/components/ui/badge";
import { useNodeUsage, usageText } from "./usage";
import { Conditions, KeyValues, list, MiniTable, Mono, ObjectLink, Rows, Section, Status, type DetailProps, type K8sObject } from "./parts";

const ROLE_PREFIX = "node-role.kubernetes.io/";

export function NodeDetails({ obj, connId }: DetailProps) {
  const usage = useNodeUsage(connId);
  const name: string = obj.metadata?.name ?? "";
  const live = usage?.available ? usage.items?.[name] : undefined;
  const spec = obj.spec ?? {};
  const st = obj.status ?? {};
  const info = st.nodeInfo ?? {};
  const ready = (st.conditions ?? []).find((c: K8sObject) => c.type === "Ready");
  const roles = Object.keys(obj.metadata?.labels ?? {})
    .filter((l) => l.startsWith(ROLE_PREFIX))
    .map((l) => l.slice(ROLE_PREFIX.length));
  const capacity: Record<string, string> = st.capacity ?? {};
  const allocatable: Record<string, string> = st.allocatable ?? {};
  const resources = Array.from(new Set([...Object.keys(capacity), ...Object.keys(allocatable)])).filter((r) => !r.startsWith("hugepages-") || capacity[r] !== "0");
  return (
    <>
      <Section title="Node">
        <Rows
          rows={[
            [
              "Status",
              <span className="flex items-center gap-2">
                <Status value={ready?.status === "True" ? "Ready" : "NotReady"} />
                {spec.unschedulable && <Badge variant="warning">SchedulingDisabled</Badge>}
              </span>,
            ],
            ["Usage", live && usageText(live, usage?.allocatable?.[name])],
            ["Roles", list(roles)],
            ["Addresses", <Mono>{list((st.addresses ?? []).map((a: K8sObject) => `${a.type}: ${a.address}`))}</Mono>],
            ["OS", list([info.osImage, info.operatingSystem && `${info.operatingSystem}/${info.architecture}`])],
            ["Kernel", info.kernelVersion],
            ["Runtime", info.containerRuntimeVersion],
            ["Kubelet", info.kubeletVersion],
            ["Pod CIDR", <Mono>{list(spec.podCIDRs) || spec.podCIDR}</Mono>],
            ["Provider ID", spec.providerID && <Mono className="break-all">{spec.providerID}</Mono>],
          ]}
        />
      </Section>
      <Section title="Capacity">
        <MiniTable head={["Resource", "Capacity", "Allocatable"]} rows={resources.map((r) => [r, capacity[r] ?? "", allocatable[r] ?? ""])} />
      </Section>
      {spec.taints?.length > 0 && (
        <Section title="Taints">
          <MiniTable head={["Key", "Value", "Effect"]} rows={(spec.taints as K8sObject[]).map((t) => [t.key, t.value ?? "", t.effect])} />
        </Section>
      )}
      <Section title="Conditions">
        <Conditions conditions={st.conditions} />
      </Section>
      {st.images?.length > 0 && (
        <Section title={`Images (${st.images.length})`} collapsed>
          <MiniTable
            head={["Image", "Size"]}
            rows={(st.images as K8sObject[]).map((im) => [<Mono className="break-all">{(im.names ?? []).find((n: string) => !n.includes("@sha256:")) ?? im.names?.[0]}</Mono>, `${Math.round((im.sizeBytes ?? 0) / 1048576)} MiB`])}
          />
        </Section>
      )}
    </>
  );
}

export function NamespaceDetails({ obj }: DetailProps) {
  return (
    <Section title="Namespace">
      <Rows
        rows={[
          ["Status", <Status value={obj.status?.phase} />],
          ["Finalizers", list(obj.spec?.finalizers)],
        ]}
      />
      <Conditions conditions={obj.status?.conditions} />
    </Section>
  );
}

export function PVCDetails({ obj, onOpen }: DetailProps) {
  const spec = obj.spec ?? {};
  const st = obj.status ?? {};
  return (
    <>
      <Section title="PersistentVolumeClaim">
        <Rows
          rows={[
            ["Status", <Status value={st.phase} />],
            ["Volume", spec.volumeName && <ObjectLink target={{ resource: "persistentvolumes", kind: "PersistentVolume", namespace: "", name: spec.volumeName }} onOpen={onOpen} />],
            [
              "Storage class",
              spec.storageClassName && <ObjectLink target={{ resource: "storageclasses.storage.k8s.io", kind: "StorageClass", namespace: "", name: spec.storageClassName }} onOpen={onOpen} />,
            ],
            ["Requested", spec.resources?.requests?.storage],
            ["Capacity", st.capacity?.storage],
            ["Access modes", list(st.accessModes ?? spec.accessModes)],
            ["Volume mode", spec.volumeMode],
            ["Selector", spec.selector?.matchLabels && <KeyValues map={spec.selector.matchLabels} />],
          ]}
        />
      </Section>
      <Section title="Conditions">
        <Conditions conditions={st.conditions} />
      </Section>
    </>
  );
}

export function PVDetails({ obj, onOpen }: DetailProps) {
  const spec = obj.spec ?? {};
  const claim = spec.claimRef;
  const source = (): string => {
    if (spec.csi) return `CSI ${spec.csi.driver}, handle ${spec.csi.volumeHandle}`;
    if (spec.hostPath) return `hostPath ${spec.hostPath.path}`;
    if (spec.local) return `local ${spec.local.path}`;
    if (spec.nfs) return `NFS ${spec.nfs.server}:${spec.nfs.path}`;
    const known = ["capacity", "accessModes", "claimRef", "persistentVolumeReclaimPolicy", "storageClassName", "volumeMode", "nodeAffinity", "mountOptions"];
    return Object.keys(spec).find((k) => !known.includes(k)) ?? "";
  };
  return (
    <Section title="PersistentVolume">
      <Rows
        rows={[
          ["Status", <Status value={obj.status?.phase} />],
          ["Capacity", spec.capacity?.storage],
          ["Access modes", list(spec.accessModes)],
          ["Reclaim policy", spec.persistentVolumeReclaimPolicy],
          ["Storage class", spec.storageClassName],
          ["Volume mode", spec.volumeMode],
          [
            "Claim",
            claim && (
              <ObjectLink target={{ resource: "persistentvolumeclaims", kind: "PersistentVolumeClaim", namespace: claim.namespace, name: claim.name }} onOpen={onOpen}>
                {claim.namespace}/{claim.name}
              </ObjectLink>
            ),
          ],
          ["Source", <Mono className="break-all">{source()}</Mono>],
          ["Mount options", list(spec.mountOptions)],
          ["Message", obj.status?.message],
        ]}
      />
    </Section>
  );
}

export function StorageClassDetails({ obj }: DetailProps) {
  return (
    <>
      <Section title="StorageClass">
        <Rows
          rows={[
            ["Provisioner", <Mono>{obj.provisioner}</Mono>],
            ["Default", obj.metadata?.annotations?.["storageclass.kubernetes.io/is-default-class"] === "true" ? "yes" : ""],
            ["Reclaim policy", obj.reclaimPolicy ?? "Delete"],
            ["Binding mode", obj.volumeBindingMode ?? "Immediate"],
            ["Volume expansion", obj.allowVolumeExpansion ? "allowed" : "not allowed"],
            ["Mount options", list(obj.mountOptions)],
          ]}
        />
      </Section>
      {Object.keys(obj.parameters ?? {}).length > 0 && (
        <Section title="Parameters">
          <Rows rows={Object.entries(obj.parameters as Record<string, string>).map(([k, v]) => [k, <Mono>{v}</Mono>])} />
        </Section>
      )}
    </>
  );
}

export function CRDDetails({ obj }: DetailProps) {
  const spec = obj.spec ?? {};
  const names = spec.names ?? {};
  const versions: K8sObject[] = spec.versions ?? [];
  const served = versions.filter((v) => v.served);
  const storage = versions.find((v) => v.storage);
  const columns: K8sObject[] = (storage ?? served[0])?.additionalPrinterColumns ?? [];
  return (
    <>
      <Section title="CustomResourceDefinition">
        <Rows
          rows={[
            ["Group", <Mono>{spec.group}</Mono>],
            ["Kind", names.kind],
            ["Plural", names.plural],
            ["Short names", list(names.shortNames)],
            ["Categories", list(names.categories)],
            ["Scope", spec.scope],
            ["Conversion", spec.conversion?.strategy],
          ]}
        />
      </Section>
      <Section title="Versions">
        <MiniTable
          head={["Name", "Served", "Storage", "Deprecated"]}
          rows={versions.map((v) => [v.name, v.served ? "yes" : "no", v.storage ? "yes" : "", v.deprecated ? v.deprecationWarning ?? "yes" : ""])}
        />
      </Section>
      {columns.length > 0 && (
        <Section title="Printer columns" collapsed>
          <MiniTable head={["Name", "Type", "JSON path"]} rows={columns.map((c) => [c.name, c.type, <Mono>{c.jsonPath}</Mono>])} />
        </Section>
      )}
      <Section title="Conditions">
        <Conditions conditions={obj.status?.conditions} />
      </Section>
    </>
  );
}
