package intercept

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/client-go/kubernetes"

	"github.com/fqix/theseus/internal/relay"
)

const (
	// The names of the relay's own ports in its pod.
	tunnelPort = "theseus-tunnel"
	healthPort = "theseus-health"

	// removeWait is how long to wait for what is left of an earlier relay.
	removeWait = 30 * time.Second
)

// Relay is how to run the relay.
type Relay struct {
	Image string
	User  string        // who creates it, shown to others
	Grace time.Duration // without anybody connected until the Service is put back
}

// rules are what a relay may do: put the Service back, and remove itself.
func rules(p *Plan) []rbacv1.PolicyRule {
	core := []string{corev1.GroupName}
	r := []rbacv1.PolicyRule{{APIGroups: core, Resources: []string{"serviceaccounts"}, ResourceNames: []string{relayName(p.Service)}, Verbs: []string{"delete"}}}
	if !p.Preview {
		r = append(r, rbacv1.PolicyRule{APIGroups: core, Resources: []string{"services"}, ResourceNames: []string{p.Service}, Verbs: []string{"get", "patch"}})
	}
	return r
}

// Create creates the relay of a plan, or what is missing of it. No request
// goes to it before Take, except for a preview. What was created stays after
// an error, for Restore to remove.
func (p *Plan) Create(ctx context.Context, kc kubernetes.Interface, r Relay) error {
	if p.complete { // the user may have fewer permissions than who created it
		return nil
	}
	name := relayName(p.Service)
	meta := metav1.ObjectMeta{Name: name, Namespace: p.Namespace, Labels: relay.Selector(p.Service), Annotations: map[string]string{userAnnotation: r.User}}
	if p.Preview {
		meta.Annotations[previewAnnotation] = "true"
	}
	sas := kc.CoreV1().ServiceAccounts(p.Namespace)
	sa, err := sas.Create(ctx, &corev1.ServiceAccount{ObjectMeta: meta}, metav1.CreateOptions{FieldManager: fieldManager})
	created := err == nil
	if apierrors.IsAlreadyExists(err) {
		if sa, err = account(ctx, kc, p.Namespace, p.Service); err == nil && (sa == nil || sa.Annotations[endingAnnotation] != "") {
			return fmt.Errorf("%w just now; try again in a moment", ErrEnded)
		}
		if err == nil && (sa.Annotations[previewAnnotation] != "") != p.Preview {
			return fmt.Errorf("somebody else uses the name %s", p.Service)
		}
	}
	if err != nil {
		return fmt.Errorf("create service account %s: %w", name, err)
	}
	p.Created = created
	// Everything belongs to the ServiceAccount, so that the relay needs no
	// permission but to delete that. It is not the Deployment, because the
	// role has to outlive a Deployment that is deleted by hand: the pod then
	// still puts the Service back.
	own := func(name string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Name: name, Namespace: p.Namespace, Labels: relay.Selector(p.Service),
			OwnerReferences: []metav1.OwnerReference{{APIVersion: "v1", Kind: "ServiceAccount", Name: sa.Name, UID: sa.UID}}}
	}
	if p.Restores {
		roles, bindings := kc.RbacV1().Roles(p.Namespace), kc.RbacV1().RoleBindings(p.Namespace)
		if err := create(ctx, "role", &rbacv1.Role{ObjectMeta: own(name), Rules: rules(p)}, roles.Create, roles.Get); err != nil {
			return err
		}
		if err := create(ctx, "role binding", &rbacv1.RoleBinding{ObjectMeta: own(name),
			RoleRef:  rbacv1.RoleRef{APIGroup: rbacv1.GroupName, Kind: "Role", Name: name},
			Subjects: []rbacv1.Subject{{Kind: rbacv1.ServiceAccountKind, Name: name, Namespace: p.Namespace}}}, bindings.Create, bindings.Get); err != nil {
			return err
		}
	}
	svcs := kc.CoreV1().Services(p.Namespace)
	if err := create(ctx, "service", p.ownService(own), svcs.Create, svcs.Get); err != nil {
		return err
	}
	deployments := kc.AppsV1().Deployments(p.Namespace)
	return create(ctx, "deployment", p.deployment(own(name), r), deployments.Create, deployments.Get)
}

