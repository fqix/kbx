package service

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/duration"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/yaml"

	"github.com/fqix/kbx/internal/cluster"
	"github.com/fqix/kbx/internal/kube"
	"github.com/fqix/kbx/internal/sanitize"
)

// Events emitted by BrowseService.
const (
	EventChanged = "kbx:changed" // ChangedEvent: a watched list changed
	EventLog     = "kbx:log"     // LogEvent: a chunk of a followed log
)

// ChangedEvent says that the list behind a watch changed; the frontend reloads
// it. Ended means the server closed the watch (timeout, dropped session): the
// frontend reloads and starts a new one.
type ChangedEvent struct {
	Watch string `json:"watch"`
	Ended bool   `json:"ended,omitempty"`
}

// LogEvent carries new lines of a followed log, or its end.
type LogEvent struct {
	Stream string `json:"stream"`
	Text   string `json:"text,omitempty"`
	Done   bool   `json:"done,omitempty"`
	Error  string `json:"error,omitempty"`
}

// BrowseService lets the GUI browse a cluster: resource types, tables, YAML,
// events and logs. It keeps one client per connection across calls.
type BrowseService struct {
	core *Core

	mu      sync.Mutex
	factory *cluster.Factory
	streams map[string]*stream // watches and log follows, by ID
}

// NewBrowseService creates a BrowseService.
func NewBrowseService(c *Core) *BrowseService {
	return &BrowseService{core: c, streams: map[string]*stream{}}
}

// ServiceShutdown stops all streams and remote sessions. Wails calls it when
// the app quits; lifecycle methods are not exposed to the frontend.
func (s *BrowseService) ServiceShutdown() error {
	s.mu.Lock()
	for id, st := range s.streams {
		st.cancel()
		delete(s.streams, id)
	}
	f := s.factory
	s.mu.Unlock()
	if f != nil {
		f.Close()
	}
	return nil
}

// clients returns ready clients for a connection, setting up its remote
// session first if needed.
func (s *BrowseService) clients(ctx context.Context, connID string) (*cluster.Clients, error) {
	cfg, err := s.core.load()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.factory == nil {
		s.factory = cluster.NewFactory(cfg, cluster.Options{
			Secrets:     s.core.secretGetter(),
			Dist:        s.core.opts.Dist,
			Interactive: true,
			LauncherEnv: s.core.opts.LauncherEnv,
		})
	} else {
		s.factory.Update(cfg)
	}
	cl, err := s.factory.Get(connID)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	wctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	if err := cl.Warm(wctx); err != nil {
		return nil, err
	}
	return cl, nil
}

// ResourceType is an entry of the sidebar's resource tree.
type ResourceType struct {
	Name       string   `json:"name"`     // plural, e.g. deployments
	Resource   string   `json:"resource"` // name to pass back, e.g. deployments.v1.apps
	Kind       string   `json:"kind"`
	Group      string   `json:"group"`
	Version    string   `json:"version"`
	Namespaced bool     `json:"namespaced"`
	ShortNames []string `json:"short_names"`
	Category   string   `json:"category"`
}

// Categories in the order the tree shows them.
var categoryOrder = []string{"Workloads", "Network", "Config", "Storage", "Access", "Cluster", "Other", "Custom Resources"}

var categoryOf = map[string]string{
	"pods": "Workloads", "deployments": "Workloads", "statefulsets": "Workloads", "daemonsets": "Workloads",
	"replicasets": "Workloads", "jobs": "Workloads", "cronjobs": "Workloads", "replicationcontrollers": "Workloads",
	"services": "Network", "endpoints": "Network", "endpointslices": "Network", "ingresses": "Network",
	"ingressclasses": "Network", "networkpolicies": "Network",
	"configmaps": "Config", "secrets": "Config", "resourcequotas": "Config", "limitranges": "Config",
	"horizontalpodautoscalers": "Config", "poddisruptionbudgets": "Config", "priorityclasses": "Config",
	"persistentvolumeclaims": "Storage", "persistentvolumes": "Storage", "storageclasses": "Storage",
	"volumeattachments": "Storage", "csidrivers": "Storage", "csinodes": "Storage", "csistoragecapacities": "Storage",
	"serviceaccounts": "Access", "roles": "Access", "rolebindings": "Access", "clusterroles": "Access", "clusterrolebindings": "Access",
	"nodes": "Cluster", "namespaces": "Cluster", "events": "Cluster", "customresourcedefinitions": "Cluster",
	"apiservices": "Cluster", "leases": "Cluster", "runtimeclasses": "Cluster",
}

