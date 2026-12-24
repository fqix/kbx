// Details of Services and Ingresses.
import type { ReactNode } from "react";
import { Copyable } from "@/components/common/Copy";
import { t, useT } from "@/i18n";
import { Addresses, KeyValues, list, MiniTable, Mono, ObjectLink, Rows, Section, type DetailProps, type K8sObject } from "./parts";

/** Where pods reach a port of a Service. Without a cluster IP the name stands for the pods, so their port counts, which is not known here if it is named. */
function clusterAddress(svc: K8sObject, port: K8sObject): string {
  const host = `${svc.metadata?.name}.${svc.metadata?.namespace}.svc`;
  const number = svc.spec.clusterIP === "None" ? (port.targetPort ?? port.port) : port.port;
  return typeof number === "number" ? `${host}:${number}` : host;
}

export function ServiceDetails({ obj }: DetailProps) {
  const t = useT();
  const spec = obj.spec ?? {};
  const ingress: K8sObject[] = obj.status?.loadBalancer?.ingress ?? [];
  return (
    <>
      <Section title="Service">
        <Rows
          rows={[
            [t("details.shared.type"), spec.type ?? "ClusterIP"],
            ["Cluster IP", spec.clusterIP === "None" ? <Mono>None</Mono> : <Addresses values={spec.clusterIPs ?? [spec.clusterIP]} />],
            [t("details.service.ipFamilies"), spec.ipFamilies && `${list(spec.ipFamilies)} (${spec.ipFamilyPolicy ?? "SingleStack"})`],
            [t("details.service.externalName"), spec.externalName && <Mono>{spec.externalName}</Mono>],
            [t("details.service.externalIPs"), <Addresses values={spec.externalIPs} />],
            [t("details.service.loadBalancer"), <Addresses values={ingress.map((i) => i.ip ?? i.hostname)} />],
            [t("details.shared.selector"), <KeyValues map={spec.selector} empty={t("details.service.noSelector")} />],
            [t("details.service.sessionAffinity"), spec.sessionAffinity !== "None" ? spec.sessionAffinity : ""],
            [
              t("details.service.trafficPolicy"),
              spec.externalTrafficPolicy && t("details.service.trafficPolicyText", { external: spec.externalTrafficPolicy, internal: spec.internalTrafficPolicy ?? "Cluster" }),
            ],
          ]}
        />
      </Section>
      {spec.ports?.length > 0 && (
        <Section title={t("details.shared.ports")}>
          <MiniTable
            head={[t("details.shared.name"), t("details.service.port"), t("details.shared.target"), t("details.service.nodePort"), t("details.service.protocol"), t("details.service.clusterAddress")]}
            rows={(spec.ports as K8sObject[]).map((p) => [p.name ?? "", p.port, p.targetPort ?? p.port, p.nodePort ?? "", p.protocol ?? "TCP", <Mono className="break-all"><Copyable value={clusterAddress(obj, p)} /></Mono>])}
          />
        </Section>
      )}
    </>
  );
}

export function IngressDetails({ obj, onOpen }: DetailProps) {
  const t = useT();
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
      rows.push([r.host ? <Copyable value={r.host} /> : "*", <Mono>{p.path ?? "/"}</Mono>, p.pathType ?? "", backend(p.backend)]);
    }
  }
  return (
    <>
      <Section title="Ingress">
        <Rows
          rows={[
            [t("details.ingress.class"), spec.ingressClassName ?? obj.metadata?.annotations?.["kubernetes.io/ingress.class"]],
            [t("details.shared.address"), <Addresses values={lb.map((i) => i.ip ?? i.hostname)} />],
            [t("details.ingress.defaultBackend"), backend(spec.defaultBackend)],
            [
              "TLS",
              list(
                (spec.tls ?? []).map((tls: K8sObject) => {
                  const hosts = list(tls.hosts) || "*";
                  return tls.secretName ? t("details.ingress.tlsSecret", { hosts, name: tls.secretName }) : hosts;
                }),
              ),
            ],
          ]}
        />
      </Section>
      {rows.length > 0 && (
        <Section title={t("details.ingress.rules")}>
          <MiniTable head={[t("details.ingress.host"), t("details.ingress.path"), t("details.shared.type"), t("details.ingress.backend")]} rows={rows} />
        </Section>
      )}
    </>
  );
}

