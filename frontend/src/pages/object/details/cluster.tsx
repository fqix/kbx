// Details of nodes, namespaces and storage.
import { Copyable } from "@/components/common/Copy";
import { Badge } from "@/components/ui/badge";
import { useT } from "@/i18n";
import { useNodeUsage, usageText } from "./usage";
import { Conditions, KeyValues, list, MiniTable, Mono, ObjectLink, Rows, Section, Status, type DetailProps, type K8sObject } from "./parts";

const ROLE_PREFIX = "node-role.kubernetes.io/";

export function NodeDetails({ obj, connId }: DetailProps) {
  const t = useT();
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
              t("details.shared.status"),
              <span className="flex items-center gap-2">
                <Status value={ready?.status === "True" ? "Ready" : "NotReady"} />
                {spec.unschedulable && <Badge variant="warning">SchedulingDisabled</Badge>}
              </span>,
            ],
            [t("details.shared.usage"), live && usageText(live, usage?.allocatable?.[name])],
            [t("details.node.roles"), list(roles)],
            [
              t("details.shared.addresses"),
              <Mono className="flex flex-wrap gap-x-3">
                {(st.addresses ?? []).map((a: K8sObject) => (
                  <Copyable key={`${a.type} ${a.address}`} value={a.address}>
                    {a.type}: {a.address}
                  </Copyable>
                ))}
              </Mono>,
            ],
            [t("details.node.os"), list([info.osImage, info.operatingSystem && `${info.operatingSystem}/${info.architecture}`])],
            [t("details.node.kernel"), info.kernelVersion],
            [t("details.node.runtime"), info.containerRuntimeVersion],
            ["Kubelet", info.kubeletVersion],
            ["Pod CIDR", <Mono>{list(spec.podCIDRs) || spec.podCIDR}</Mono>],
            ["Provider ID", spec.providerID && <Mono className="break-all">{spec.providerID}</Mono>],
          ]}
        />
      </Section>
      <Section title={t("details.shared.capacity")}>
        <MiniTable head={[t("details.shared.resource"), t("details.shared.capacity"), t("details.shared.allocatable")]} rows={resources.map((r) => [r, capacity[r] ?? "", allocatable[r] ?? ""])} />
      </Section>
      {spec.taints?.length > 0 && (
        <Section title={t("details.node.taints")}>
          <MiniTable
            head={[t("details.shared.key"), t("details.shared.value"), t("details.shared.effect")]}
            rows={(spec.taints as K8sObject[]).map((taint) => [taint.key, taint.value ?? "", taint.effect])}
          />
        </Section>
      )}
      <Section title={t("details.shared.conditions")}>
        <Conditions conditions={st.conditions} />
      </Section>
      {st.images?.length > 0 && (
        <Section title={t("details.node.images", { n: st.images.length })} collapsed>
          <MiniTable
            head={[t("details.shared.image"), t("details.node.size")]}
            rows={(st.images as K8sObject[]).map((im) => [<Mono className="break-all">{(im.names ?? []).find((n: string) => !n.includes("@sha256:")) ?? im.names?.[0]}</Mono>, `${Math.round((im.sizeBytes ?? 0) / 1048576)} MiB`])}
          />
        </Section>
      )}
    </>
  );
}

export function NamespaceDetails({ obj }: DetailProps) {
  const t = useT();
  return (
    <Section title="Namespace">
      <Rows
        rows={[
          [t("details.shared.status"), <Status value={obj.status?.phase} />],
          [t("details.namespace.finalizers"), list(obj.spec?.finalizers)],
        ]}
      />
      <Conditions conditions={obj.status?.conditions} />
    </Section>
  );
}

export function PVCDetails({ obj, onOpen }: DetailProps) {
  const t = useT();
  const spec = obj.spec ?? {};
  const st = obj.status ?? {};
  return (
    <>
      <Section title="PersistentVolumeClaim">
        <Rows
          rows={[
            [t("details.shared.status"), <Status value={st.phase} />],
            [t("details.storage.volume"), spec.volumeName && <ObjectLink target={{ resource: "persistentvolumes", kind: "PersistentVolume", namespace: "", name: spec.volumeName }} onOpen={onOpen} />],
            [
              t("details.shared.storageClass"),
              spec.storageClassName && <ObjectLink target={{ resource: "storageclasses.storage.k8s.io", kind: "StorageClass", namespace: "", name: spec.storageClassName }} onOpen={onOpen} />,
            ],
            [t("details.storage.requested"), spec.resources?.requests?.storage],
            [t("details.shared.capacity"), st.capacity?.storage],
            [t("details.shared.accessModes"), list(st.accessModes ?? spec.accessModes)],
            [t("details.shared.volumeMode"), spec.volumeMode],
            [t("details.shared.selector"), spec.selector?.matchLabels && <KeyValues map={spec.selector.matchLabels} />],
          ]}
        />
      </Section>
      <Section title={t("details.shared.conditions")}>
        <Conditions conditions={st.conditions} />
      </Section>
    </>
  );
}