// builtinGroup reports whether an API group ships with Kubernetes.
func builtinGroup(g string) bool {
	return g == "" || !strings.Contains(g, ".") || strings.HasSuffix(g, ".k8s.io")
}

// ResourceTypes lists the listable resource types, grouped by category.
func (s *BrowseService) ResourceTypes(ctx context.Context, connID string) ([]ResourceType, error) {
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return nil, err
	}
	cl.Discovery.Invalidate()
	lists, err := discovery.ServerPreferredResources(cl.Discovery)
	if err != nil && (!discovery.IsGroupDiscoveryFailedError(err) || len(lists) == 0) {
		return nil, err
	}
	var out []ResourceType
	for _, l := range lists {
		gv, perr := parseGV(l.GroupVersion)
		if perr != nil {
			continue
		}
		for _, r := range l.APIResources {
			if strings.Contains(r.Name, "/") || !hasVerb(r.Verbs, "list") {
				continue
			}
			cat := categoryOf[r.Name]
			switch {
			case cat != "" && builtinGroup(gv.group):
			case builtinGroup(gv.group):
				cat = "Other"
			default:
				cat = "Custom Resources"
			}
			res := r.Name
			if gv.group != "" {
				res = r.Name + "." + gv.version + "." + gv.group
			}
			out = append(out, ResourceType{
				Name: r.Name, Resource: res, Kind: r.Kind, Group: gv.group, Version: gv.version,
				Namespaced: r.Namespaced, ShortNames: r.ShortNames, Category: cat,
			})
		}
	}
	rank := map[string]int{}
	for i, c := range categoryOrder {
		rank[c] = i
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if rank[a.Category] != rank[b.Category] {
			return rank[a.Category] < rank[b.Category]
		}
		if a.Group != b.Group {
			return a.Group < b.Group
		}
		return a.Name < b.Name
	})
	return out, nil
}

type groupVersion struct{ group, version string }

func parseGV(s string) (groupVersion, error) {
	if g, v, ok := strings.Cut(s, "/"); ok {
		return groupVersion{g, v}, nil
	}
	if s == "" {
		return groupVersion{}, errors.New("empty group version")
	}
	return groupVersion{"", s}, nil
}

func hasVerb(verbs []string, v string) bool {
	for _, x := range verbs {
		if x == v {
			return true
		}
	}
	return false
}

// Namespaces lists namespace names.
func (s *BrowseService) Namespaces(ctx context.Context, connID string) ([]string, error) {
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return nil, err
	}
	list, err := cl.Kube.CoreV1().Namespaces().List(ctx, metav1.ListOptions{})
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(list.Items))
	for _, ns := range list.Items {
		names = append(names, ns.Name)
	}
	sort.Strings(names)
	return names, nil
}

// TableView is a resource list as the server's table columns.
type TableView struct {
	Columns    []string   `json:"columns"`
	Rows       []TableRow `json:"rows"`
	Namespaced bool       `json:"namespaced"`
	Kind       string     `json:"kind"`
	More       bool       `json:"more"` // the limit was reached
}

// TableRow is one object in a TableView.
type TableRow struct {
	Namespace string   `json:"namespace"`
	Name      string   `json:"name"`
	Cells     []string `json:"cells"`
}