function peers(items: K8sObject[] | undefined): string {
  // an empty or missing from/to matches every peer
  if (!items || items.length === 0) return t("details.netpol.all");
  const all = t("details.shared.allSelected");
  return items
    .map((p) => {
      if (p.ipBlock) {
        return p.ipBlock.except?.length
          ? t("details.netpol.cidrExcept", { cidr: p.ipBlock.cidr, except: list(p.ipBlock.except) })
          : t("details.netpol.cidr", { cidr: p.ipBlock.cidr });
      }
      const parts: string[] = [];
      if (p.namespaceSelector) parts.push(t("details.netpol.namespaces", { selector: labelSelectorText(p.namespaceSelector) || all }));
      if (p.podSelector) parts.push(t("details.netpol.pods", { selector: labelSelectorText(p.podSelector) || all }));
      return parts.join(t("details.netpol.and"));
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
  if (!ps || ps.length === 0) return t("details.netpol.allPorts");
  return ps.map((p) => `${p.port ?? "*"}${p.endPort ? `-${p.endPort}` : ""}/${p.protocol ?? "TCP"}`).join(", ");
}

export function NetworkPolicyDetails({ obj }: DetailProps) {
  const t = useT();
  const spec = obj.spec ?? {};
  const types: string[] = spec.policyTypes ?? ["Ingress", ...(spec.egress ? ["Egress"] : [])];
  return (
    <>
      <Section title="NetworkPolicy">
        <Rows
          rows={[
            [t("details.shared.pods"), <Mono>{labelSelectorText(spec.podSelector) || t("details.shared.allPods")}</Mono>],
            [t("details.netpol.policyTypes"), list(types)],
          ]}
        />
      </Section>
      {types.includes("Ingress") && (
        <Section title={t("details.netpol.ingressRules")}>
          {(spec.ingress ?? []).length === 0 ? (
            <p className="text-sm text-muted-foreground">{t("details.netpol.noIngress")}</p>
          ) : (
            <MiniTable head={[t("details.netpol.from"), t("details.shared.ports")]} rows={(spec.ingress as K8sObject[]).map((r) => [peers(r.from), ports(r.ports)])} />
          )}
        </Section>
      )}
      {types.includes("Egress") && (
        <Section title={t("details.netpol.egressRules")}>
          {(spec.egress ?? []).length === 0 ? (
            <p className="text-sm text-muted-foreground">{t("details.netpol.noEgress")}</p>
          ) : (
            <MiniTable head={[t("details.netpol.to"), t("details.shared.ports")]} rows={(spec.egress as K8sObject[]).map((r) => [peers(r.to), ports(r.ports)])} />
          )}
        </Section>
      )}
    </>
  );
}

function targetLink(ref: K8sObject | undefined, onOpen: DetailProps["onOpen"]): ReactNode {
  if (!ref) return "";
  if (ref.kind === "Pod" && ref.name) {
    return (
      <span>
        <ObjectLink target={{ resource: "pods", kind: "Pod", namespace: ref.namespace ?? "", name: ref.name }} onOpen={onOpen} />
        {ref.nodeName && <span className="text-muted-foreground">{t("details.endpoints.onNode", { node: ref.nodeName })}</span>}
      </span>
    );
  }
  return ref.name ? `${ref.kind ?? ""} ${ref.name}` : "";
}

export function EndpointsDetails({ obj, onOpen }: DetailProps) {
  const t = useT();
  const subsets: K8sObject[] = obj.subsets ?? [];
  if (subsets.length === 0) {
    return (
      <Section title="Endpoints">
        <p className="text-sm text-muted-foreground">{t("details.endpoints.none")}</p>
      </Section>
    );
  }
  return (
    <>
      {subsets.map((s, i) => (
        <Section
          key={i}
          title={t("details.endpoints.subset", { n: i + 1, ports: list((s.ports ?? []).map((p: K8sObject) => `${p.name ? p.name + " " : ""}${p.port}/${p.protocol ?? "TCP"}`)) })}
        >
          <MiniTable
            head={[t("details.shared.address"), t("details.shared.ready"), t("details.shared.target")]}
            rows={[
              ...((s.addresses ?? []) as K8sObject[]).map((a) => [<Addresses values={[a.ip]} />, <span className="text-success">{t("common.yes")}</span>, targetLink({ ...a.targetRef, nodeName: a.nodeName }, onOpen)]),
              ...((s.notReadyAddresses ?? []) as K8sObject[]).map((a) => [<Addresses values={[a.ip]} />, <span className="text-warning">{t("common.no")}</span>, targetLink({ ...a.targetRef, nodeName: a.nodeName }, onOpen)]),
            ]}
          />
        </Section>
      ))}
    </>
  );
}

export function EndpointSliceDetails({ obj, onOpen }: DetailProps) {
  const t = useT();
  const eps: K8sObject[] = obj.endpoints ?? [];
  const svc = obj.metadata?.labels?.["kubernetes.io/service-name"];
  return (
    <>
      <Section title="EndpointSlice">
        <Rows
          rows={[
            ["Service", svc && <ObjectLink target={{ resource: "services", kind: "Service", namespace: obj.metadata?.namespace ?? "", name: svc }} onOpen={onOpen} />],
            [t("details.endpoints.addressType"), obj.addressType],
            [t("details.shared.ports"), list(((obj.ports ?? []) as K8sObject[]).map((p) => `${p.name ? p.name + " " : ""}${p.port}/${p.protocol ?? "TCP"}`))],
          ]}
        />
      </Section>
      <Section title={t("details.endpoints.endpoints", { n: eps.length })}>
        <MiniTable
          head={[t("details.shared.addresses"), t("details.shared.ready"), t("details.shared.target"), t("details.endpoints.zone")]}
          rows={eps.map((e) => [
            <Addresses values={e.addresses} />,
            e.conditions?.ready === false ? <span className="text-warning">{t("common.no")}</span> : <span className="text-success">{t("common.yes")}</span>,
            targetLink({ ...e.targetRef, nodeName: e.nodeName }, onOpen),
            e.zone ?? "",
          ])}
        />
      </Section>
    </>
  );
}

export function IngressClassDetails({ obj }: DetailProps) {
  const t = useT();
  const spec = obj.spec ?? {};
  return (
    <Section title="IngressClass">
      <Rows
        rows={[
          [t("details.endpoints.controller"), <Mono>{spec.controller}</Mono>],
          [t("details.shared.default"), obj.metadata?.annotations?.["ingressclass.kubernetes.io/is-default-class"] === "true" ? t("common.yes") : ""],
          [t("details.shared.parameters"), spec.parameters && `${spec.parameters.kind} ${spec.parameters.name}${spec.parameters.scope ? ` (${spec.parameters.scope})` : ""}`],
        ]}
      />
    </Section>
  );
}
