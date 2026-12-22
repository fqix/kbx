package prom

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"k8s.io/client-go/kubernetes"
)

// GPU usage comes from NVIDIA's DCGM exporter. Its 4.9.0 release renamed the
// fields and changed some units (percent to ratio, MiB to bytes); both names
// are asked for, the old ones scaled to the new units.
//
// A series names its GPU by node (hostname, Hostname before 4.x, neither with
// -n), index (gpu), UUID and MIG instance (GPU_I_ID). A GPU that pods share
// by time-slicing repeats for each of them, so series are first reduced to
// one per GPU.
//
// The exporter adds the namespace and pod that hold a GPU. When Prometheus
// scrapes it with honor_labels off (the chart's default), they clash with the
// exporter's own target labels and become exported_namespace and
// exported_pod; a GPU that no pod holds (or whose pod the exporter cannot
// tell) carries the exporter's own namespace and pod, see notExporter.

type dcgmField struct {
	name, old string
	scale     float64 // turns the old unit into the new one
}

var (
	dcgmUtil    = dcgmField{"DCGM_FI_DEV_GPU_UTIL_RATIO", "DCGM_FI_DEV_GPU_UTIL", 0.01}
	dcgmMemUsed = dcgmField{"DCGM_FI_DEV_FB_USED_BYTES", "DCGM_FI_DEV_FB_USED", 1 << 20}
	dcgmMemFree = dcgmField{"DCGM_FI_DEV_FB_FREE_BYTES", "DCGM_FI_DEV_FB_FREE", 1 << 20}
	dcgmMemRsvd = dcgmField{"DCGM_FI_DEV_FB_RESERVED_BYTES", "DCGM_FI_DEV_FB_RESERVED", 1 << 20} // kept by the driver; not in the defaults before 4.9.0
	dcgmTemp    = dcgmField{"DCGM_FI_DEV_GPU_TEMP_CELSIUS", "DCGM_FI_DEV_GPU_TEMP", 1}
	dcgmPower   = dcgmField{"DCGM_FI_DEV_BOARD_POWER_WATTS", "DCGM_FI_DEV_POWER_USAGE", 1}
)

// notExporter leaves out the series whose namespace and pod are the exporter's
// own: those Prometheus gave its target, which up has too. It binds tighter
// than or.
const notExporter = " unless on (job, instance, namespace, pod) up"

// gpuLabels tell GPUs and MIG instances apart.
const gpuLabels = "hostname, Hostname, gpu, UUID, GPU_I_ID"

// query reduces the series that any of sels finds to one per GPU (keeping the
// labels in by as well), then aggregates them with agg ("" for none). The two
// names are merged per GPU before that, as nodes may run exporters of
// different versions.
func (f dcgmField) query(agg, by string, sels []string) string {
	one := func(name string) string {
		alts := make([]string, len(sels))
		for i, s := range sels {
			alts[i] = name + s
		}
		return fmt.Sprintf("max by (%s) (%s)", by, strings.Join(alts, " or "))
	}
	q := one(f.name) + " or " + one(f.old)
	if f.scale != 1 {
		q += " * " + strconv.FormatFloat(f.scale, 'g', -1, 64)
	}
	if agg != "" {
		q = agg + "(" + q + ")"
	}
	return q
}

// gpuSelectors returns what to put after a metric to find the GPUs of a
// request, as alternatives; nil when GPUs are not shown for its kind. A
// namespace is left out: the exporter's own one would hold every idle GPU.
func gpuSelectors(r Request) []string {
	switch r.Kind {
	case "cluster":
		return []string{""}
	case "node":
		return []string{fmt.Sprintf(`{hostname=%q}`, r.Name), fmt.Sprintf(`{Hostname=%q}`, r.Name)}
	case "pod":
		return []string{
			fmt.Sprintf(`{exported_namespace=%q,exported_pod=%q}`, r.Namespace, r.Name),
			fmt.Sprintf(`{namespace=%q,pod=%q}`, r.Namespace, r.Name) + notExporter,
		}
	case "pods":
		re := podsRegexp(r.Pods)
		return []string{
			fmt.Sprintf(`{exported_namespace=%q,exported_pod=~%q}`, r.Namespace, re),
			fmt.Sprintf(`{namespace=%q,pod=~%q}`, r.Namespace, re) + notExporter,
		}
	}
	return nil
}

