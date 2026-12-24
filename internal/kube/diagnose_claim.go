package kube

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/labels"
)

// claim explains why a PersistentVolumeClaim is not bound; nothing for one
// that is.
func (g *diagnoser) claim(ctx context.Context, pvc *corev1.PersistentVolumeClaim) []Finding {
	name := pvc.Name
	params := map[string]string{"name": name}
	switch pvc.Status.Phase {
	case corev1.ClaimBound:
		return nil
	case corev1.ClaimLost:
		return []Finding{finding("pvc-lost", "error", "PersistentVolumeClaim "+name+" lost its volume", "PersistentVolume "+pvc.Spec.VolumeName+" is gone or belongs to another claim",
			"The data is only where the volume was; restore it from a backup, or create the claim anew.", params)}
	}
	evs, err := g.events(ctx, pvc.Namespace, string(pvc.UID))
	if err != nil {
		g.unread("events", err)
	}
	failed := limit(eventsWith(evs, "ProvisioningFailed"), 3)

	class, named := claimClass(pvc)
	if class == "" {
		detail, hint := `storage class "": only an existing volume without a class can be bound`, "Create a PersistentVolume that fits, or name a storage class that provisions one."
		if !named {
			detail = "it names no storage class, and the cluster has no default one"
		}
		return []Finding{finding("pvc-no-volume", "error", "No volume fits PersistentVolumeClaim "+name, detail, hint, params, g.volumes(ctx, pvc)...)}
	}
	params["class"] = class
	var sc *storagev1.StorageClass
	if g.mayRead("storage.k8s.io", "storageclasses", false) {
		sc, err = g.kc.StorageV1().StorageClasses().Get(ctx, class, metav1.GetOptions{})
		switch {
		case apierrors.IsNotFound(err):
			ev := g.volumes(ctx, pvc)
			if l, err := g.kc.StorageV1().StorageClasses().List(ctx, metav1.ListOptions{}); err == nil {
				names := []string{}
				for _, c := range l.Items {
					names = append(names, c.Name)
				}
				ev = append([]string{"storage classes: " + orNone(listed(names))}, ev...)
			}
			return []Finding{finding("pvc-class-missing", "error", "StorageClass "+class+" of PersistentVolumeClaim "+name+" does not exist", "no volume of that class fits either",
				"Use an existing class (the claim has to be created anew), or create the class or a volume of it.", params, ev...)}
		case err != nil:
			g.unread("storageclasses", err)
			sc = nil
		}
	}
	if len(failed) > 0 {
		return []Finding{finding("pvc-provision-failed", "error", "No volume can be made for PersistentVolumeClaim "+name, "storage class "+class,
			"The provisioner's message says why; access modes or sizes the storage does not offer, quotas and credentials are the usual causes.", params, failed...)}
	}
	if sc != nil {
		if sc.Provisioner == "kubernetes.io/no-provisioner" {
			return []Finding{finding("pvc-no-volume", "error", "No volume fits PersistentVolumeClaim "+name, "storage class "+class+" makes no volumes, it only binds existing ones",
				"Create a PersistentVolume that fits, or name a storage class that provisions one.", params, g.volumes(ctx, pvc)...)}
		}
		params["provisioner"] = sc.Provisioner
		if waitsForPod(pvc, sc) {
			return []Finding{g.waitingClaim(ctx, pvc, class)}
		}
		return []Finding{finding("pvc-provisioning", "warning", "PersistentVolumeClaim "+name+" waits for its provisioner", "storage class "+class+", provisioner "+sc.Provisioner,
			"If this lasts, check that the provisioner's pods run, and their logs.", params, limit(eventsWith(evs, "ExternalProvisioning", "Provisioning"), 2)...)}
	}
	return []Finding{finding("pvc-pending", "error", "PersistentVolumeClaim "+name+" is not bound", fmt.Sprintf("claim %s is %s (storage class %q)", name, pvc.Status.Phase, class),
		"Check that the storage class exists and its provisioner runs, or that a matching volume is there.", params, limit(eventMessages(evs, corev1.EventTypeWarning), 3)...)}
}

// waitsForPod reports whether a claim that is not bound waits for a pod that
// uses it to be scheduled, as its class wants it to.
func waitsForPod(pvc *corev1.PersistentVolumeClaim, sc *storagev1.StorageClass) bool {
	return sc.VolumeBindingMode != nil && *sc.VolumeBindingMode == storagev1.VolumeBindingWaitForFirstConsumer &&
		pvc.Annotations["volume.kubernetes.io/selected-node"] == ""
}

