// Icons for resource categories and the common built-in resource types.
import {
  ActivityIcon,
  ArchiveIcon,
  ArrowUpWideNarrowIcon,
  BoxIcon,
  BoxesIcon,
  BrickWallIcon,
  CirclePlayIcon,
  ClockIcon,
  CopyIcon,
  CpuIcon,
  CrosshairIcon,
  DatabaseIcon,
  FileTextIcon,
  GaugeIcon,
  GlobeIcon,
  Grid2x2Icon,
  HardDriveDownloadIcon,
  HardDriveIcon,
  IdCardIcon,
  KeyRoundIcon,
  LayersIcon,
  Link2Icon,
  LinkIcon,
  ListOrderedIcon,
  NetworkIcon,
  PlugIcon,
  PuzzleIcon,
  RocketIcon,
  RulerIcon,
  ServerCogIcon,
  ServerIcon,
  ShieldAlertIcon,
  ShieldIcon,
  SignpostIcon,
  SlidersHorizontalIcon,
  TableIcon,
  TimerIcon,
  TrendingUpIcon,
  UserIcon,
  WaypointsIcon,
  WorkflowIcon,
  type LucideIcon,
} from "lucide-react";

/** Icons of the categories the backend groups resource types into. */
const CATEGORY_ICONS: Record<string, LucideIcon> = {
  Workloads: BoxesIcon,
  Network: NetworkIcon,
  Config: SlidersHorizontalIcon,
  Storage: DatabaseIcon,
  Access: ShieldIcon,
  Cluster: ServerIcon,
  Other: LayersIcon,
  "Custom Resources": PuzzleIcon,
};

/**
 * Icons of built-in resource types, keyed like the backend's categories: the
 * name for the core group, name.group for the others (so metrics.k8s.io's
 * "pods" does not look like real pods).
 */
const RESOURCE_ICONS: Record<string, LucideIcon> = {
  pods: BoxIcon,
  "deployments.apps": RocketIcon,
  "replicasets.apps": CopyIcon,
  "statefulsets.apps": ListOrderedIcon,
  "daemonsets.apps": ServerCogIcon,
  "jobs.batch": CirclePlayIcon,
  "cronjobs.batch": ClockIcon,
  replicationcontrollers: CopyIcon,
  services: WaypointsIcon,
  endpoints: CrosshairIcon,
  "endpointslices.discovery.k8s.io": CrosshairIcon,
  "ingresses.networking.k8s.io": GlobeIcon,
  "ingressclasses.networking.k8s.io": SignpostIcon,
  "networkpolicies.networking.k8s.io": BrickWallIcon,
  configmaps: FileTextIcon,
  secrets: KeyRoundIcon,
  resourcequotas: GaugeIcon,
  limitranges: RulerIcon,
  "horizontalpodautoscalers.autoscaling": TrendingUpIcon,
  "poddisruptionbudgets.policy": ShieldAlertIcon,
  "priorityclasses.scheduling.k8s.io": ArrowUpWideNarrowIcon,
  persistentvolumeclaims: HardDriveDownloadIcon,
  persistentvolumes: HardDriveIcon,
  "storageclasses.storage.k8s.io": ArchiveIcon,
  "volumeattachments.storage.k8s.io": LinkIcon,
  "csidrivers.storage.k8s.io": PlugIcon,
  "csinodes.storage.k8s.io": PlugIcon,
  "csistoragecapacities.storage.k8s.io": GaugeIcon,
  serviceaccounts: UserIcon,
  "roles.rbac.authorization.k8s.io": IdCardIcon,
  "clusterroles.rbac.authorization.k8s.io": IdCardIcon,
  "rolebindings.rbac.authorization.k8s.io": Link2Icon,
  "clusterrolebindings.rbac.authorization.k8s.io": Link2Icon,
  nodes: ServerIcon,
  namespaces: Grid2x2Icon,
  events: ActivityIcon,
  "customresourcedefinitions.apiextensions.k8s.io": PuzzleIcon,
  "apiservices.apiregistration.k8s.io": WorkflowIcon,
  "leases.coordination.k8s.io": TimerIcon,
  "runtimeclasses.node.k8s.io": CpuIcon,
};

/** The icon of a resource category; unknown categories get a generic one. */
export function categoryIcon(category: string): LucideIcon {
  return CATEGORY_ICONS[category] ?? LayersIcon;
}

/** The icon of a resource type; types without their own icon get a table. */
export function resourceIcon(name: string, group: string): LucideIcon {
  return RESOURCE_ICONS[group ? `${name}.${group}` : name] ?? TableIcon;
}

/** resourceIcon for a resource string as the backend writes it: "pods" or "deployments.v1.apps". */
export function resourceIconOf(resource: string): LucideIcon {
  const [name, , ...group] = resource.split(".");
  return resourceIcon(name, group.join("."));
}
