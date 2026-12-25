package service

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/duration"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/yaml"

	"github.com/fqix/theseus/internal/cluster"
	"github.com/fqix/theseus/internal/conncmd"
	"github.com/fqix/theseus/internal/kstream"
	"github.com/fqix/theseus/internal/kube"
	"github.com/fqix/theseus/internal/localproxy"
	"github.com/fqix/theseus/internal/remote"
	"github.com/fqix/theseus/internal/sanitize"
)

// Events emitted by BrowseService.
const (
	EventChanged = "theseus:changed" // ChangedEvent: a watched list changed
	EventLog     = "theseus:log"     // LogEvent: a chunk of a followed log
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

	Workload *WorkloadLogStatus `json:"workload,omitempty"` // a workload's logs only: replaces the status sent before
}

// BrowseService lets the GUI browse a cluster: resource types, tables, YAML,
// events and logs. It keeps one client per connection across calls.
type BrowseService struct {
	core *Core

	mu        sync.Mutex
	factory   *cluster.Factory
	conns     map[string]*liveConn // connections in use, by ID
	streams   map[string]*stream   // watches, log follows and terminals, by ID
	forwards  map[string]*forward  // port forwards, by ID
	savedMu   sync.Mutex           // one saved port forward starts at a time, so none starts twice
	transfers map[string]*transfer // file transfers, by ID
	proxy     localproxy.Manager   // for local tools (helm, the kubectl terminal)

	localResize map[string]chan [2]int // resizes of local terminals, by stream ID

	execerFor func(connID string) (execer, error) // replaces the cluster for file transfers in tests

	onDisconnect func(connID string) // closes what others hold for a connection; set before the app runs
}

// NewBrowseService creates a BrowseService.
func NewBrowseService(c *Core) *BrowseService {
	s := &BrowseService{core: c, conns: map[string]*liveConn{}, streams: map[string]*stream{}, localResize: map[string]chan [2]int{}}
	s.proxy = localproxy.Manager{Connection: s.connection, Clients: s.clients}
	return s
}

// shutdownCleanup is how long quitting and disconnecting wait for node shell pods and partial uploads to be deleted.
const shutdownCleanup = 5 * time.Second

// liveConn is the use of a connection from its first request until Disconnect.
type liveConn struct {
	ctx      context.Context // done on Disconnect
	cancel   context.CancelFunc
	cleanups sync.WaitGroup // node shell pods to delete when their terminal ends, and file transfers
}

var errDisconnected = errors.New("disconnected")

// live returns the current use of a connection. Work that registers something
// for Disconnect to stop takes it first and checks it, under s.mu, when it registers.
func (s *BrowseService) live(connID string) *liveConn {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.liveLocked(connID)
}

func (s *BrowseService) liveLocked(connID string) *liveConn {
	lc, ok := s.conns[connID]
	if !ok {
		lc = &liveConn{}
		lc.ctx, lc.cancel = context.WithCancel(context.Background())
		s.conns[connID] = lc
	}
	return lc
}

// waitCleanups waits a moment for node shell pods to be deleted and file transfers to end.
func waitCleanups(conns ...*liveConn) {
	cleaned := make(chan struct{})
	go func() {
		for _, lc := range conns {
			lc.cleanups.Wait()
		}
		close(cleaned)
	}()
	select {
	case <-cleaned:
	case <-time.After(shutdownCleanup):
	}
}

// Disconnect closes everything Theseus has open to a connection's cluster: watches,
// log follows, terminals, port forwards, file transfers (a single file can be
// resumed later), the local proxy, the AI chat's clients and the SSH tunnel.
// Then it runs the connection's disconnect command, whose error it returns.
// Using the connection again connects it again.
func (s *BrowseService) Disconnect(ctx context.Context, connID string) error {
	s.mu.Lock()
	lc, used := s.conns[connID]
	if used {
		lc.cancel() // its streams
		delete(s.conns, connID)
	}
	var forwards []*forward
	for id, fw := range s.forwards {
		if fw.view.ConnID == connID {
			forwards = append(forwards, fw)
			delete(s.forwards, id)
		}
	}
	s.proxy.Stop(connID) // under the lock, as toolKubeconfig starts it: none is left behind or taken from a new use
	closeConns := func() {}
	if s.factory != nil {
		closeConns = s.factory.Disconnect(connID)
	}
	s.mu.Unlock()

	for _, fw := range forwards {
		fw.stop()
	}
	if len(forwards) > 0 {
		s.core.opts.Emit(EventForwards, ForwardsEvent{})
	}
	if used {
		waitCleanups(lc) // while the connection is still up
	}
	closeConns()
	if s.onDisconnect != nil {
		s.onDisconnect(connID)
	}
	return s.disconnectCommand(ctx, connID)
}

