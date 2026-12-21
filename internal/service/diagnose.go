package service

import (
	"context"
	"fmt"
	"slices"

	"github.com/fqix/theseus/internal/kube"
	"github.com/fqix/theseus/internal/prom"
)

// Diagnosis says why a pod or a workload is not healthy; see kube.Diagnosis.
type (
	Diagnosis    = kube.Diagnosis
	PodDiagnosis = kube.PodDiagnosis
	Finding      = kube.Finding
)

// Diagnose diagnoses a pod, or a workload and its unhealthy pods. It only
// reads, so it works on read-only connections too.
func (s *BrowseService) Diagnose(ctx context.Context, ref ObjectRef) (Diagnosis, error) {
	cl, r, _, err := s.object(ctx, ref)
	if err != nil {
		return Diagnosis{}, err
	}
	gk := r.GVK.GroupKind()
	if !slices.Contains(kube.DiagnoseKinds, gk.Kind) || (gk.Group != "" && gk.Group != "apps" && gk.Group != "batch") {
		return Diagnosis{}, fmt.Errorf("%s cannot be diagnosed", gk.Kind)
	}
	o := kube.DiagnoseOptions{
		MemoryPeak: func(ctx context.Context, ns, pod, container string) (float64, bool) {
			_, t, missing, err := s.prometheus(ctx, ref.ConnID)
			if err != nil || missing != nil {
				return 0, false
			}
			return prom.MemoryPeak(ctx, cl.Kube, t, ns, pod, container)
		},
	}
	return kube.Diagnose(ctx, cl.Kube, gk.Kind, ref.Namespace, ref.Name, o)
}
