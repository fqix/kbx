// Details of dynamic resource allocation (resource.k8s.io): claims and their
// templates, device classes and the slices that drivers publish. Written for
// v1 and v1beta2; v1beta1 keeps a request's class and a device's attributes
// one level higher, which is read too.
import type { ReactNode } from "react";
import { useT } from "@/i18n";
import { timeWithAge } from "@/utils/k8s";
import { MiniTable, Mono, ObjectLink, Rows, Section, Status, ValueTree, type DetailProps, type K8sObject, type OpenFn } from "./parts";

/** The CEL expressions of device selectors, a line each. */
function Selectors({ selectors }: { selectors: K8sObject[] | undefined }) {
  const exprs: string[] = (selectors ?? []).map((s) => s.cel?.expression).filter(Boolean);
  if (exprs.length === 0) return null;
  return (
    <div className="flex flex-col gap-1">
      {exprs.map((e, i) => (
        <Mono key={i} className="whitespace-pre-wrap">
          {e}
        </Mono>
      ))}
    </div>
  );
}

function ClassLink({ name, onOpen }: { name?: string; onOpen: OpenFn }) {
  if (!name) return null;
  return <ObjectLink target={{ resource: "deviceclasses.resource.k8s.io", kind: "DeviceClass", namespace: "", name }} onOpen={onOpen} />;
}

/** The device requests of a claim or a claim template; a request with alternatives has a row for each. */
function Requests({ spec, onOpen }: { spec: K8sObject | undefined; onOpen: OpenFn }) {
  const t = useT();
  const row = (name: string, r: K8sObject): ReactNode[] => [
    name,
    <ClassLink name={r.deviceClassName} onOpen={onOpen} />,
    r.allocationMode === "All" ? t("details.dra.all") : (r.count ?? 1),
    <Selectors selectors={r.selectors} />,
  ];
  const rows = ((spec?.devices?.requests ?? []) as K8sObject[]).flatMap((r) => {
    if (r.exactly) return [row(r.name, r.exactly)];
    if (r.firstAvailable) return (r.firstAvailable as K8sObject[]).map((s, i) => row(i === 0 ? `${r.name}/${s.name}` : `↳ ${r.name}/${s.name}`, s));
    return [row(r.name, r)]; // v1beta1
  });
  return <MiniTable head={[t("details.dra.request"), t("details.dra.deviceClass"), t("details.dra.count"), t("details.dra.selectors")]} rows={rows} />;
}

export function ResourceClaimDetails({ obj, onOpen }: DetailProps) {
  const t = useT();
  const st = obj.status ?? {};
  const alloc = st.allocation;
  const results: K8sObject[] = alloc?.devices?.results ?? [];
  const reserved: K8sObject[] = st.reservedFor ?? [];
  return (
    <>
      <Section title="ResourceClaim">
        <Rows
          rows={[
            [t("details.shared.status"), <Status value={alloc ? "Allocated" : "Pending"} />],
            [t("details.dra.allocatedAt"), alloc?.allocationTimestamp && timeWithAge(alloc.allocationTimestamp)],
            [
              t("details.dra.reservedFor"),
              reserved.length > 0 && (
                <div className="flex flex-col">
                  {reserved.map((r) => {
                    const resource = r.apiGroup ? `${r.resource}.${r.apiGroup}` : r.resource;
                    const kind = resource === "pods" ? "Pod" : resource;
                    return (
                      <span key={r.uid ?? r.name}>
                        <span className="text-muted-foreground">{kind} </span>
                        <ObjectLink target={{ resource, kind, namespace: obj.metadata?.namespace ?? "", name: r.name }} onOpen={onOpen} />
                      </span>
                    );
                  })}
                </div>
              ),
            ],
          ]}
        />
      </Section>
      <Section title={t("details.dra.requests")}>
        <Requests spec={obj.spec} onOpen={onOpen} />
      </Section>
      {results.length > 0 && (
        <Section title={t("details.dra.devices")}>
          <MiniTable
            head={[t("details.dra.request"), t("details.dra.driver"), t("details.dra.pool"), t("details.dra.device")]}
            rows={results.map((r) => [
              r.request,
              <Mono>{r.driver}</Mono>,
              <Mono>{r.pool}</Mono>,
              <span>
                <Mono>{r.device}</Mono>
                {r.adminAccess && <span className="ml-1.5 text-xs text-muted-foreground">{t("details.dra.adminAccess")}</span>}
              </span>,
            ])}
          />
        </Section>
      )}
    </>
  );
}

