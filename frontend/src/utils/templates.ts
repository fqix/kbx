// Starting points for new objects in Apply YAML. Names are placeholders to edit.
// Each template is a file in src/templates; this list sets their order and names.
import { t, type MessageKey } from "@/i18n";
import pod from "@/templates/pod.yaml?raw";
import deployment from "@/templates/deployment.yaml?raw";
import statefulset from "@/templates/statefulset.yaml?raw";
import daemonset from "@/templates/daemonset.yaml?raw";
import service from "@/templates/service.yaml?raw";
import ingress from "@/templates/ingress.yaml?raw";
import networkpolicy from "@/templates/networkpolicy.yaml?raw";
import configmap from "@/templates/configmap.yaml?raw";
import secret from "@/templates/secret.yaml?raw";
import job from "@/templates/job.yaml?raw";
import cronjob from "@/templates/cronjob.yaml?raw";
import gpuJob from "@/templates/gpu-job.yaml?raw";
import vllm from "@/templates/vllm.yaml?raw";
import persistentvolumeclaim from "@/templates/persistentvolumeclaim.yaml?raw";
import storageclass from "@/templates/storageclass.yaml?raw";
import namespace from "@/templates/namespace.yaml?raw";
import serviceaccountRole from "@/templates/serviceaccount-role.yaml?raw";
import horizontalpodautoscaler from "@/templates/horizontalpodautoscaler.yaml?raw";
import poddisruptionbudget from "@/templates/poddisruptionbudget.yaml?raw";
import resourcequota from "@/templates/resourcequota.yaml?raw";
import limitrange from "@/templates/limitrange.yaml?raw";
import priorityclass from "@/templates/priorityclass.yaml?raw";

// templates named by a description rather than a kind
const DESCRIBED: Record<string, MessageKey> = {
  "ServiceAccount with a Role": "resource.apply.templateServiceAccountRole",
  "Job with a GPU": "resource.apply.templateGpuJob",
  "vLLM inference server": "resource.apply.templateVllm",
};

/** A template's name as shown: a kind name, or a translated description. */
export function templateLabel(name: string): string {
  const key = DESCRIBED[name];
  return key ? t(key) : name;
}

export const TEMPLATES: { name: string; yaml: string }[] = [
  { name: "Pod", yaml: pod },
  { name: "Deployment", yaml: deployment },
  { name: "StatefulSet", yaml: statefulset },
  { name: "DaemonSet", yaml: daemonset },
  { name: "Service", yaml: service },
  { name: "Ingress", yaml: ingress },
  { name: "NetworkPolicy", yaml: networkpolicy },
  { name: "ConfigMap", yaml: configmap },
  { name: "Secret", yaml: secret },
  { name: "Job", yaml: job },
  { name: "CronJob", yaml: cronjob },
  { name: "Job with a GPU", yaml: gpuJob },
  { name: "vLLM inference server", yaml: vllm },
  { name: "PersistentVolumeClaim", yaml: persistentvolumeclaim },
  { name: "StorageClass", yaml: storageclass },
  { name: "Namespace", yaml: namespace },
  { name: "ServiceAccount with a Role", yaml: serviceaccountRole },
  { name: "HorizontalPodAutoscaler", yaml: horizontalpodautoscaler },
  { name: "PodDisruptionBudget", yaml: poddisruptionbudget },
  { name: "ResourceQuota", yaml: resourcequota },
  { name: "LimitRange", yaml: limitrange },
  { name: "PriorityClass", yaml: priorityclass },
];
