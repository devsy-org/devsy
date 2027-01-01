package kube

import (
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/pool/egress/sidecar"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/provider"
	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"
)

const (
	proxyPort = 3128

	configKey  = "egress.json"
	routesKey  = "routes.json"
	sessionKey = "session.json"

	configDir    = "/etc/devsy-pool"
	socketDir    = "/run/devsy-pool"
	eventsSocket = socketDir + "/events.sock"
	binary       = "/devsy"

	configVolume = "config"
	socketVolume = "events"
	proxyUser    = 65532
	stopSeconds  = 5
)

var privateRanges = []string{
	"10.0.0.0/8", "100.64.0.0/10", "169.254.0.0/16", "172.16.0.0/12", "192.168.0.0/16",
}

type sessionSpec struct {
	Image        string                    `json:"image"`
	SidecarImage string                    `json:"sidecarImage"`
	Limits       poolconfig.ResourceLimits `json:"limits"`
	Routes       bool                      `json:"routes"`
}

func objectName(id, suffix string) string {
	name := "devsy-" + id
	if suffix != "" {
		name += "-" + suffix
	}
	return name
}

func (p *Provider) meta(pool, id, suffix, role string) metav1.ObjectMeta {
	labels := map[string]string{provider.LabelPool: pool, provider.LabelSession: id}
	if role != "" {
		labels[provider.LabelRole] = role
	}
	return metav1.ObjectMeta{
		Name: objectName(id, suffix), Namespace: p.cfg.Namespace, Labels: labels,
	}
}

func (p *Provider) secret(spec provider.Spec) (*corev1.Secret, error) {
	cfg := spec.Egress.Config
	cfg.Version = sidecar.ConfigVersion
	cfg.SessionID = spec.Session
	cfg.BindNetwork = privateRanges[0]
	cfg.BindPort = proxyPort
	cfg.EventsSocket = eventsSocket
	cfg.RoutesFile = ""
	if len(spec.Egress.Routes) != 0 {
		cfg.RoutesFile = configDir + "/" + routesKey
	}
	cfg.AlwaysDeny = slices.Compact(slices.Sorted(slices.Values(
		append(slices.Clone(cfg.AlwaysDeny), privateRanges...),
	)))
	data := map[string]any{
		configKey: cfg,
		routesKey: spec.Egress.Routes,
		sessionKey: sessionSpec{
			Image: spec.Image, SidecarImage: spec.Egress.Image,
			Limits: spec.Limits.WithDefaults(), Routes: len(spec.Egress.Routes) != 0,
		},
	}
	out := &corev1.Secret{
		ObjectMeta: p.meta(spec.Pool, spec.Session, "config", ""),
		Data:       map[string][]byte{},
	}
	for key, value := range data {
		encoded, err := json.Marshal(value)
		if err != nil {
			return nil, errors.New("encode pool session config")
		}
		out.Data[key] = encoded
	}
	if _, err := sidecar.Parse(out.Data[configKey]); err != nil {
		return nil, err
	}
	return out, nil
}

func sessionPods(id string, roles ...string) metav1.LabelSelector {
	return metav1.LabelSelector{
		MatchLabels: map[string]string{provider.LabelSession: id},
		MatchExpressions: []metav1.LabelSelectorRequirement{{
			Key: provider.LabelRole, Operator: metav1.LabelSelectorOpIn, Values: roles,
		}},
	}
}

func ports(protocol corev1.Protocol, numbers ...int) []networkingv1.NetworkPolicyPort {
	out := make([]networkingv1.NetworkPolicyPort, len(numbers))
	for i, n := range numbers {
		port := intstr.FromInt32(int32(n)) // #nosec G115 -- fixed port numbers.
		out[i] = networkingv1.NetworkPolicyPort{Protocol: &protocol, Port: &port}
	}
	return out
}

var bothPolicies = []networkingv1.PolicyType{
	networkingv1.PolicyTypeIngress, networkingv1.PolicyTypeEgress,
}

func (p *Provider) policies(pool, id string) []*networkingv1.NetworkPolicy {
	jobs := sessionPods(id, provider.RoleWorkspace, provider.RoleProbe)
	proxy := sessionPods(id, provider.RoleSidecar)
	proxyPorts := ports(corev1.ProtocolTCP, proxyPort, provider.RoutePort)
	job := &networkingv1.NetworkPolicy{
		ObjectMeta: p.meta(pool, id, "job", ""),
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: jobs, PolicyTypes: bothPolicies,
			Egress: []networkingv1.NetworkPolicyEgressRule{{
				To:    []networkingv1.NetworkPolicyPeer{{PodSelector: &proxy}},
				Ports: proxyPorts,
			}},
		},
	}
	sidecarPolicy := &networkingv1.NetworkPolicy{
		ObjectMeta: p.meta(pool, id, "proxy", ""),
		Spec: networkingv1.NetworkPolicySpec{
			PodSelector: proxy, PolicyTypes: bothPolicies,
			Ingress: []networkingv1.NetworkPolicyIngressRule{{
				From:  []networkingv1.NetworkPolicyPeer{{PodSelector: &jobs}},
				Ports: proxyPorts,
			}},
			Egress: []networkingv1.NetworkPolicyEgressRule{
				{To: []networkingv1.NetworkPolicyPeer{{
					IPBlock: &networkingv1.IPBlock{CIDR: "0.0.0.0/0", Except: privateRanges},
				}}},
				{Ports: append(ports(corev1.ProtocolUDP, 53), ports(corev1.ProtocolTCP, 53)...)},
			},
		},
	}
	return []*networkingv1.NetworkPolicy{job, sidecarPolicy}
}