// waitingClaim is a claim whose class makes a volume only once a pod that uses
// it is scheduled: nothing is wrong until such a pod cannot be.
func (g *diagnoser) waitingClaim(ctx context.Context, pvc *corev1.PersistentVolumeClaim, class string) Finding {
	params := map[string]string{"name": pvc.Name, "class": class}
	for _, p := range g.claimUsers(ctx, pvc) {
		if p.Status.Phase == corev1.PodPending && p.Spec.NodeName == "" {
			params["pod"] = p.Name
			return finding("pvc-waiting-pod", "warning", "PersistentVolumeClaim "+pvc.Name+" waits for pod "+p.Name+", which is not scheduled", "storage class "+class+" makes the volume where the pod runs",
				"Diagnose the pod.", params)
		}
	}
	return finding("pvc-waiting", "info", "PersistentVolumeClaim "+pvc.Name+" waits for the first pod that uses it", "storage class "+class+" makes the volume where the pod runs (WaitForFirstConsumer)",
		"Nothing is wrong: it is bound once a pod uses it.", params)
}

// claimClass returns the storage class of a claim, and whether it names one:
// the old annotation goes before the field.
func claimClass(pvc *corev1.PersistentVolumeClaim) (class string, named bool) {
	if c, ok := pvc.Annotations[corev1.BetaStorageClassAnnotation]; ok {
		return c, true
	}
	if pvc.Spec.StorageClassName != nil {
		return *pvc.Spec.StorageClassName, true
	}
	return "", false
}

// claimUsers returns the pods that mount a claim and have not ended.
func (g *diagnoser) claimUsers(ctx context.Context, pvc *corev1.PersistentVolumeClaim) []corev1.Pod {
	if !g.mayRead("", "pods", true) {
		return nil
	}
	l, err := g.kc.CoreV1().Pods(pvc.Namespace).List(ctx, metav1.ListOptions{})
	if err != nil {
		g.unread("pods", err)
		return nil
	}
	return slices.DeleteFunc(l.Items, func(p corev1.Pod) bool {
		return p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed || !slices.ContainsFunc(p.Spec.Volumes, func(v corev1.Volume) bool {
			return v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == pvc.Name || v.Ephemeral != nil && p.Name+"-"+v.Name == pvc.Name
		})
	})
}

// volumes says why the cluster's free volumes do not fit a claim.
func (g *diagnoser) volumes(ctx context.Context, pvc *corev1.PersistentVolumeClaim) []string {
	if !g.mayRead("", "persistentvolumes", false) {
		return nil
	}
	l, err := g.kc.CoreV1().PersistentVolumes().List(ctx, metav1.ListOptions{})
	if err != nil {
		g.unread("persistentvolumes", err)
		return nil
	}
	var out []string
	for _, pv := range l.Items {
		if pv.Status.Phase == corev1.VolumeAvailable {
			out = append(out, "volume "+pv.Name+": "+volumeMismatch(&pv, pvc))
		}
	}
	if len(out) == 0 {
		return []string{"the cluster has no free PersistentVolume"}
	}
	return limit(out, maxListed)
}

func volumeMismatch(pv *corev1.PersistentVolume, pvc *corev1.PersistentVolumeClaim) string {
	var why []string
	class, _ := claimClass(pvc)
	if have := cmp.Or(pv.Annotations[corev1.BetaStorageClassAnnotation], pv.Spec.StorageClassName); have != class {
		why = append(why, fmt.Sprintf("storage class %q", have))
	}
	have, want := pv.Spec.Capacity[corev1.ResourceStorage], pvc.Spec.Resources.Requests[corev1.ResourceStorage]
	if have.Cmp(want) < 0 {
		why = append(why, "only "+have.String()+" of "+want.String())
	}
	for _, m := range pvc.Spec.AccessModes {
		if !slices.Contains(pv.Spec.AccessModes, m) {
			why = append(why, "no "+string(m))
		}
	}
	mode := func(m *corev1.PersistentVolumeMode) corev1.PersistentVolumeMode {
		if m == nil {
			return corev1.PersistentVolumeFilesystem
		}
		return *m
	}
	if mode(pv.Spec.VolumeMode) != mode(pvc.Spec.VolumeMode) {
		why = append(why, "volume mode "+string(mode(pv.Spec.VolumeMode)))
	}
	if pvc.Spec.Selector != nil {
		if s, err := metav1.LabelSelectorAsSelector(pvc.Spec.Selector); err == nil && !s.Matches(labels.Set(pv.Labels)) {
			why = append(why, "labels do not match the claim's selector")
		}
	}
	if pvc.Spec.VolumeName != "" && pvc.Spec.VolumeName != pv.Name {
		why = append(why, "the claim asks for volume "+pvc.Spec.VolumeName)
	}
	if ref := pv.Spec.ClaimRef; ref != nil && (ref.Name != pvc.Name || ref.Namespace != pvc.Namespace) {
		why = append(why, "reserved for claim "+ref.Namespace+"/"+ref.Name)
	}
	if len(why) == 0 {
		return "fits"
	}
	return strings.Join(why, ", ")
}
