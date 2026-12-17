// Details of RBAC objects and service accounts.
import { kindResource } from "@/utils/k8s";
import { list, MiniTable, Mono, ObjectLink, Rows, Section, type DetailProps, type K8sObject } from "./parts";

export function ServiceAccountDetails({ obj, onOpen }: DetailProps) {
  const ns = obj.metadata?.namespace ?? "";
  const secretLinks = (refs: K8sObject[] | undefined) =>
    (refs ?? []).length > 0 && (
      <div className="flex flex-wrap gap-2">
        {(refs as K8sObject[]).map((r) => (
          <ObjectLink key={r.name} target={{ resource: "secrets", kind: "Secret", namespace: ns, name: r.name }} onOpen={onOpen} />
        ))}
      </div>
    );
  return (
    <Section title="ServiceAccount">
      <Rows
        rows={[
          ["Automount token", obj.automountServiceAccountToken === false ? "no" : "yes"],
          ["Image pull secrets", secretLinks(obj.imagePullSecrets)],
          ["Token secrets", secretLinks(obj.secrets)],
        ]}
      />
    </Section>
  );
}

/** The rules of a Role or ClusterRole. */
export function RoleDetails({ obj }: DetailProps) {
  const rules: K8sObject[] = obj.rules ?? [];
  const agg = obj.aggregationRule?.clusterRoleSelectors as K8sObject[] | undefined;
  return (
    <>
      {agg && agg.length > 0 && (
        <Section title="Aggregation">
          <Rows rows={[["From roles with", <Mono>{list(agg.map((s) => Object.entries(s.matchLabels ?? {}).map(([k, v]) => `${k}=${v}`).join(",")))}</Mono>]]} />
        </Section>
      )}
      <Section title={`Rules (${rules.length})`}>
        {rules.length === 0 ? (
          <p className="text-sm text-muted-foreground">No rules.</p>
        ) : (
          <MiniTable
            head={["Resources", "Verbs", "API groups", "Names"]}
            rows={rules.map((r) => [
              r.nonResourceURLs ? <Mono>{list(r.nonResourceURLs)}</Mono> : list(r.resources),
              <Mono>{list(r.verbs)}</Mono>,
              r.nonResourceURLs ? "" : list((r.apiGroups ?? []).map((g: string) => (g === "" ? "core" : g))),
              list(r.resourceNames),
            ])}
          />
        )}
      </Section>
    </>
  );
}

/** A RoleBinding or ClusterRoleBinding: the role and who gets it. */
export function BindingDetails({ obj, onOpen }: DetailProps) {
  const ref = obj.roleRef ?? {};
  const ns = obj.metadata?.namespace ?? "";
  const subjects: K8sObject[] = obj.subjects ?? [];
  const roleNS = ref.kind === "ClusterRole" ? "" : ns;
  return (
    <>
      <Section title="Role">
        <Rows
          rows={[
            [
              "Role",
              <span>
                <span className="text-muted-foreground">{ref.kind} </span>
                <ObjectLink target={{ resource: kindResource("rbac.authorization.k8s.io/v1", ref.kind ?? "Role"), kind: ref.kind, namespace: roleNS, name: ref.name }} onOpen={onOpen} />
              </span>,
            ],
          ]}
        />
      </Section>
      <Section title={`Subjects (${subjects.length})`}>
        <MiniTable
          head={["Kind", "Name", "Namespace"]}
          rows={subjects.map((s) => [
            s.kind,
            s.kind === "ServiceAccount" ? (
              <ObjectLink target={{ resource: "serviceaccounts", kind: "ServiceAccount", namespace: s.namespace ?? ns, name: s.name }} onOpen={onOpen} />
            ) : (
              s.name
            ),
            s.namespace ?? (s.kind === "ServiceAccount" ? ns : ""),
          ])}
        />
      </Section>
    </>
  );
}