func restricted() *corev1.SecurityContext {
	return &corev1.SecurityContext{
		AllowPrivilegeEscalation: new(false),
		Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
		SeccompProfile: &corev1.SeccompProfile{
			Type: corev1.SeccompProfileTypeRuntimeDefault,
		},
	}
}

func (p *Provider) basePod(meta metav1.ObjectMeta, container corev1.Container) *corev1.Pod {
	pod := &corev1.Pod{
		ObjectMeta: meta,
		Spec: corev1.PodSpec{
			Containers:                    []corev1.Container{container},
			RestartPolicy:                 corev1.RestartPolicyNever,
			AutomountServiceAccountToken:  new(false),
			TerminationGracePeriodSeconds: new(int64(stopSeconds)),
			EnableServiceLinks:            new(false),
		},
	}
	for _, name := range p.cfg.PullSecrets {
		pod.Spec.ImagePullSecrets = append(pod.Spec.ImagePullSecrets,
			corev1.LocalObjectReference{Name: name})
	}
	return pod
}

func sidecarContainer(name, image string, args ...string) corev1.Container {
	security := restricted()
	security.RunAsUser = new(int64(proxyUser))
	security.RunAsGroup = new(int64(proxyUser))
	security.RunAsNonRoot = new(true)
	security.ReadOnlyRootFilesystem = new(true)
	return corev1.Container{
		Name: name, Image: image, Command: []string{binary}, Args: args,
		SecurityContext: security,
		Env: []corev1.EnvVar{
			{Name: "DEVSY_DISABLE_TELEMETRY", Value: "true"},
			{Name: "HOME", Value: socketDir},
		},
		Resources: limits(100_000_000, 128<<20),
	}
}

func limits(nanoCPUs, memory int64) corev1.ResourceRequirements {
	return corev1.ResourceRequirements{Limits: corev1.ResourceList{
		corev1.ResourceCPU:    *resource.NewMilliQuantity(nanoCPUs/1_000_000, resource.DecimalSI),
		corev1.ResourceMemory: *resource.NewQuantity(memory, resource.BinarySI),
	}}
}

func (p *Provider) proxyPod(pool, id string, spec sessionSpec) *corev1.Pod {
	container := sidecarContainer("proxy", spec.SidecarImage,
		"internal", "egress-proxy", "--config", configDir+"/"+configKey,
		"--bind-address", "$(POD_IP)")
	container.Env = append(container.Env, corev1.EnvVar{
		Name: "POD_IP",
		ValueFrom: &corev1.EnvVarSource{
			FieldRef: &corev1.ObjectFieldSelector{FieldPath: "status.podIP"},
		},
	})
	container.VolumeMounts = []corev1.VolumeMount{
		{Name: configVolume, MountPath: configDir, ReadOnly: true},
		{Name: socketVolume, MountPath: socketDir},
	}
	pod := p.basePod(p.meta(pool, id, "proxy", provider.RoleSidecar), container)
	keys := []corev1.KeyToPath{{Key: configKey, Path: configKey}}
	if spec.Routes {
		keys = append(keys, corev1.KeyToPath{Key: routesKey, Path: routesKey})
	}
	pod.Spec.SecurityContext = &corev1.PodSecurityContext{FSGroup: new(int64(proxyUser))}
	pod.Spec.Volumes = []corev1.Volume{
		{Name: configVolume, Secret: &corev1.SecretVolumeSource{
			SecretName: objectName(id, "config"), Items: keys, DefaultMode: new(int32(0o440)),
		}},
		{Name: socketVolume, EmptyDir: &corev1.EmptyDirVolumeSource{}},
	}
	return pod
}

func isolate(pod *corev1.Pod) *corev1.Pod {
	pod.Spec.DNSPolicy = corev1.DNSNone
	pod.Spec.DNSConfig = &corev1.PodDNSConfig{Nameservers: []string{"127.0.0.1"}}
	return pod
}

func (p *Provider) probePod(
	pool, id string, spec sessionSpec, proxy netip.AddrPort,
) *corev1.Pod {
	container := sidecarContainer("probe", spec.SidecarImage,
		"internal", "egress-probe", "--proxy", proxy.String(), "--isolated")
	pod := p.basePod(p.meta(pool, id, "probe", provider.RoleProbe), container)
	if p.cfg.RuntimeClassName != "" {
		pod.Spec.RuntimeClassName = &p.cfg.RuntimeClassName
	}
	return isolate(pod)
}

func proxyEnv(proxy netip.Addr) []corev1.EnvVar {
	var out []corev1.EnvVar
	url := "http://" + netip.AddrPortFrom(proxy, proxyPort).String()
	for _, name := range provider.WorkspaceProxyNames() {
		var value string
		switch name {
		case provider.HTTPProxy, provider.HTTPSProxy:
			value = url
		case provider.NoProxy:
			value = "127.0.0.1,localhost,::1," + provider.SidecarHost
		}
		out = append(out,
			corev1.EnvVar{Name: name, Value: value},
			corev1.EnvVar{Name: strings.ToLower(name), Value: value})
	}
	return out
}

func (p *Provider) jobPod(pool, id string, spec sessionSpec, proxy netip.Addr) *corev1.Pod {
	container := corev1.Container{
		Name: "job", Image: spec.Image, Env: proxyEnv(proxy),
		SecurityContext: restricted(),
		Resources:       limits(spec.Limits.NanoCPUs, spec.Limits.MemoryBytes),
	}
	pod := p.basePod(p.meta(pool, id, "", provider.RoleWorkspace), container)
	pod.Spec.HostAliases = []corev1.HostAlias{{
		IP: proxy.String(), Hostnames: []string{provider.SidecarHost},
	}}
	if p.cfg.RuntimeClassName != "" {
		pod.Spec.RuntimeClassName = &p.cfg.RuntimeClassName
	}
	return isolate(pod)
}