// maxRows caps a table in the GUI.
const maxRows = 2000

// List returns the table for a resource type; namespace "" means all namespaces.
func (s *BrowseService) List(ctx context.Context, connID, resource, namespace, labelSelector string) (TableView, error) {
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return TableView{}, err
	}
	r, err := kube.Resolve(cl, resource)
	if err != nil {
		return TableView{}, err
	}
	ns := namespace
	if !r.Namespaced {
		ns = ""
	}
	tbl, err := kube.FetchTable(ctx, cl, r, ns, "", kube.ListOptions{Limit: maxRows, LabelSelector: labelSelector})
	if errors.Is(err, kube.ErrNoTable) {
		return s.plainList(ctx, cl, r, ns, labelSelector)
	}
	if err != nil {
		return TableView{}, err
	}
	view := TableView{Namespaced: r.Namespaced, Kind: r.GVK.Kind, More: tbl.Continue != ""}
	var cols []int
	for i, c := range tbl.ColumnDefinitions {
		if c.Priority == 0 {
			view.Columns = append(view.Columns, c.Name)
			cols = append(cols, i)
		}
	}
	for _, row := range tbl.Rows {
		rowNS, name := kube.RowMeta(row)
		cells := make([]string, 0, len(cols))
		for _, i := range cols {
			if i < len(row.Cells) {
				cells = append(cells, kube.Cell(row.Cells[i], 500))
			}
		}
		view.Rows = append(view.Rows, TableRow{Namespace: rowNS, Name: name, Cells: cells})
	}
	return view, nil
}

// plainList lists objects without a server table: name and age only.
func (s *BrowseService) plainList(ctx context.Context, cl *cluster.Clients, r kube.Resource, ns, labelSelector string) (TableView, error) {
	var ri dynamic.ResourceInterface = cl.Dynamic.Resource(r.GVR)
	if r.Namespaced && ns != "" {
		ri = cl.Dynamic.Resource(r.GVR).Namespace(ns)
	}
	list, err := ri.List(ctx, metav1.ListOptions{Limit: maxRows, LabelSelector: labelSelector})
	if err != nil {
		return TableView{}, err
	}
	view := TableView{Columns: []string{"Name", "Age"}, Namespaced: r.Namespaced, Kind: r.GVK.Kind, More: list.GetContinue() != ""}
	for _, o := range list.Items {
		view.Rows = append(view.Rows, TableRow{
			Namespace: o.GetNamespace(), Name: o.GetName(),
			Cells: []string{o.GetName(), duration.HumanDuration(time.Since(o.GetCreationTimestamp().Time))},
		})
	}
	return view, nil
}