// GPUDevice is the current usage of one GPU, or of one MIG instance. A value
// the exporter does not give is nil.
type GPUDevice struct {
	Node        string   `json:"node"`
	Index       string   `json:"index"`              // the GPU's index on its node
	Instance    string   `json:"instance,omitempty"` // MIG instance ID
	UUID        string   `json:"uuid,omitempty"`
	Model       string   `json:"model,omitempty"`
	Util        *float64 `json:"util"`         // 0 to 1
	MemoryUsed  *float64 `json:"memory_used"`  // bytes
	MemoryTotal *float64 `json:"memory_total"` // bytes, used, free and, where given, reserved
	Temperature *float64 `json:"temperature"`  // °C
	Power       *float64 `json:"power"`        // W
}

// GPUPodUsage is the current usage of the GPUs a pod holds: the average
// utilization and the memory used. A GPU shared by time-slicing counts in
// full for each pod.
type GPUPodUsage struct {
	Namespace  string   `json:"namespace"`
	Name       string   `json:"name"`
	GPUs       int      `json:"gpus"`
	Util       *float64 `json:"util"`
	MemoryUsed *float64 `json:"memory_used"`
}

// GPUUsage is the current usage of the cluster's GPUs, or why there is none
// (Available false is not a failure: there may be no DCGM exporter).
type GPUUsage struct {
	Available bool          `json:"available"`
	Error     string        `json:"error,omitempty"`
	Source    string        `json:"source,omitempty"`
	Devices   []GPUDevice   `json:"devices"`
	Pods      []GPUPodUsage `json:"pods"`
}

// Sample is one series of an instant query.
type Sample struct {
	Labels map[string]string
	Value  float64
}