// create creates an object of the relay. One that is there already is fine
// if it is this relay's, and is waited for to go if it is an earlier one's.
func create[T metav1.Object](ctx context.Context, kind string, o T, create func(context.Context, T, metav1.CreateOptions) (T, error), get func(context.Context, string, metav1.GetOptions) (T, error)) error {
	failed := func(err error) error { return fmt.Errorf("create %s %s: %w", kind, o.GetName(), err) }
	for deadline := time.Now().Add(removeWait); ; {
		_, err := create(ctx, o, metav1.CreateOptions{FieldManager: fieldManager})
		if !apierrors.IsAlreadyExists(err) {
			if err != nil {
				return failed(err)
			}
			return nil
		}
		old, gerr := get(ctx, o.GetName(), metav1.GetOptions{})
		if gerr != nil && !apierrors.IsNotFound(gerr) {
			return failed(gerr)
		}
		if gerr == nil {
			if old.GetLabels()[relay.Label] != o.GetLabels()[relay.Label] {
				return failed(errors.New("it exists, and was not created by Theseus"))
			}
			if slices.ContainsFunc(old.GetOwnerReferences(), func(r metav1.OwnerReference) bool { return r.UID == o.GetOwnerReferences()[0].UID }) {
				return nil
			}
			if time.Now().After(deadline) {
				return failed(errors.New("the one of an earlier relay is still there"))
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(time.Second):
		}
	}
}

// ownService is the Service that leads to the pods while the relay has their
// place, or for a preview the new one.
func (p *Plan) ownService(own func(string) metav1.ObjectMeta) *corev1.Service {
	if p.Preview {
		s := &corev1.Service{ObjectMeta: own(p.Service), Spec: corev1.ServiceSpec{Selector: relay.Selector(p.Service)}}
		for _, port := range p.Ports {
			s.Spec.Ports = append(s.Spec.Ports, corev1.ServicePort{Name: port.Name, Port: int32(port.Port), Protocol: port.protocol(), TargetPort: intstr.FromInt32(int32(port.Target))})
		}
		return s
	}
	s := &corev1.Service{ObjectMeta: own(originName(p.Service)), Spec: corev1.ServiceSpec{
		Selector: p.service.Spec.Selector, PublishNotReadyAddresses: p.service.Spec.PublishNotReadyAddresses}}
	for i, port := range p.Ports {
		if slices.ContainsFunc(p.Ports[:i], func(o Port) bool { return o.Relayed() == port.Relayed() }) {
			continue
		}
		// by the pods' port, which is all that the relay knows of a connection
		s.Spec.Ports = append(s.Spec.Ports, corev1.ServicePort{Name: "p" + strings.ReplaceAll(port.Relayed().String(), "/", "-"), Port: int32(port.Target), Protocol: port.protocol(), TargetPort: p.service.Spec.Ports[i].TargetPort})
	}
	return s
}

func (p *Plan) deployment(meta metav1.ObjectMeta, r Relay) *appsv1.Deployment {
	var ports []corev1.ContainerPort
	used, numbers := map[relay.Port]bool{}, map[int]bool{}
	var targets []string
	for i, port := range p.Ports {
		if used[port.Relayed()] && (p.Preview || p.service.Spec.Ports[i].TargetPort.Type != intstr.String) {
			continue
		}
		c := corev1.ContainerPort{ContainerPort: int32(port.Target), Protocol: port.protocol()}
		if !p.Preview && p.service.Spec.Ports[i].TargetPort.Type == intstr.String {
			c.Name = p.service.Spec.Ports[i].TargetPort.StrVal // the Service looks for it by name
			if slices.ContainsFunc(ports, func(o corev1.ContainerPort) bool { return o.Name == c.Name && o.Protocol == c.Protocol }) {
				continue
			}
		}
		ports = append(ports, c)
		if !used[port.Relayed()] {
			targets = append(targets, port.Relayed().String())
		}
		used[port.Relayed()], numbers[port.Target] = true, true
	}
	free := func(from int) int {
		for numbers[from] {
			from++
		}
		numbers[from] = true
		return from
	}
	tunnel, health := free(29990), free(29990)
	args := append([]string{"--ports", strings.Join(targets, ",")}, ownArgs(tunnel, health, r.Grace)...)
	ports = append(ports, ownPorts(tunnel, health)...)
	if !p.Preview {
		args = append(args, "--origin", originName(p.Service), "--service", p.Service)
	}
	if p.Restores {
		args = append(args, "--owner", meta.Name)
	}
	away := func(key string) corev1.Toleration {
		return corev1.Toleration{Key: key, Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoExecute, TolerationSeconds: new(int64(10))}
	}
	spec := PodSpec(r.Image, args, ports)
	spec.ServiceAccountName, spec.AutomountServiceAccountToken = meta.Name, new(p.Restores)
	// not the usual 5 minutes, as nothing answers meanwhile
	spec.Tolerations = []corev1.Toleration{away("node.kubernetes.io/not-ready"), away("node.kubernetes.io/unreachable")}
	return &appsv1.Deployment{ObjectMeta: meta, Spec: appsv1.DeploymentSpec{
		Replicas: new(int32(1)),
		Selector: &metav1.LabelSelector{MatchLabels: relay.Selector(p.Service)},
		Template: corev1.PodTemplateSpec{ObjectMeta: metav1.ObjectMeta{Labels: relay.Selector(p.Service)}, Spec: spec},
	}}
}

func ownPorts(tunnel, health int) []corev1.ContainerPort {
	return []corev1.ContainerPort{{Name: tunnelPort, ContainerPort: int32(tunnel)}, {Name: healthPort, ContainerPort: int32(health)}}
}

func ownArgs(tunnel, health int, grace time.Duration) []string {
	return []string{"--tunnel-port", strconv.Itoa(tunnel), "--health-port", strconv.Itoa(health), "--grace", grace.String()}
}

// GatewaySpec is the pod of a relay.Gateway for who knows the token.
func GatewaySpec(image, token string, idle time.Duration) corev1.PodSpec {
	s := PodSpec(image, append([]string{"--token-hash", relay.HashToken(token)}, ownArgs(29990, 29991, idle)...), ownPorts(29990, 29991))
	s.RestartPolicy, s.AutomountServiceAccountToken = corev1.RestartPolicyNever, new(false)
	return s
}

// PodSpec is what the pods of theseus-relay have in common. Namespaces that
// only allow restricted pods accept them.
func PodSpec(image string, args []string, ports []corev1.ContainerPort) corev1.PodSpec {
	return corev1.PodSpec{
		EnableServiceLinks:            new(false),
		TerminationGracePeriodSeconds: new(int64(20)), // more than relay.Keep needs
		SecurityContext: &corev1.PodSecurityContext{
			RunAsNonRoot: new(true), RunAsUser: new(int64(65532)), RunAsGroup: new(int64(65532)),
			SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
			// the pods that it stands in for may use a port such as 80
			Sysctls: []corev1.Sysctl{{Name: "net.ipv4.ip_unprivileged_port_start", Value: "0"}},
		},
		Containers: []corev1.Container{{
			Name: "relay", Image: image, Args: args, Ports: ports, ImagePullPolicy: corev1.PullIfNotPresent,
			// measured on kind: 4 MiB and 1m when idle, 18 MiB under load, and
			// 153 MiB with 150 clients that do not read, 87 of it in the kernel's
			// socket buffers, which Go's limit does not count
			Resources: corev1.ResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("5m"), corev1.ResourceMemory: resource.MustParse("16Mi")},
				Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("256Mi")},
			},
			Env:            []corev1.EnvVar{{Name: "GOMEMLIMIT", Value: "144MiB"}},
			ReadinessProbe: &corev1.Probe{PeriodSeconds: 1, ProbeHandler: corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: "/", Port: intstr.FromString(healthPort)}}},
			SecurityContext: &corev1.SecurityContext{AllowPrivilegeEscalation: new(false), ReadOnlyRootFilesystem: new(true),
				Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}}},
		}},
	}
}