// ObjectRef names one object.
type ObjectRef struct {
	ConnID    string `json:"conn_id"`
	Resource  string `json:"resource"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
}

func (s *BrowseService) object(ctx context.Context, ref ObjectRef) (*cluster.Clients, kube.Resource, dynamic.ResourceInterface, error) {
	cl, err := s.clients(ctx, ref.ConnID)
	if err != nil {
		return nil, kube.Resource{}, nil, err
	}
	r, err := kube.Resolve(cl, ref.Resource)
	if err != nil {
		return nil, kube.Resource{}, nil, err
	}
	var ri dynamic.ResourceInterface = cl.Dynamic.Resource(r.GVR)
	if r.Namespaced {
		ri = cl.Dynamic.Resource(r.GVR).Namespace(ref.Namespace)
	}
	return cl, r, ri, nil
}

// YAML returns an object as YAML without managedFields; Secret values are
// masked unless showSecrets is set.
func (s *BrowseService) YAML(ctx context.Context, ref ObjectRef, showSecrets bool) (string, error) {
	_, _, ri, err := s.object(ctx, ref)
	if err != nil {
		return "", err
	}
	obj, err := ri.Get(ctx, ref.Name, metav1.GetOptions{})
	if err != nil {
		return "", err
	}
	sanitize.Object(obj, showSecrets)
	b, err := yaml.Marshal(obj.Object)
	if err != nil {
		return "", fmt.Errorf("render yaml: %w", err)
	}
	return string(b), nil
}

// EventView is one event of an object.
type EventView struct {
	Type    string `json:"type"`
	Reason  string `json:"reason"`
	Message string `json:"message"`
	Count   int32  `json:"count"`
	Age     string `json:"age"`
	Source  string `json:"source"`
}

// Events lists an object's events, newest first.
func (s *BrowseService) Events(ctx context.Context, ref ObjectRef) ([]EventView, error) {
	cl, _, ri, err := s.object(ctx, ref)
	if err != nil {
		return nil, err
	}
	obj, err := ri.Get(ctx, ref.Name, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	list, err := cl.Kube.CoreV1().Events(obj.GetNamespace()).List(ctx, metav1.ListOptions{FieldSelector: "involvedObject.uid=" + string(obj.GetUID())})
	if err != nil {
		return nil, err
	}
	items := list.Items
	sort.Slice(items, func(i, j int) bool { return eventTime(items[i]).After(eventTime(items[j])) })
	out := make([]EventView, 0, len(items))
	for _, e := range items {
		count := e.Count
		if count == 0 && e.Series != nil {
			count = e.Series.Count
		}
		out = append(out, EventView{
			Type: e.Type, Reason: e.Reason, Message: e.Message, Count: max(count, 1),
			Age: duration.HumanDuration(time.Since(eventTime(e))), Source: e.Source.Component,
		})
	}
	return out, nil
}

func eventTime(e corev1.Event) time.Time {
	switch {
	case !e.LastTimestamp.IsZero():
		return e.LastTimestamp.Time
	case !e.EventTime.IsZero():
		return e.EventTime.Time
	case !e.FirstTimestamp.IsZero():
		return e.FirstTimestamp.Time
	default:
		return e.CreationTimestamp.Time
	}
}

// ContainerInfo is a container of a pod.
type ContainerInfo struct {
	Name string `json:"name"`
	Init bool   `json:"init"`
}

// Containers lists a pod's containers, init containers first.
func (s *BrowseService) Containers(ctx context.Context, connID, namespace, pod string) ([]ContainerInfo, error) {
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return nil, err
	}
	p, err := cl.Kube.CoreV1().Pods(namespace).Get(ctx, pod, metav1.GetOptions{})
	if err != nil {
		return nil, err
	}
	var out []ContainerInfo
	for _, c := range p.Spec.InitContainers {
		out = append(out, ContainerInfo{Name: c.Name, Init: true})
	}
	for _, c := range p.Spec.Containers {
		out = append(out, ContainerInfo{Name: c.Name})
	}
	return out, nil
}

// LogOptions selects which log lines to show.
type LogOptions struct {
	ConnID    string `json:"conn_id"`
	Namespace string `json:"namespace"`
	Pod       string `json:"pod"`
	Container string `json:"container"`
	Previous  bool   `json:"previous"`
	Tail      int    `json:"tail"`
}

// FollowLogs streams a container's log as EventLog events with the given
// stream ID until StopStream or the end of the log. It returns once the
// stream has started.
func (s *BrowseService) FollowLogs(ctx context.Context, stream string, o LogOptions) error {
	cl, err := s.clients(ctx, o.ConnID)
	if err != nil {
		return err
	}
	tail := int64(o.Tail)
	if tail <= 0 {
		tail = 500
	}
	st := s.startStream(stream)
	sctx := st.ctx
	rc, err := cl.Kube.CoreV1().Pods(o.Namespace).GetLogs(o.Pod, &corev1.PodLogOptions{
		Container: o.Container, Previous: o.Previous, TailLines: &tail, Follow: !o.Previous,
	}).Stream(sctx)
	if err != nil {
		s.endStream(stream, st)
		return err
	}
	go func() {
		defer rc.Close()
		defer s.endStream(stream, st)
		emit := func(e LogEvent) { e.Stream = stream; s.core.opts.Emit(EventLog, e) }
		lines := make(chan string, 256)
		var scanErr error
		go func() {
			defer close(lines)
			sc := bufio.NewScanner(rc)
			sc.Buffer(make([]byte, 64*1024), 1024*1024)
			for sc.Scan() {
				lines <- sc.Text()
			}
			scanErr = sc.Err()
		}()
		// send what arrived every 100ms, so a busy log does not flood the
		// frontend and a quiet one is not held back
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		var batch strings.Builder
		flush := func() {
			if batch.Len() > 0 {
				emit(LogEvent{Text: batch.String()})
				batch.Reset()
			}
		}
		for {
			select {
			case line, ok := <-lines:
				if !ok {
					flush()
					end := LogEvent{Done: true}
					if scanErr != nil && sctx.Err() == nil {
						end.Error = scanErr.Error()
					}
					emit(end)
					return
				}
				batch.WriteString(line)
				batch.WriteByte('\n')
				if batch.Len() > 32*1024 {
					flush()
				}
			case <-tick.C:
				flush()
			}
		}
	}()
	return nil
}

// Watch emits EventChanged with the given watch ID whenever objects of the
// resource type change, until StopStream. It returns once the watch started.
func (s *BrowseService) Watch(ctx context.Context, watch, connID, resource, namespace, labelSelector string) error {
	cl, err := s.clients(ctx, connID)
	if err != nil {
		return err
	}
	r, err := kube.Resolve(cl, resource)
	if err != nil {
		return err
	}
	var ri dynamic.ResourceInterface = cl.Dynamic.Resource(r.GVR)
	if r.Namespaced && namespace != "" {
		ri = cl.Dynamic.Resource(r.GVR).Namespace(namespace)
	}
	st := s.startStream(watch)
	sctx := st.ctx
	w, err := ri.Watch(sctx, metav1.ListOptions{LabelSelector: labelSelector})
	if err != nil {
		s.endStream(watch, st)
		return err
	}
	go func() {
		defer w.Stop()
		defer s.endStream(watch, st)
		// coalesce bursts of changes into one reload per 500ms
		tick := time.NewTicker(500 * time.Millisecond)
		defer tick.Stop()
		dirty := false
		for {
			select {
			case _, ok := <-w.ResultChan():
				if !ok {
					if sctx.Err() == nil { // not stopped by us: the server ended it
						s.core.opts.Emit(EventChanged, ChangedEvent{Watch: watch, Ended: true})
					}
					return
				}
				dirty = true
			case <-tick.C:
				if dirty {
					s.core.opts.Emit(EventChanged, ChangedEvent{Watch: watch})
					dirty = false
				}
			case <-sctx.Done():
				return
			}
		}
	}()
	return nil
}

type stream struct {
	ctx    context.Context
	cancel context.CancelFunc
}

// startStream registers a stream under id, cancelling any earlier stream with
// the same id.
func (s *BrowseService) startStream(id string) *stream {
	ctx, cancel := context.WithCancel(context.Background())
	st := &stream{ctx: ctx, cancel: cancel}
	s.mu.Lock()
	if old, ok := s.streams[id]; ok {
		old.cancel()
	}
	s.streams[id] = st
	s.mu.Unlock()
	return st
}

// endStream cancels st and forgets it, unless id was reused by a newer stream.
func (s *BrowseService) endStream(id string, st *stream) {
	st.cancel()
	s.mu.Lock()
	if s.streams[id] == st {
		delete(s.streams, id)
	}
	s.mu.Unlock()
}

// StopStream stops a watch or a log follow; unknown IDs are ignored.
func (s *BrowseService) StopStream(id string) {
	s.mu.Lock()
	st, ok := s.streams[id]
	delete(s.streams, id)
	s.mu.Unlock()
	if ok {
		st.cancel()
	}
}
