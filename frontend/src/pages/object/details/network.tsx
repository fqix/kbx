// Details of Services and Ingresses.
import type { ReactNode } from "react";
import { KeyValues, list, MiniTable, Mono, ObjectLink, Rows, Section, type DetailProps, type K8sObject } from "./parts";

export function ServiceDetails({ obj }: DetailProps) {
  const spec = obj.spec ?? {};
  const ingress: K8sObject[] = obj.status?.loadBalancer?.ingress ?? [];
  return (
    <>
      <Section title="Service">
        <Rows
          rows={[
            ["Type", spec.type ?? "ClusterIP"],
            ["Cluster IP", <Mono>{list(spec.clusterIPs) || spec.clusterIP}</Mono>],
            ["IP families", spec.ipFamilies && `${list(spec.ipFamilies)} (${spec.ipFamilyPolicy ?? "SingleStack"})`],
            ["External name", spec.externalName && <Mono>{spec.externalName}</Mono>],
            ["External IPs", <Mono>{list(spec.externalIPs)}</Mono>],
            ["Load balancer", <Mono>{list(ingress.map((i) => i.ip ?? i.hostname))}</Mono>],
            ["Selector", <KeyValues map={spec.selector} empty="none (endpoints are managed by hand)" />],
            ["Session affinity", spec.sessionAffinity !== "None" ? spec.sessionAffinity : ""],
            ["Traffic policy", spec.externalTrafficPolicy && `external ${spec.externalTrafficPolicy}, internal ${spec.internalTrafficPolicy ?? "Cluster"}`],
          ]}
        />
      </Section>
      {spec.ports?.length > 0 && (
        <Section title="Ports">
          <MiniTable
            head={["Name", "Port", "Target", "Node port", "Protocol"]}
            rows={(spec.ports as K8sObject[]).map((p) => [p.name ?? "", p.port, p.targetPort ?? p.port, p.nodePort ?? "", p.protocol ?? "TCP"])}
          />
        </Section>
      )}
    </>
  );
}

export function IngressDetails({ obj, onOpen }: DetailProps) {
  const spec = obj.spec ?? {};
  const ns = obj.metadata?.namespace ?? "";
  const lb: K8sObject[] = obj.status?.loadBalancer?.ingress ?? [];
  const backend = (b: K8sObject | undefined) => {
    if (!b) return "";
    if (b.service)
      return (
        <span>
          <ObjectLink target={{ resource: "services", kind: "Service", namespace: ns, name: b.service.name }} onOpen={onOpen} />
          <span className="text-muted-foreground">:{b.service.port?.name ?? b.service.port?.number}</span>
        </span>
      );
    if (b.resource) return `${b.resource.kind} ${b.resource.name}`;
    return "";
  };
  const rows: ReactNode[][] = [];
  for (const r of (spec.rules ?? []) as K8sObject[]) {
    for (const p of (r.http?.paths ?? []) as K8sObject[]) {
      rows.push([r.host ?? "*", <Mono>{p.path ?? "/"}</Mono>, p.pathType ?? "", backend(p.backend)]);
    }
  }
  return (
    <>
      <Section title="Ingress">
        <Rows
          rows={[
            ["Class", spec.ingressClassName ?? obj.metadata?.annotations?.["kubernetes.io/ingress.class"]],
            ["Address", <Mono>{list(lb.map((i) => i.ip ?? i.hostname))}</Mono>],
            ["Default backend", backend(spec.defaultBackend)],
            ["TLS", list((spec.tls ?? []).map((t: K8sObject) => `${list(t.hosts) || "*"}${t.secretName ? ` (secret ${t.secretName})` : ""}`))],
          ]}
        />
      </Section>
      {rows.length > 0 && (
        <Section title="Rules">
          <MiniTable head={["Host", "Path", "Type", "Backend"]} rows={rows} />
        </Section>
      )}
    </>
  );
}

function peers(items: K8sObject[] | undefined): string {
  // an empty or missing from/to matches every peer
  if (!items || items.length === 0) return "all";
  return items
    .map((p) => {
      if (p.ipBlock) return `cidr ${p.ipBlock.cidr}${p.ipBlock.except?.length ? ` except ${list(p.ipBlock.except)}` : ""}`;
      const parts: string[] = [];
      if (p.namespaceSelector) parts.push(`namespaces ${labelSelectorText(p.namespaceSelector) || "(all)"}`);
      if (p.podSelector) parts.push(`pods ${labelSelectorText(p.podSelector) || "(all)"}`);
      return parts.join(" and ");
    })
    .join("; ");
}

/** A metav1.LabelSelector as kubectl prints it: a=b,c in (d,e). */
export function labelSelectorText(sel: K8sObject | undefined): string {
  if (!sel) return "";
  const parts = Object.entries(sel.matchLabels ?? {}).map(([k, v]) => `${k}=${v}`);
  for (const e of (sel.matchExpressions ?? []) as K8sObject[]) {
    const op = String(e.operator).toLowerCase();
    if (op === "exists") parts.push(e.key);
    else if (op === "doesnotexist") parts.push(`!${e.key}`);
    else parts.push(`${e.key} ${op === "notin" ? "notin" : "in"} (${(e.values ?? []).join(",")})`);
  }
  return parts.join(",");
}