export function PVDetails({ obj, onOpen }: DetailProps) {
  const t = useT();
  const spec = obj.spec ?? {};
  const claim = spec.claimRef;
  const source = (): string => {
    if (spec.csi) return t("details.storage.csiHandle", { driver: spec.csi.driver, handle: spec.csi.volumeHandle });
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
          [t("details.shared.status"), <Status value={obj.status?.phase} />],
          [t("details.shared.capacity"), spec.capacity?.storage],
          [t("details.shared.accessModes"), list(spec.accessModes)],
          [t("details.shared.reclaimPolicy"), spec.persistentVolumeReclaimPolicy],
          [t("details.shared.storageClass"), spec.storageClassName],
          [t("details.shared.volumeMode"), spec.volumeMode],
          [
            t("details.storage.claim"),
            claim && (
              <ObjectLink target={{ resource: "persistentvolumeclaims", kind: "PersistentVolumeClaim", namespace: claim.namespace, name: claim.name }} onOpen={onOpen}>
                {claim.namespace}/{claim.name}
              </ObjectLink>
            ),
          ],
          [t("details.shared.source"), <Mono className="break-all">{source()}</Mono>],
          [t("details.shared.mountOptions"), list(spec.mountOptions)],
          [t("details.shared.message"), obj.status?.message],
        ]}
      />
    </Section>
  );
}

export function StorageClassDetails({ obj }: DetailProps) {
  const t = useT();
  return (
    <>
      <Section title="StorageClass">
        <Rows
          rows={[
            [t("details.storage.provisioner"), <Mono>{obj.provisioner}</Mono>],
            [t("details.shared.default"), obj.metadata?.annotations?.["storageclass.kubernetes.io/is-default-class"] === "true" ? t("common.yes") : ""],
            [t("details.shared.reclaimPolicy"), obj.reclaimPolicy ?? "Delete"],
            [t("details.storage.bindingMode"), obj.volumeBindingMode ?? "Immediate"],
            [t("details.storage.volumeExpansion"), obj.allowVolumeExpansion ? t("details.storage.allowed") : t("details.storage.notAllowed")],
            [t("details.shared.mountOptions"), list(obj.mountOptions)],
          ]}
        />
      </Section>
      {Object.keys(obj.parameters ?? {}).length > 0 && (
        <Section title={t("details.shared.parameters")}>
          <Rows rows={Object.entries(obj.parameters as Record<string, string>).map(([k, v]) => [k, <Mono>{v}</Mono>])} />
        </Section>
      )}
    </>
  );
}

export function CRDDetails({ obj }: DetailProps) {
  const t = useT();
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
            [t("details.crd.group"), <Mono>{spec.group}</Mono>],
            [t("common.kind"), names.kind],
            [t("details.crd.plural"), names.plural],
            [t("details.crd.shortNames"), list(names.shortNames)],
            [t("details.crd.categories"), list(names.categories)],
            [t("details.crd.scope"), spec.scope],
            [t("details.crd.conversion"), spec.conversion?.strategy],
          ]}
        />
      </Section>
      <Section title={t("details.crd.versions")}>
        <MiniTable
          head={[t("details.shared.name"), t("details.crd.served"), t("details.crd.storage"), t("details.crd.deprecated")]}
          rows={versions.map((v) => [v.name, v.served ? t("common.yes") : t("common.no"), v.storage ? t("common.yes") : "", v.deprecated ? v.deprecationWarning ?? t("common.yes") : ""])}
        />
      </Section>
      {columns.length > 0 && (
        <Section title={t("details.crd.printerColumns")} collapsed>
          <MiniTable head={[t("details.shared.name"), t("details.shared.type"), t("details.crd.jsonPath")]} rows={columns.map((c) => [c.name, c.type, <Mono>{c.jsonPath}</Mono>])} />
        </Section>
      )}
      <Section title={t("details.shared.conditions")}>
        <Conditions conditions={obj.status?.conditions} />
      </Section>
    </>
  );
}
