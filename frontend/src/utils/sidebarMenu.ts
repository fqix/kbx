// The resource menu under a connection, laid out like Lens's cluster sidebar:
// fixed entries in a fixed order, built-in types Lens does not list are left
// out, and custom resources are grouped by API group.
import {
  ActivityIcon,
  BoxesIcon,
  CpuIcon,
  DatabaseIcon,
  Grid2x2Icon,
  HeartPulseIcon,
  LayoutDashboardIcon,
  NetworkIcon,
  PackageIcon,
  PuzzleIcon,
  ServerIcon,
  ShieldIcon,
  SlidersHorizontalIcon,
  type LucideIcon,
} from "lucide-react";

/** A clickable entry: a page of Theseus or a resource type, keyed like the backend's categories (name, or name.group). */
export type MenuLeaf = { label: string } & ({ page: "overview" } | { page: "health" } | { page: "helm"; view: "releases" | "charts" } | { type: string });

/** A group inside a top-level group, such as Network's Gateway API. */
export type MenuSub = { label: string; items: MenuLeaf[] };

/** A top-level row: a leaf, or a group of leaves and subgroups. */
export type MenuTop = { icon: LucideIcon } & (MenuLeaf | { label: string; items: (MenuLeaf | MenuSub)[]; crds?: true });

const t = (type: string, label: string): MenuLeaf => ({ type, label });

export const SIDEBAR_MENU: MenuTop[] = [
  { label: "Cluster", page: "overview", icon: LayoutDashboardIcon },
  { label: "Health", page: "health", icon: HeartPulseIcon },
  { ...t("nodes", "Nodes"), icon: ServerIcon },
  {
    label: "Workloads",
    icon: BoxesIcon,
    items: [
      { label: "Overview", page: "overview" },
      t("pods", "Pods"),
      t("deployments.apps", "Deployments"),
      t("daemonsets.apps", "Daemon Sets"),
      t("statefulsets.apps", "Stateful Sets"),
      t("replicasets.apps", "Replica Sets"),
      t("replicationcontrollers", "Replication Controllers"),
      t("jobs.batch", "Jobs"),
      t("cronjobs.batch", "Cron Jobs"),
    ],
  },
  {
    label: "Config",
    icon: SlidersHorizontalIcon,
    items: [
      t("configmaps", "Config Maps"),
      t("secrets", "Secrets"),
      t("resourcequotas", "Resource Quotas"),
      t("limitranges", "Limit Ranges"),
      t("horizontalpodautoscalers.autoscaling", "Horizontal Pod Autoscalers"),
      t("verticalpodautoscalers.autoscaling.k8s.io", "Vertical Pod Autoscalers"),
      t("poddisruptionbudgets.policy", "Pod Disruption Budgets"),
      t("priorityclasses.scheduling.k8s.io", "Priority Classes"),
      t("runtimeclasses.node.k8s.io", "Runtime Classes"),
      t("leases.coordination.k8s.io", "Leases"),
      t("mutatingwebhookconfigurations.admissionregistration.k8s.io", "Mutating Webhook Configurations"),
      t("validatingwebhookconfigurations.admissionregistration.k8s.io", "Validating Webhook Configurations"),
      {
        label: "Admission Policies",
        items: [
          t("validatingadmissionpolicies.admissionregistration.k8s.io", "Validating Admission Policies"),
          t("validatingadmissionpolicybindings.admissionregistration.k8s.io", "Validating Admission Policy Bindings"),
          t("mutatingadmissionpolicies.admissionregistration.k8s.io", "Mutating Admission Policies"),
          t("mutatingadmissionpolicybindings.admissionregistration.k8s.io", "Mutating Admission Policy Bindings"),
        ],
      },
    ],
  },
  {
    label: "Network",
    icon: NetworkIcon,
    items: [
      t("services", "Services"),
      t("endpoints", "Endpoints"),
      t("ingresses.networking.k8s.io", "Ingresses"),
      t("ingressclasses.networking.k8s.io", "Ingress Classes"),
      t("networkpolicies.networking.k8s.io", "Network Policies"),
      {
        // custom resources, shown only where they are installed
        label: "Gateway API",
        items: [
          t("gatewayclasses.gateway.networking.k8s.io", "Gateway Classes"),
          t("gateways.gateway.networking.k8s.io", "Gateways"),
          t("listenersets.gateway.networking.k8s.io", "Listener Sets"),
          t("httproutes.gateway.networking.k8s.io", "HTTP Routes"),
          t("grpcroutes.gateway.networking.k8s.io", "GRPC Routes"),
          t("tlsroutes.gateway.networking.k8s.io", "TLS Routes"),
          t("tcproutes.gateway.networking.k8s.io", "TCP Routes"),
          t("udproutes.gateway.networking.k8s.io", "UDP Routes"),
          t("referencegrants.gateway.networking.k8s.io", "Reference Grants"),
          t("backendtlspolicies.gateway.networking.k8s.io", "Backend TLS Policies"),
        ],
      },
    ],
  },
  {
    label: "Storage",
    icon: DatabaseIcon,
    items: [t("persistentvolumeclaims", "Persistent Volume Claims"), t("persistentvolumes", "Persistent Volumes"), t("storageclasses.storage.k8s.io", "Storage Classes")],
  },
  {
    // dynamic resource allocation (resource.k8s.io), hidden on clusters without it
    label: "Dynamic Resources",
    icon: CpuIcon,
    items: [
      t("resourceclaims.resource.k8s.io", "Resource Claims"),
      t("resourceclaimtemplates.resource.k8s.io", "Resource Claim Templates"),
      t("deviceclasses.resource.k8s.io", "Device Classes"),
      t("resourceslices.resource.k8s.io", "Resource Slices"),
      t("devicetaintrules.resource.k8s.io", "Device Taint Rules"),
    ],
  },
  { ...t("namespaces", "Namespaces"), icon: Grid2x2Icon },
  { ...t("events", "Events"), icon: ActivityIcon },
  {
    label: "Helm",
    icon: PackageIcon,
    items: [
      { label: "Charts", page: "helm", view: "charts" },
      { label: "Releases", page: "helm", view: "releases" },
    ],
  },
  {
    label: "Access Control",
    icon: ShieldIcon,
    items: [
      t("serviceaccounts", "Service Accounts"),
      t("clusterroles.rbac.authorization.k8s.io", "Cluster Roles"),
      t("roles.rbac.authorization.k8s.io", "Roles"),
      t("clusterrolebindings.rbac.authorization.k8s.io", "Cluster Role Bindings"),
      t("rolebindings.rbac.authorization.k8s.io", "Role Bindings"),
      t("podsecuritypolicies.policy", "Pod Security Policies"),
    ],
  },
  { label: "Custom Resources", icon: PuzzleIcon, items: [t("customresourcedefinitions.apiextensions.k8s.io", "Definitions")], crds: true },
];

/** The key a resource type has in the menu. */
export const typeKey = (rt: { name: string; group: string }) => (rt.group ? `${rt.name}.${rt.group}` : rt.name);

/** Resource types the fixed entries of the menu use. */
export const MENU_TYPES = new Set(
  SIDEBAR_MENU.flatMap((m) => ("items" in m ? m.items : [m]))
    .flatMap((l) => ("items" in l ? l.items : [l]))
    .flatMap((l) => ("type" in l ? [l.type] : [])),
);

/** Whether the menu shows a resource type: a fixed entry, or a custom resource. */
export const inMenu = (rt: { name: string; group: string; category: string }) => MENU_TYPES.has(typeKey(rt)) || rt.category === "Custom Resources";