// disconnectTimeout bounds the disconnect command.
const disconnectTimeout = time.Minute

func (s *BrowseService) disconnectCommand(ctx context.Context, connID string) error {
	cfg, err := s.core.load()
	if err != nil {
		return err
	}
	c, ok := cfg.Connection(connID)
	if !ok || c.DisconnectCommand == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, disconnectTimeout)
	defer cancel()
	return conncmd.Run(ctx, "disconnect command", c.DisconnectCommand)
}

// ServiceShutdown stops all streams, port forwards, file transfers, local proxies and SSH tunnels. Wails calls it when
// the app quits; lifecycle methods are not exposed to the frontend.
func (s *BrowseService) ServiceShutdown() error {
	s.mu.Lock()
	for id, st := range s.streams {
		st.cancel()
		delete(s.streams, id)
	}
	for id, fw := range s.forwards {
		fw.stop()
		delete(s.forwards, id)
	}
	s.stopTransfersLocked()
	f := s.factory
	conns := slices.Collect(maps.Values(s.conns))
	for _, lc := range conns {
		lc.cancel()
	}
	s.mu.Unlock()
	waitCleanups(conns...) // while the SSH tunnels are still up
	s.proxy.Close()
	if f != nil {
		f.Close()
	}
	return nil
}

// clients returns ready clients for a connection, running its connect command
// and setting up its SSH tunnel first if needed.
func (s *BrowseService) clients(ctx context.Context, connID string) (*cluster.Clients, error) {
	cfg, err := s.core.load()
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.factory == nil {
		s.factory = cluster.NewFactory(cfg, cluster.Options{
			Secrets:     s.core.secretGetter(),
			Interactive: true,
			LauncherEnv: s.core.opts.LauncherEnv,
		})
	} else {
		s.factory.Update(cfg)
	}
	lc := s.liveLocked(connID)
	cl, err := s.factory.Get(connID)
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	wctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	defer context.AfterFunc(lc.ctx, cancel)()
	if err := cl.Warm(wctx); err != nil {
		if lc.ctx.Err() != nil {
			return nil, errDisconnected
		}
		if wctx.Err() != nil {
			// most likely nobody answered a login prompt; not an error that has the
			// frontend connect again, which would only ask once more
			return nil, fmt.Errorf("connecting took too long: %v", err)
		}
		return nil, err
	}
	return cl, nil
}

// unreachableError tells the frontend, as the cause of a failed call, that the
// cluster could not be reached: it then connects again by itself.
type unreachableError struct{ error }

func (e unreachableError) Unwrap() error { return e.error }

func (unreachableError) MarshalJSON() ([]byte, error) { return []byte(`{"unreachable":true}`), nil }

func markUnreachable(err error) error {
	if cluster.Unreachable(err) {
		return unreachableError{err}
	}
	return err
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
	// Allowed is false when the connection may not list it (a
	// SelfSubjectAccessReview said no); unknown counts as allowed.
	Allowed bool `json:"allowed"`
}

// Categories in the order the tree shows them.
var categoryOrder = []string{"Workloads", "Network", "Config", "Storage", "Access", "Cluster", "Other", "Custom Resources"}