function ports(ps: K8sObject[] | undefined): string {
  if (!ps || ps.length === 0) return "all ports";
  return ps.map((p) => `${p.port ?? "*"}${p.endPort ? `-${p.endPort}` : ""}/${p.protocol ?? "TCP"}`).join(", ");
}

export function NetworkPolicyDetails({ obj }: DetailProps) {
  const spec = obj.spec ?? {};
  const types: string[] = spec.policyTypes ?? ["Ingress", ...(spec.egress ? ["Egress"] : [])];
  return (
    <>
      <Section title="NetworkPolicy">
        <Rows
          rows={[
            ["Pods", <Mono>{labelSelectorText(spec.podSelector) || "all pods in the namespace"}</Mono>],
            ["Policy types", list(types)],
          ]}
        />
      </Section>
      {types.includes("Ingress") && (
        <Section title="Ingress rules">
          {(spec.ingress ?? []).length === 0 ? (
            <p className="text-sm text-muted-foreground">No rules: all ingress is denied.</p>
          ) : (
            <MiniTable head={["From", "Ports"]} rows={(spec.ingress as K8sObject[]).map((r) => [peers(r.from), ports(r.ports)])} />
          )}
        </Section>
      )}
      {types.includes("Egress") && (
        <Section title="Egress rules">
          {(spec.egress ?? []).length === 0 ? (
            <p className="text-sm text-muted-foreground">No rules: all egress is denied.</p>
          ) : (
            <MiniTable head={["To", "Ports"]} rows={(spec.egress as K8sObject[]).map((r) => [peers(r.to), ports(r.ports)])} />
          )}
        </Section>
      )}
    </>
  );
}

function targetLink(t: K8sObject | undefined, onOpen: DetailProps["onOpen"]): ReactNode {
  if (!t) return "";
  if (t.kind === "Pod" && t.name) {
    return (
      <span>
        <ObjectLink target={{ resource: "pods", kind: "Pod", namespace: t.namespace ?? "", name: t.name }} onOpen={onOpen} />
        {t.nodeName && <span className="text-muted-foreground"> on {t.nodeName}</span>}
      </span>
    );
  }
  return t.name ? `${t.kind ?? ""} ${t.name}` : "";
}

export function EndpointsDetails({ obj, onOpen }: DetailProps) {
  const subsets: K8sObject[] = obj.subsets ?? [];
  if (subsets.length === 0) {
    return (
      <Section title="Endpoints">
        <p className="text-sm text-muted-foreground">No endpoints.</p>
      </Section>
    );
  }
  return (
    <>
      {subsets.map((s, i) => (
        <Section key={i} title={`Subset ${i + 1}: ${list((s.ports ?? []).map((p: K8sObject) => `${p.name ? p.name + " " : ""}${p.port}/${p.protocol ?? "TCP"}`))}`}>
          <MiniTable
            head={["Address", "Ready", "Target"]}
            rows={[
              ...((s.addresses ?? []) as K8sObject[]).map((a) => [<Mono>{a.ip}</Mono>, <span className="text-success">yes</span>, targetLink({ ...a.targetRef, nodeName: a.nodeName }, onOpen)]),
              ...((s.notReadyAddresses ?? []) as K8sObject[]).map((a) => [<Mono>{a.ip}</Mono>, <span className="text-warning">no</span>, targetLink({ ...a.targetRef, nodeName: a.nodeName }, onOpen)]),
            ]}
          />
        </Section>
      ))}
    </>
  );
}

export function EndpointSliceDetails({ obj, onOpen }: DetailProps) {
  const eps: K8sObject[] = obj.endpoints ?? [];
  const svc = obj.metadata?.labels?.["kubernetes.io/service-name"];
  return (
    <>
      <Section title="EndpointSlice">
        <Rows
          rows={[
            ["Service", svc && <ObjectLink target={{ resource: "services", kind: "Service", namespace: obj.metadata?.namespace ?? "", name: svc }} onOpen={onOpen} />],
            ["Address type", obj.addressType],
            ["Ports", list(((obj.ports ?? []) as K8sObject[]).map((p) => `${p.name ? p.name + " " : ""}${p.port}/${p.protocol ?? "TCP"}`))],
          ]}
        />
      </Section>
      <Section title={`Endpoints (${eps.length})`}>
        <MiniTable
          head={["Addresses", "Ready", "Target", "Zone"]}
          rows={eps.map((e) => [
            <Mono>{list(e.addresses)}</Mono>,
            e.conditions?.ready === false ? <span className="text-warning">no</span> : <span className="text-success">yes</span>,
            targetLink({ ...e.targetRef, nodeName: e.nodeName }, onOpen),
            e.zone ?? "",
          ])}
        />
      </Section>
    </>
  );
}

export function IngressClassDetails({ obj }: DetailProps) {
  const spec = obj.spec ?? {};
  return (
    <Section title="IngressClass">
      <Rows
        rows={[
          ["Controller", <Mono>{spec.controller}</Mono>],
          ["Default", obj.metadata?.annotations?.["ingressclass.kubernetes.io/is-default-class"] === "true" ? "yes" : ""],
          ["Parameters", spec.parameters && `${spec.parameters.kind} ${spec.parameters.name}${spec.parameters.scope ? ` (${spec.parameters.scope})` : ""}`],
        ]}
      />
    </Section>
  );
}