// Instant runs an instant query through the service proxy.
func Instant(ctx context.Context, kc kubernetes.Interface, t Target, query string) ([]Sample, error) {
	raw, err := kc.CoreV1().RESTClient().Get().AbsPath(t.path("query")).
		Param("query", query).
		Param("time", strconv.FormatInt(time.Now().Unix(), 10)).
		Do(ctx).Raw()
	if err != nil {
		return nil, err
	}
	var pr struct {
		Status string `json:"status"`
		Error  string `json:"error"`
		Data   struct {
			Result []struct {
				Metric map[string]string `json:"metric"`
				Value  [2]any            `json:"value"`
			} `json:"result"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &pr); err != nil {
		return nil, fmt.Errorf("not a Prometheus answer: %w", err)
	}
	if pr.Status != "success" {
		return nil, fmt.Errorf("prometheus: %s", pr.Error)
	}
	var out []Sample
	for _, r := range pr.Data.Result {
		str, _ := r.Value[1].(string)
		f, err := strconv.ParseFloat(str, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			continue
		}
		out = append(out, Sample{Labels: r.Metric, Value: f})
	}
	return out, nil
}

// GPUs returns the current usage of the cluster's GPUs and of the pods that
// hold them, from the DCGM exporter's metrics in Prometheus at t.
func GPUs(ctx context.Context, kc kubernetes.Interface, t Target) (GPUUsage, error) {
	devBy := gpuLabels + ", modelName"
	// the pod labels are moved back where honor_labels moved them away
	podSel := func(name string) string {
		held := name + `{exported_pod!=""} or ` + name + notExporter
		return fmt.Sprintf(`label_replace(label_replace(%s, "namespace", "$1", "exported_namespace", "(.+)"), "pod", "$1", "exported_pod", "(.+)")`, held)
	}
	podQuery := func(f dcgmField) string {
		by := gpuLabels + ", namespace, pod"
		q := fmt.Sprintf("max by (%s) (%s) or max by (%s) (%s)", by, podSel(f.name), by, podSel(f.old))
		if f.scale != 1 {
			q += " * " + strconv.FormatFloat(f.scale, 'g', -1, 64)
		}
		return q
	}
	queries := map[string]string{
		"util":     dcgmUtil.query("", devBy, []string{""}),
		"used":     dcgmMemUsed.query("", devBy, []string{""}),
		"free":     dcgmMemFree.query("", devBy, []string{""}),
		"reserved": dcgmMemRsvd.query("", devBy, []string{""}),
		"temp":     dcgmTemp.query("", devBy, []string{""}),
		"power":    dcgmPower.query("", devBy, []string{""}),
		"pod_util": podQuery(dcgmUtil),
		"pod_used": podQuery(dcgmMemUsed),
	}
	results := map[string][]Sample{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	var firstErr error
	for name, q := range queries {
		wg.Go(func() {
			s, err := Instant(ctx, kc, t, q)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return
			}
			results[name] = s
		})
	}
	wg.Wait()
	empty := GPUUsage{Source: t.String(), Devices: []GPUDevice{}, Pods: []GPUPodUsage{}}
	if len(results) == 0 && firstErr != nil {
		empty.Error = fmt.Sprintf("query Prometheus at %s: %v", t, firstErr)
		return empty, nil
	}
	u := gpuUsage(results)
	if len(u.Devices) == 0 {
		empty.Error = "Prometheus at " + t.String() + " has no metrics of NVIDIA's DCGM exporter"
		return empty, nil
	}
	u.Available, u.Source = true, t.String()
	return u, nil
}

// gpuUsage puts the answers of the queries of GPUs together.
func gpuUsage(results map[string][]Sample) GPUUsage {
	u := GPUUsage{Devices: []GPUDevice{}, Pods: []GPUPodUsage{}}
	node := func(l map[string]string) string { return cmp.Or(l["hostname"], l["Hostname"]) }
	devKey := func(l map[string]string) string {
		return node(l) + "\x00" + l["gpu"] + "\x00" + l["UUID"] + "\x00" + l["GPU_I_ID"]
	}
	devices := map[string]*GPUDevice{}
	device := func(l map[string]string) *GPUDevice {
		k := devKey(l)
		if devices[k] == nil {
			devices[k] = &GPUDevice{Node: node(l), Index: l["gpu"], Instance: l["GPU_I_ID"]}
		}
		d := devices[k]
		d.UUID, d.Model = cmp.Or(d.UUID, l["UUID"]), cmp.Or(d.Model, l["modelName"])
		return d
	}
	set := func(name string, field func(*GPUDevice) **float64) {
		for _, s := range results[name] {
			v := s.Value
			*field(device(s.Labels)) = &v
		}
	}
	set("util", func(d *GPUDevice) **float64 { return &d.Util })
	set("used", func(d *GPUDevice) **float64 { return &d.MemoryUsed })
	set("temp", func(d *GPUDevice) **float64 { return &d.Temperature })
	set("power", func(d *GPUDevice) **float64 { return &d.Power })
	reserved := map[string]float64{}
	for _, s := range results["reserved"] {
		reserved[devKey(s.Labels)] = s.Value
	}
	for _, s := range results["free"] {
		if d := device(s.Labels); d.MemoryUsed != nil {
			total := *d.MemoryUsed + s.Value + reserved[devKey(s.Labels)]
			d.MemoryTotal = &total
		}
	}
	for _, d := range devices {
		u.Devices = append(u.Devices, *d)
	}
	slices.SortFunc(u.Devices, func(a, b GPUDevice) int {
		return cmp.Or(strings.Compare(a.Node, b.Node), compareIndex(a.Index, b.Index), compareIndex(a.Instance, b.Instance))
	})

	type podAcc struct {
		util, used   float64
		nUtil, nUsed int
		gpus         map[string]bool
	}
	pods := map[[2]string]*podAcc{}
	add := func(name string, f func(a *podAcc, v float64)) {
		for _, s := range results[name] {
			k := [2]string{s.Labels["namespace"], s.Labels["pod"]}
			if k[1] == "" {
				continue
			}
			if pods[k] == nil {
				pods[k] = &podAcc{gpus: map[string]bool{}}
			}
			pods[k].gpus[devKey(s.Labels)] = true
			f(pods[k], s.Value)
		}
	}
	add("pod_util", func(a *podAcc, v float64) { a.util += v; a.nUtil++ })
	add("pod_used", func(a *podAcc, v float64) { a.used += v; a.nUsed++ })
	for k, a := range pods {
		p := GPUPodUsage{Namespace: k[0], Name: k[1], GPUs: len(a.gpus)}
		if a.nUtil > 0 {
			avg := a.util / float64(a.nUtil)
			p.Util = &avg
		}
		if a.nUsed > 0 {
			used := a.used
			p.MemoryUsed = &used
		}
		u.Pods = append(u.Pods, p)
	}
	slices.SortFunc(u.Pods, func(a, b GPUPodUsage) int {
		return cmp.Or(strings.Compare(a.Namespace, b.Namespace), strings.Compare(a.Name, b.Name))
	})
	return u
}

// compareIndex orders GPU indexes as numbers where they are.
func compareIndex(a, b string) int {
	x, errA := strconv.Atoi(a)
	y, errB := strconv.Atoi(b)
	if errA == nil && errB == nil {
		return x - y
	}
	return strings.Compare(a, b)
}