// categoryOf maps the built-in resources to their category, keyed by name for
// the core group and name.group for the others: metrics.k8s.io also serves
// "pods" and "nodes", and events.k8s.io serves "events".
var categoryOf = map[string]string{
	"pods": "Workloads", "deployments.apps": "Workloads", "statefulsets.apps": "Workloads", "daemonsets.apps": "Workloads",
	"replicasets.apps": "Workloads", "jobs.batch": "Workloads", "cronjobs.batch": "Workloads", "replicationcontrollers": "Workloads",
	"services": "Network", "endpoints": "Network", "endpointslices.discovery.k8s.io": "Network", "ingresses.networking.k8s.io": "Network",
	"ingressclasses.networking.k8s.io": "Network", "networkpolicies.networking.k8s.io": "Network",
	"configmaps": "Config", "secrets": "Config", "resourcequotas": "Config", "limitranges": "Config",
	"horizontalpodautoscalers.autoscaling": "Config", "poddisruptionbudgets.policy": "Config", "priorityclasses.scheduling.k8s.io": "Config",
	"persistentvolumeclaims": "Storage", "persistentvolumes": "Storage", "storageclasses.storage.k8s.io": "Storage",
	"volumeattachments.storage.k8s.io": "Storage", "csidrivers.storage.k8s.io": "Storage",
	"csinodes.storage.k8s.io": "Storage", "csistoragecapacities.storage.k8s.io": "Storage",
	"serviceaccounts": "Access", "roles.rbac.authorization.k8s.io": "Access", "rolebindings.rbac.authorization.k8s.io": "Access",
	"clusterroles.rbac.authorization.k8s.io": "Access", "clusterrolebindings.rbac.authorization.k8s.io": "Access",
	"nodes": "Cluster", "namespaces": "Cluster", "events": "Cluster", "customresourcedefinitions.apiextensions.k8s.io": "Cluster",
	"apiservices.apiregistration.k8s.io": "Cluster", "leases.coordination.k8s.io": "Cluster", "runtimeclasses.node.k8s.io": "Cluster",
}

// categoryFor returns the tree category of a resource type.
func categoryFor(name, group string) string {
	key := name
	if group != "" {
		key = name + "." + group
	}
	switch {
	case categoryOf[key] != "":
		return categoryOf[key]
	case builtinGroup(group):
		return "Other"
	default:
		return "Custom Resources"
	}
}

// builtinK8sGroups are the dotted API groups that ship with Kubernetes (plus
// metrics-server's). Other *.k8s.io groups, such as gateway.networking.k8s.io,
// snapshot.storage.k8s.io or autoscaling.k8s.io, come from CRDs.
var builtinK8sGroups = map[string]bool{
	"admissionregistration.k8s.io": true, "apiextensions.k8s.io": true, "apiregistration.k8s.io": true,
	"authentication.k8s.io": true, "authorization.k8s.io": true, "certificates.k8s.io": true,
	"coordination.k8s.io": true, "discovery.k8s.io": true, "events.k8s.io": true,
	"flowcontrol.apiserver.k8s.io": true, "internal.apiserver.k8s.io": true, "networking.k8s.io": true,
	"node.k8s.io": true, "rbac.authorization.k8s.io": true, "resource.k8s.io": true,
	"scheduling.k8s.io": true, "storage.k8s.io": true, "storagemigration.k8s.io": true,
	"metrics.k8s.io": true,
}

// builtinGroup reports whether an API group ships with Kubernetes.
func builtinGroup(g string) bool {
	return g == "" || !strings.Contains(g, ".") || builtinK8sGroups[g]
}

// ResourceTypes lists the listable resource types, grouped by category.
func (s *BrowseService) ResourceTypes(ctx context.Context, connID string) ([]ResourceType, error) {
	out, err := s.resourceTypes(ctx, connID)
	return out, markUnreachable(err)
}