export function ResourceClaimTemplateDetails({ obj, onOpen }: DetailProps) {
  const t = useT();
  return (
    <Section title={t("details.dra.requests")}>
      <Requests spec={obj.spec?.spec} onOpen={onOpen} />
    </Section>
  );
}

export function DeviceClassDetails({ obj }: DetailProps) {
  const t = useT();
  const spec = obj.spec ?? {};
  return (
    <>
      <Section title="DeviceClass">
        <Rows
          rows={[
            [t("details.dra.extendedResource"), spec.extendedResourceName && <Mono>{spec.extendedResourceName}</Mono>],
            [t("details.dra.selectors"), <Selectors selectors={spec.selectors} />],
          ]}
        />
      </Section>
      {(spec.config ?? []).length > 0 && (
        <Section title={t("details.dra.config")} collapsed>
          <ValueTree value={spec.config} />
        </Section>
      )}
    </>
  );
}

/** A device attribute's value, whatever its type. */
function attrValue(a: K8sObject): string {
  const v = a.string ?? a.int ?? a.bool ?? a.version ?? a.strings ?? a.ints ?? a.bools ?? a.versions;
  return Array.isArray(v) ? v.join(",") : String(v ?? "");
}

export function ResourceSliceDetails({ obj, onOpen }: DetailProps) {
  const t = useT();
  const spec = obj.spec ?? {};
  const devices: K8sObject[] = spec.devices ?? [];
  const where = spec.nodeName ? (
    <ObjectLink target={{ resource: "nodes", kind: "Node", namespace: "", name: spec.nodeName }} onOpen={onOpen} />
  ) : spec.allNodes ? (
    t("details.dra.allNodes")
  ) : spec.nodeSelector ? (
    <ValueTree value={spec.nodeSelector} />
  ) : (
    t("details.dra.perDevice")
  );
  return (
    <>
      <Section title="ResourceSlice">
        <Rows
          rows={[
            [t("details.dra.driver"), <Mono>{spec.driver}</Mono>],
            [t("details.dra.pool"), spec.pool && t("details.dra.poolInfo", { name: spec.pool.name, generation: spec.pool.generation ?? 0, count: spec.pool.resourceSliceCount ?? 1 })],
            [t("details.dra.node"), where],
          ]}
        />
      </Section>
      <Section title={t("details.dra.deviceCount", { count: devices.length })}>
        <MiniTable
          head={[t("details.dra.device"), t("details.dra.attributes"), t("details.dra.capacity")]}
          rows={devices.map((d) => {
            const attrs: Record<string, K8sObject> = d.attributes ?? d.basic?.attributes ?? {};
            const capacity: Record<string, K8sObject> = d.capacity ?? d.basic?.capacity ?? {};
            return [
              <span>
                <Mono>{d.name}</Mono>
                {d.nodeName && <span className="block text-xs text-muted-foreground">{d.nodeName}</span>}
              </span>,
              <div className="flex flex-col">
                {Object.entries(attrs).map(([k, a]) => (
                  <Mono key={k} className="break-all">
                    {k}={attrValue(a)}
                  </Mono>
                ))}
              </div>,
              <div className="flex flex-col">
                {Object.entries(capacity).map(([k, c]) => (
                  <Mono key={k}>
                    {k}={c.value}
                  </Mono>
                ))}
              </div>,
            ];
          })}
        />
      </Section>
    </>
  );
}