func (s *BrowseService) resourceTypes(ctx context.Context, connID string) ([]ResourceType, error) {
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
			cat := categoryFor(r.Name, gv.group)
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
	s.checkListAccess(ctx, cl, connID, out)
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
	return slices.Contains(verbs, v)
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
	Wide       []int      `json:"wide"` // indexes of the columns that kubectl shows only with -o wide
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

// ExtraColumns are columns to show besides kubectl's default ones.
type ExtraColumns struct {
	Wide   bool     `json:"wide"`   // those of kubectl get -o wide
	Labels []string `json:"labels"` // a column with the value of each label, after the others
}

// maxRows caps a table in the GUI.
const maxRows = 2000

// List returns the table for a resource type; namespace "" means all namespaces.
func (s *BrowseService) List(ctx context.Context, connID, resource, namespace, labelSelector string, extra ExtraColumns) (TableView, error) {
	out, err := s.list(ctx, connID, resource, namespace, labelSelector, extra)
	return out, markUnreachable(err)
}

func (s *BrowseService) list(ctx context.Context, connID, resource, namespace, labelSelector string, extra ExtraColumns) (TableView, error) {
	for _, l := range extra.Labels {
		if errs := validation.IsQualifiedName(l); len(errs) > 0 {
			return TableView{}, fmt.Errorf("label %q: %s", l, strings.Join(errs, "; "))
		}
	}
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
	tbl, err := kube.FetchTable(ctx, cl, r, ns, "", kube.ListOptions{
		Limit: maxRows, LabelSelector: labelSelector, Columns: remote.TableColumns{Wide: extra.Wide, Labels: extra.Labels},
	})
	if errors.Is(err, kube.ErrNoTable) {
		return s.plainList(ctx, cl, r, ns, labelSelector, extra.Labels)
	}
	if err != nil {
		return TableView{}, err
	}
	return tableView(tbl, r, nil, extra), nil
}

// tableView converts a server table, keeping the columns kubectl shows by
// default and the extra ones; keep, if set, selects the rows.
func tableView(tbl *metav1.Table, r kube.Resource, keep func(metav1.ObjectMeta) bool, extra ExtraColumns) TableView {
	view := TableView{Namespaced: r.Namespaced, Kind: r.GVK.Kind, More: tbl.Continue != ""}
	var cols []int
	for i, c := range tbl.ColumnDefinitions {
		if c.Priority > 0 {
			if !extra.Wide {
				continue
			}
			view.Wide = append(view.Wide, len(view.Columns))
		}
		view.Columns = append(view.Columns, c.Name)
		cols = append(cols, i)
	}
	view.Columns = append(view.Columns, extra.Labels...)
	for _, row := range tbl.Rows {
		m := kube.RowObjectMeta(row)
		if keep != nil && !keep(m) {
			continue
		}
		cells := make([]string, 0, len(cols)+len(extra.Labels))
		for _, i := range cols {
			if i < len(row.Cells) {
				cells = append(cells, kube.Cell(row.Cells[i], 500))
			}
		}
		for _, l := range extra.Labels {
			cells = append(cells, m.Labels[l])
		}
		view.Rows = append(view.Rows, TableRow{Namespace: m.Namespace, Name: m.Name, Cells: cells})
	}
	return view
}

// plainList lists objects without a server table: name, age and labels only.
func (s *BrowseService) plainList(ctx context.Context, cl *cluster.Clients, r kube.Resource, ns, labelSelector string, labels []string) (TableView, error) {
	var ri dynamic.ResourceInterface = cl.Dynamic.Resource(r.GVR)
	if r.Namespaced && ns != "" {
		ri = cl.Dynamic.Resource(r.GVR).Namespace(ns)
	}
	list, err := ri.List(ctx, metav1.ListOptions{Limit: maxRows, LabelSelector: labelSelector})
	if err != nil {
		return TableView{}, err
	}
	view := TableView{Columns: append([]string{"Name", "Age"}, labels...), Namespaced: r.Namespaced, Kind: r.GVK.Kind, More: list.GetContinue() != ""}
	for _, o := range list.Items {
		cells := []string{o.GetName(), duration.HumanDuration(time.Since(o.GetCreationTimestamp().Time))}
		for _, l := range labels {
			cells = append(cells, o.GetLabels()[l])
		}
		view.Rows = append(view.Rows, TableRow{Namespace: o.GetNamespace(), Name: o.GetName(), Cells: cells})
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
	Name  string `json:"name"`
	Init  bool   `json:"init"`
	Debug bool   `json:"debug"` // an ephemeral container
}

// Containers lists a pod's containers, init containers first and ephemeral
// ones last; of these only those that run, as the others stay in the pod for good.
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
	for _, c := range p.Status.EphemeralContainerStatuses {
		if c.State.Running != nil {
			out = append(out, ContainerInfo{Name: c.Name, Debug: true})
		}
	}
	return out, nil
}

// LogOptions selects which log lines to show.
type LogOptions struct {
	ConnID        string `json:"conn_id"`
	Namespace     string `json:"namespace"`
	Pod           string `json:"pod"`
	Container     string `json:"container"`
	AllContainers bool   `json:"all_containers"` // every container, each line prefixed with [name]
	Previous      bool   `json:"previous"`
	Timestamps    bool   `json:"timestamps"`
	Tail          int    `json:"tail"` // 0 is 500; -1 is the whole log
}

// logStream is one container's log.
type logStream struct {
	container string
	rc        io.ReadCloser
}

// openLogs opens the log of the selected container, or of all of them.
func (s *BrowseService) openLogs(ctx context.Context, o LogOptions, follow bool) ([]logStream, error) {
	cl, err := s.clients(ctx, o.ConnID)
	if err != nil {
		return nil, err
	}
	containers := []string{o.Container}
	if o.AllContainers {
		p, err := cl.Kube.CoreV1().Pods(o.Namespace).Get(ctx, o.Pod, metav1.GetOptions{})
		if err != nil {
			return nil, err
		}
		containers = nil
		for _, c := range p.Spec.InitContainers {
			containers = append(containers, c.Name)
		}
		for _, c := range p.Spec.Containers {
			containers = append(containers, c.Name)
		}
	}
	var tail *int64
	switch {
	case o.Tail == 0:
		tail = new(int64(500))
	case o.Tail > 0:
		tail = new(int64(o.Tail))
	}
	var out []logStream
	for _, c := range containers {
		rc, err := cl.Kube.CoreV1().Pods(o.Namespace).GetLogs(o.Pod, &corev1.PodLogOptions{
			Container: c, Previous: o.Previous, TailLines: tail, Follow: follow && !o.Previous, Timestamps: o.Timestamps,
		}).Stream(ctx)
		if err != nil {
			if o.AllContainers && len(containers) > 1 {
				continue // an init container that never ran, say; show the others
			}
			for _, l := range out {
				l.rc.Close()
			}
			return nil, err
		}
		out = append(out, logStream{container: c, rc: rc})
	}
	if len(out) == 0 {
		return nil, errors.New("no container of the pod has a log")
	}
	return out, nil
}

// scanLogs sends the lines of the streams to lines, prefixed with the
// container name when there are several, and closes it when all have ended.
func scanLogs(streams []logStream, prefix bool, lines chan<- string) <-chan error {
	errc := make(chan error, 1)
	var wg sync.WaitGroup
	var once sync.Once
	for _, l := range streams {
		wg.Go(func() {
			if err := scanLog(l, prefix, lines); err != nil {
				once.Do(func() { errc <- err })
			}
		})
	}
	go func() {
		wg.Wait()
		close(lines)
		once.Do(func() { errc <- nil })
	}()
	return errc
}

// maxLogLine is the length at which longer lines are broken.
const maxLogLine = 1024 * 1024

// scanLog sends the lines of one stream to lines and closes the stream.
func scanLog(l logStream, prefix bool, lines chan<- string) error {
	defer l.rc.Close()
	sc := bufio.NewScanner(l.rc)
	sc.Buffer(make([]byte, 64*1024), maxLogLine)
	sc.Split(func(data []byte, atEOF bool) (int, []byte, error) {
		advance, token, err := bufio.ScanLines(data, atEOF)
		if advance == 0 && token == nil && err == nil && len(data) >= maxLogLine {
			return len(data), data, nil // instead of giving up on the log
		}
		return advance, token, err
	})
	for sc.Scan() {
		if prefix {
			lines <- "[" + l.container + "] " + sc.Text()
		} else {
			lines <- sc.Text()
		}
	}
	return sc.Err()
}

// batchLines passes on what arrived every 100ms, so a busy log does not flood
// the frontend and a quiet one is not held back. It returns when lines is
// closed.
func batchLines(lines <-chan string, emit func(text string)) {
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	var batch strings.Builder
	flush := func() {
		if batch.Len() > 0 {
			emit(batch.String())
			batch.Reset()
		}
	}
	for {
		select {
		case line, ok := <-lines:
			if !ok {
				flush()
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
}

// FollowLogs streams a container's log (or all of a pod's containers') as
// EventLog events with the given stream ID until StopStream or the end of the
// log. It returns once the stream has started.
func (s *BrowseService) FollowLogs(ctx context.Context, stream string, o LogOptions) error {
	st := s.startStream(stream, o.ConnID)
	sctx := st.ctx
	streams, err := s.openLogs(sctx, o, true)
	if err != nil {
		s.endStream(stream, st)
		return err
	}
	go func() {
		defer s.endStream(stream, st)
		emit := func(e LogEvent) { e.Stream = stream; s.core.opts.Emit(EventLog, e) }
		lines := make(chan string, 256)
		errc := scanLogs(streams, o.AllContainers, lines)
		batchLines(lines, func(text string) { emit(LogEvent{Text: text}) })
		end := LogEvent{Done: true}
		if err := <-errc; err != nil && sctx.Err() == nil {
			end.Error = err.Error()
		}
		emit(end)
	}()
	return nil
}

// SaveLogs asks where to save and writes the whole log there (not only what
// the view holds). It returns the path, or "" when the user cancelled.
func (s *BrowseService) SaveLogs(ctx context.Context, o LogOptions) (string, error) {
	if s.core.opts.SaveFile == nil {
		return "", errors.New("saving files is not available")
	}
	name := o.Pod
	if !o.AllContainers && o.Container != "" {
		name += "-" + o.Container
	}
	path, err := s.core.opts.SaveFile("Save the log", name+".log")
	if err != nil || path == "" {
		return "", err
	}
	o.Tail = -1
	streams, err := s.openLogs(ctx, o, false)
	if err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		for _, l := range streams {
			l.rc.Close()
		}
		return "", err
	}
	lines := make(chan string, 256)
	errc := scanLogs(streams, o.AllContainers, lines)
	return writeLines(path, f, lines, errc)
}

// writeLines writes the lines to f, the file at path, and closes it. errc gets
// the error of reading them once lines is closed.
func writeLines(path string, f *os.File, lines <-chan string, errc <-chan error) (string, error) {
	w := bufio.NewWriter(f)
	for line := range lines {
		w.WriteString(line)
		w.WriteByte('\n')
	}
	if err := <-errc; err != nil {
		f.Close()
		return "", err
	}
	if err := w.Flush(); err != nil {
		f.Close()
		return "", err
	}
	return path, f.Close()
}

// Watch emits EventChanged with the given watch ID whenever objects of the
// resource type change, until StopStream. It returns once the watch started.
func (s *BrowseService) Watch(ctx context.Context, watch, connID, resource, namespace, labelSelector string) error {
	// registered before connecting, so that StopStream and Disconnect reach it
	st := s.startStream(watch, connID)
	sctx := st.ctx
	cl, err := s.clients(sctx, connID)
	if err != nil {
		s.endStream(watch, st)
		return err
	}
	r, err := kube.Resolve(cl, resource)
	if err != nil {
		s.endStream(watch, st)
		return err
	}
	var ri dynamic.ResourceInterface = cl.Dynamic.Resource(r.GVR)
	if r.Namespaced && namespace != "" {
		ri = cl.Dynamic.Resource(r.GVR).Namespace(namespace)
	}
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
	conn   *liveConn
	ctx    context.Context // also done when conn is disconnected
	cancel context.CancelFunc

	// terminals only
	stdin  *io.PipeWriter
	resize chan kstream.Size
}

// startStream registers a stream of a connection under id, cancelling any
// earlier stream with the same id.
func (s *BrowseService) startStream(id, connID string) *stream {
	s.mu.Lock()
	lc := s.liveLocked(connID)
	ctx, cancel := context.WithCancel(lc.ctx)
	st := &stream{conn: lc, ctx: ctx, cancel: cancel}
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

// StopStream stops a watch, a log follow or a terminal; unknown IDs are ignored.
func (s *BrowseService) StopStream(id string) {
	s.mu.Lock()
	st, ok := s.streams[id]
	delete(s.streams, id)
	s.mu.Unlock()
	if ok {
		st.cancel()
	}
}
