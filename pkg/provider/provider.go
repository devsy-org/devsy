package provider

import (
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/config"
	"sigs.k8s.io/yaml"
)

const (
	CommandEnv = "COMMAND"
)

type ProviderConfig struct {
	// Name is the name of the provider
	Name string `json:"name,omitempty"`

	// Version is the provider version
	Version string `json:"version,omitempty"`

	// Icon holds an image URL that will be displayed
	Icon string `json:"icon,omitempty"`

	// IconDark holds an image URL that will be displayed in dark mode
	IconDark string `json:"iconDark,omitempty"`

	// IconRevision selects the immutable cached icon revision installed with this
	// provider. It is generated at install time and never read from author manifests.
	IconRevision string `json:"iconRevision,omitempty"`

	// Home holds the provider home URL
	Home string `json:"home,omitempty"`

	// Source is the source the provider was loaded from
	Source ProviderSource `json:"source"`

	// Description is the provider description
	Description string `json:"description,omitempty"`

	// OptionGroups holds information how to display options
	OptionGroups []ProviderOptionGroup `json:"optionGroups,omitempty"`

	// Options are the provider options.
	Options map[string]*types.Option `json:"options,omitempty"`

	MachineProfiles map[string]*MachineProfile `json:"machineProfiles,omitempty"`

	Isolation string `json:"isolation,omitempty"`

	Requires *ProviderRequirements `json:"requires,omitempty"`

	// Agent allows you to override agent configuration
	Agent ProviderAgentConfig `json:"agent"`

	// Exec holds the provider commands
	Exec ProviderCommands `json:"exec"`

	// Binaries is an optional field to specify a binary to execute the commands
	Binaries map[string][]*ProviderBinary `json:"binaries,omitempty"`
}

type ProviderOptionGroup struct {
	// Name is the display name of the option group
	Name string `json:"name,omitempty"`

	// Options are the options that belong to this group
	Options []string `json:"options,omitempty"`

	// DefaultVisible defines if the option group should be visible by default
	DefaultVisible bool `json:"defaultVisible,omitempty"`
}

type ProviderSource struct {
	// Internal means provider was received internally
	Internal bool `json:"internal,omitempty"`

	// Github source for the provider
	Github string `json:"github,omitempty"`

	// File source for the provider
	File string `json:"file,omitempty"`

	// URL where the provider was downloaded from
	URL string `json:"url,omitempty"`

	// Raw is the exact string we used to load the provider
	Raw string `json:"raw,omitempty"`

	// ResolvedRef is the effective GitHub release tag this installation was taken
	// from. It is installation provenance, not a pin for future updates.
	ResolvedRef string `json:"resolvedRef,omitempty"`

	// ResolvedManifestURL is the logical manifest URL used as the base for
	// source-relative assets. Query strings and credentials are never stored.
	ResolvedManifestURL string `json:"resolvedManifestURL,omitempty"`

	PreviousRef string `json:"previousRef,omitempty"`
}

type ProviderAgentConfig struct {
	// Local defines if Devsy is running locally
	Local types.StrBool `json:"local,omitempty"`

	// Path is the binary path inside the server devsy will expect the agent binary
	Path string `json:"path,omitempty"`

	// DataPath is the agent path where data is stored
	DataPath string `json:"dataPath,omitempty"`

	// DownloadURL is the base url where to download the agent from
	DownloadURL string `json:"downloadURL,omitempty"`

	// Timeout is the Go duration (e.g. 10m) of inactivity after which the agent
	// tries to turn off the server.
	Timeout string `json:"inactivityTimeout,omitempty"`

	// ContainerTimeout is the Go duration (e.g. 10m) of inactivity after which the
	// container is stopped. Empty or zero disables it.
	ContainerTimeout string `json:"containerInactivityTimeout,omitempty"`

	// InjectGitCredentials signals Devsy if git credentials should get synced into
	// the remote machine for cloning the repository.
	InjectGitCredentials types.StrBool `json:"injectGitCredentials,omitempty"`

	// InjectDockerCredentials signals Devsy if docker credentials should get synced
	// into the remote machine for pulling and pushing images.
	InjectDockerCredentials types.StrBool `json:"injectDockerCredentials,omitempty"`

	// Exec commands that can be used on the remote
	Exec ProviderAgentConfigExec `json:"exec"`

	// Binaries is an optional field to specify a binary to execute the commands
	Binaries map[string][]*ProviderBinary `json:"binaries,omitempty"`

	// Dockerless holds custom dockerless configuration
	Dockerless ProviderDockerlessOptions `json:"dockerless"`

	// Driver selects the runtime used to deploy the devcontainer.
	Driver string `json:"driver,omitempty"`

	// Docker holds docker specific configuration
	Docker ProviderDockerDriverConfig `json:"docker"`

	// Custom holds custom driver specific configuration
	Custom ProviderCustomDriverConfig `json:"custom"`

	// Kubernetes holds kubernetes specific configuration
	Kubernetes ProviderKubernetesDriverConfig `json:"kubernetes"`

	// Apple holds Apple container specific configuration
	Apple ProviderAppleDriverConfig `json:"apple"`

	// Microsandbox holds microsandbox microVM specific configuration
	Microsandbox ProviderMicrosandboxDriverConfig `json:"microsandbox"`

	External ProviderExternalDriverConfig `json:"external,omitzero"`
}

type ContainerAgentConfig struct {
	Local types.StrBool `json:"local,omitempty"`
}

func (c ContainerAgentConfig) IsLocal() bool {
	local, _ := c.Local.Bool()
	return local
}

type ProviderDockerlessOptions struct {
	// Disabled signals if dockerless building is disabled
	Disabled types.StrBool `json:"disabled,omitempty"`

	// Image is the image of the dockerless container to start
	Image string `json:"image,omitempty"`

	// IgnorePaths are additional ignore paths that should be ignored during deletion
	IgnorePaths string `json:"ignorePaths,omitempty"`

	// Registry to use as remote cache
	RegistryCache string `json:"registryCache,omitempty"`

	// DisableDockerCredentials prevents docker credentials from getting injected
	DisableDockerCredentials types.StrBool `json:"disableDockerCredentials,omitempty"`
}

func (a ProviderAgentConfig) IsDockerDriver() bool {
	return a.Driver == "" || a.Driver == DockerDriver
}

// ContainerInstallPath is where the agent binary lives inside the container
// for this driver: config.ContainerDevsyHelperLocation by default, or the
// Kubernetes driver's AgentInstallPath override when set (a writable path
// for non-root containers, e.g. an OpenShift restricted-SCC pod).
func (a ProviderAgentConfig) ContainerInstallPath() string {
	if a.Driver == KubernetesDriver && a.Kubernetes.AgentInstallPath != "" {
		return a.Kubernetes.AgentInstallPath
	}
	return config.ContainerDevsyHelperLocation
}

// runAsFields is the subset of corev1.SecurityContext this package needs to
// judge effective non-root execution, without depending on k8s.io/api.
type runAsFields struct {
	RunAsUser    *int64 `json:"runAsUser,omitempty"`
	RunAsNonRoot *bool  `json:"runAsNonRoot,omitempty"`
}

// unmarshalInlineOrFile parses raw as inline YAML into out, falling back to
// treating raw as a file path on failure. It mirrors the Kubernetes driver's
// own dual-mode parsing of AGENT_SECURITY_CONTEXT and POD_MANIFEST_TEMPLATE
// (internal/driver/kubernetes: parseSecurityContext, getPodTemplate).
func unmarshalInlineOrFile(raw string, out any) error {
	if err := yaml.Unmarshal([]byte(raw), out); err == nil {
		return nil
	}
	p, err := filepath.Abs(raw)
	if err != nil {
		return err
	}
	body, err := os.ReadFile(
		p,
	) // #nosec G304 -- path comes from the operator-controlled provider config, not untrusted input
	if err != nil {
		return err
	}
	return yaml.Unmarshal(body, out)
}

// minimalPodManifest is the subset of corev1.Pod this package needs to
// resolve a podManifestTemplate's pod- and per-container run-as overrides,
// without depending on k8s.io/api.
type minimalPodManifest struct {
	Spec minimalPodSpec `json:"spec"`
}

type minimalPodSpec struct {
	SecurityContext *runAsFields       `json:"securityContext,omitempty"`
	Containers      []minimalContainer `json:"containers"`
}

type minimalContainer struct {
	Name            string       `json:"name"`
	SecurityContext *runAsFields `json:"securityContext,omitempty"`
}

// podManifestRunAsFields returns the pod-level and named "devsy" container
// run-as fields from a podManifestTemplate, or nil fields if the template is
// empty, unparsable, or contains no corresponding values.
func podManifestRunAsFields(podManifestTemplate string) (pod, container *runAsFields) {
	if podManifestTemplate == "" {
		return nil, nil
	}
	var manifest minimalPodManifest
	if err := unmarshalInlineOrFile(podManifestTemplate, &manifest); err != nil {
		return nil, nil
	}
	for _, c := range manifest.Spec.Containers {
		if c.Name == config.BinaryName {
			return manifest.Spec.SecurityContext, c.SecurityContext
		}
	}
	return manifest.Spec.SecurityContext, nil
}

// effectiveKubernetesRunAsFields resolves the run-as fields Devsy's
// Kubernetes driver actually applies to the "devsy" container. Container-level
// fields from podManifestTemplate override AGENT_SECURITY_CONTEXT fields,
// which override pod-level fields (internal/driver/kubernetes: resolveContainer-
// SecurityContext, mergeContainer). The generated default container security
// context explicitly runs as root, so pod-level fields are effective only when
// strict security or an agent security context removes those defaults.
func mergeRunAsFields(dst *runAsFields, haveAny *bool, fields *runAsFields) {
	if fields == nil {
		return
	}
	if fields.RunAsUser != nil {
		dst.RunAsUser = fields.RunAsUser
		*haveAny = true
	}
	if fields.RunAsNonRoot != nil {
		dst.RunAsNonRoot = fields.RunAsNonRoot
		*haveAny = true
	}
}

func normalizeRunAsFields(dst, override *runAsFields) {
	if override == nil ||
		override.RunAsUser != nil ||
		override.RunAsNonRoot == nil || !*override.RunAsNonRoot ||
		dst.RunAsUser == nil || *dst.RunAsUser != 0 {
		return
	}
	dst.RunAsUser = nil
}

func effectiveKubernetesRunAsFields(k ProviderKubernetesDriverConfig) *runAsFields {
	var sc runAsFields
	haveAny := false

	podFields, containerFields := podManifestRunAsFields(k.PodManifestTemplate)
	switch {
	case k.AgentSecurityContext != "":
		var agentFields runAsFields
		if err := unmarshalInlineOrFile(k.AgentSecurityContext, &agentFields); err == nil {
			mergeRunAsFields(&sc, &haveAny, podFields)
			mergeRunAsFields(&sc, &haveAny, &agentFields)
		}
	case k.StrictSecurity == config.BoolTrue:
		mergeRunAsFields(&sc, &haveAny, podFields)
	default:
		rootUID := int64(0)
		root := false
		sc.RunAsUser = &rootUID
		sc.RunAsNonRoot = &root
		haveAny = true
	}
	mergeRunAsFields(&sc, &haveAny, containerFields)
	normalizeRunAsFields(&sc, containerFields)
	if !haveAny {
		return nil
	}
	return &sc
}

// RunsFixedNonRootUser reports whether the effective Kubernetes container
// security context explicitly guarantees the container runs as a fixed
// non-root UID. STRICT_SECURITY can expose pod-level run-as fields because it
// removes the generated root defaults; an agent context can also omit those
// fields and inherit the pod-level values.
func (a ProviderAgentConfig) RunsFixedNonRootUser() bool {
	if a.Driver != KubernetesDriver {
		return false
	}
	sc := effectiveKubernetesRunAsFields(a.Kubernetes)
	if sc == nil {
		return false
	}
	return (sc.RunAsNonRoot != nil && *sc.RunAsNonRoot) ||
		(sc.RunAsUser != nil && *sc.RunAsUser != 0)
}

const (
	DockerDriver       = "docker"
	KubernetesDriver   = "kubernetes"
	CustomDriver       = "custom"
	AppleDriver        = "apple"
	MicrosandboxDriver = "microsandbox"
	ExternalDriver     = "external"
)

// ProviderExternalDriverConfig selects a declared agent binary, not a PATH executable.
type ProviderExternalDriverConfig struct {
	Binary string `json:"binary,omitempty"`
	// Args is static argv appended to the executable, without shell or option expansion.
	Args         types.StrArray `json:"args,omitempty"`
	ImageBackend string         `json:"imageBackend,omitempty"`
}

// ProviderAppleDriverConfig holds configuration for the Apple container driver,
// which runs Linux containers as lightweight VMs on Apple silicon (macOS 26+).
type ProviderAppleDriverConfig struct {
	// Path where to find the `container` binary, defaults to 'container'
	Path string `json:"path,omitempty"`

	// Rosetta enables x86_64 emulation inside the guest.
	Rosetta types.StrBool `json:"rosetta,omitempty"`

	// Environment variables to set when running `container` commands
	Env map[string]string `json:"env,omitempty"`
}

// ProviderMicrosandboxDriverConfig holds configuration for the microsandbox
// driver, which boots the devcontainer OCI image as a hardware-isolated microVM
// (libkrun) via the microsandbox runtime.
type ProviderMicrosandboxDriverConfig struct {
	// Memory is the guest memory limit in MiB. Empty uses the runtime default.
	Memory string `json:"memory,omitempty"`

	// CPUs is the number of virtual CPUs. Empty uses the runtime default.
	CPUs string `json:"cpus,omitempty"`

	// MaxMemory is the hotplug memory ceiling in MiB. Empty uses the default.
	MaxMemory string `json:"maxMemory,omitempty"`

	// MaxCPUs is the hotplug CPU ceiling. Empty uses the default.
	MaxCPUs string `json:"maxCpus,omitempty"`

	// BlockEgress denies outbound public network (sandbox hardening).
	BlockEgress types.StrBool `json:"blockEgress,omitempty"`

	// Ephemeral removes the sandbox's disk state when it stops.
	Ephemeral types.StrBool `json:"ephemeral,omitempty"`

	// Storage is the OCI root disk size in GiB. Empty uses the runtime default.
	Storage string `json:"storage,omitempty"`

	// WorkspaceHostPermissions controls host permission mirroring for the primary workspace bind mount.
	WorkspaceHostPermissions string `json:"workspaceHostPermissions,omitempty"`

	// WorkspaceStatVirtualization controls stat virtualization for the primary workspace bind mount.
	WorkspaceStatVirtualization string `json:"workspaceStatVirtualization,omitempty"`
}

type ProviderCustomDriverConfig struct {
	// FindDevContainer is used to find an existing devcontainer
	FindDevContainer types.StrArray `json:"findDevContainer,omitempty"`

	// CommandDevContainer is used to execute a command in the devcontainer
	CommandDevContainer types.StrArray `json:"commandDevContainer,omitempty"`

	// TargetArchitecture is used to find out the target architecture
	TargetArchitecture types.StrArray `json:"targetArchitecture,omitempty"`

	// RunDevContainer is used to actually run the devcontainer
	RunDevContainer types.StrArray `json:"runDevContainer,omitempty"`

	// StartDevContainer is used to start the devcontainer
	StartDevContainer types.StrArray `json:"startDevContainer,omitempty"`

	// StopDevContainer is used to stop the devcontainer
	StopDevContainer types.StrArray `json:"stopDevContainer,omitempty"`

	// DeleteDevContainer is used to delete the devcontainer
	DeleteDevContainer types.StrArray `json:"deleteDevContainer,omitempty"`

	// CanReprovision returns true if the driver can reprovision the devcontainer
	CanReprovision types.StrBool `json:"canReprovision,omitempty"`

	// GetDevContainerLogs returns the logs of the devcontainer
	GetDevContainerLogs types.StrArray `json:"getDevContainerLogs,omitempty"`
}

type ProviderDockerDriverConfig struct {
	// Path where to find the docker binary, defaults to 'docker'
	Path string `json:"path,omitempty"`

	// If false, Devsy will not try to install docker into the machine.
	Install         types.StrBool `json:"install,omitempty"`
	ConfigureDaemon types.StrBool `json:"configureDaemon,omitempty"`

	// Builder to use with docker
	Builder string `json:"builder,omitempty"`

	// Environment variables to set when running docker commands
	Env map[string]string `json:"env,omitempty"`

	// HelperImage overrides the helper image for volume operations. Empty falls
	// back to DEVSY_HELPER_IMAGE, then config.DefaultHelperImage.
	HelperImage string `json:"helperImage,omitempty"`

	// Runtime identifies the container runtime explicitly (docker, podman, nerdctl).
	// When empty, the runtime is auto-detected from the binary at Path.
	Runtime string `json:"runtime,omitempty"`

	// Elevation optionally runs docker commands through a privilege-elevation
	// helper for rootful daemons whose socket is not accessible to the current
	// user. One of "" / "none" (disabled), "pkexec", "sudo", or "doas".
	Elevation string `json:"elevation,omitempty"`
}

type ProviderKubernetesDriverConfig struct {
	KubernetesContext   string `json:"kubernetesContext,omitempty"`
	KubernetesConfig    string `json:"kubernetesConfig,omitempty"`
	KubernetesNamespace string `json:"kubernetesNamespace,omitempty"`
	PodTimeout          string `json:"podTimeout,omitempty"`

	KubernetesPullSecretsEnabled string `json:"kubernetesPullSecretsEnabled,omitempty"`
	CreateNamespace              string `json:"createNamespace,omitempty"`
	ClusterRole                  string `json:"clusterRole,omitempty"`
	ServiceAccount               string `json:"serviceAccount,omitempty"`

	Architecture    string `json:"architecture,omitempty"`
	ImageConfigFile string `json:"imageConfigFile,omitempty"`
	// InactivityTimeout is a deprecated alias of Agent.ContainerTimeout, used only
	// when the canonical field is empty.
	InactivityTimeout string `json:"inactivityTimeout,omitempty"`
	StorageClass      string `json:"storageClass,omitempty"`

	DiskSize             string `json:"diskSize,omitempty"`
	PvcAccessMode        string `json:"pvcAccessMode,omitempty"`
	PvcAnnotations       string `json:"pvcAnnotations,omitempty"`
	NodeSelector         string `json:"nodeSelector,omitempty"`
	Resources            string `json:"resources,omitempty"`
	WorkspaceVolumeMount string `json:"workspaceVolumeMount,omitempty"`

	PodManifestTemplate string `json:"podManifestTemplate,omitempty"`
	Labels              string `json:"labels,omitempty"`

	StrictSecurity       string `json:"strictSecurity,omitempty"`
	AgentSecurityContext string `json:"agentSecurityContext,omitempty"`

	// AgentInstallPath overrides where the agent binary is installed inside
	// the devsy/devsy-init containers. Defaults to /usr/local/bin/devsy,
	// which requires root to write; set this (to a path under a writable
	// mount, e.g. the workspace volume) when running non-root so delivery
	// and the container's own entrypoint agree on a writable location.
	AgentInstallPath string `json:"agentInstallPath,omitempty"`

	// KubernetesUserNamespaces opts into setting spec.hostUsers to false
	// (unless a pod template already sets it), so the kubelet maps the
	// container's UIDs into a Linux user namespace instead of the host's.
	// Defaults unset: STRICT_SECURITY and AGENT_SECURITY_CONTEXT also set
	// HostUsers false for OpenShift restricted-v3 compatibility. The field's
	// mere presence requires the cluster's UserNamespacesSupport feature gate
	// (on by default only from Kubernetes 1.33) and node-level user-namespace
	// support (Linux kernel 6.3+, containerd 2.0+/CRI-O 1.25+); use a pod
	// template to override HostUsers on clusters without that support.
	KubernetesUserNamespaces string `json:"kubernetesUserNamespaces,omitempty"`
}

type ProviderAgentConfigExec struct {
	// Shutdown is the remote command to run when the remote machine
	// should shutdown.
	Shutdown types.StrArray `json:"shutdown,omitempty"`
}

type ProviderBinary struct {
	// The current OS
	OS string `json:"os,omitempty"`

	// The current Arch
	Arch string `json:"arch,omitempty"`

	// Checksum is the sha256 hash of the binary
	Checksum string `json:"checksum,omitempty"`

	// Path is the binary url to download from or relative path to use
	Path string `json:"path,omitempty"`

	// ArchivePath is the path within the archive to extract
	ArchivePath string `json:"archivePath,omitempty"`

	// Name is the name of the binary to store locally
	Name string `json:"name,omitempty"`
}

type ProviderCancellationMode string

const (
	ProviderCancellationDefault ProviderCancellationMode = ""
	ProviderCancellationFile    ProviderCancellationMode = "file"
)

type ProviderCommands struct {
	Cancellation ProviderCancellationMode `json:"cancellation,omitempty"`

	// Init is run directly after `devsy provider init`
	Init types.StrArray `json:"init,omitempty"`

	// Command executes a command on the server
	Command types.StrArray `json:"command,omitempty"`

	// Create creates a new server
	Create types.StrArray `json:"create,omitempty"`

	// Delete destroys a server
	Delete types.StrArray `json:"delete,omitempty"`

	// Start starts a stopped server
	Start types.StrArray `json:"start,omitempty"`

	// Stop stops a running server
	Stop types.StrArray `json:"stop,omitempty"`

	// Status retrieves the server status
	Status types.StrArray `json:"status,omitempty"`

	// Describe retrieves the server description
	Describe types.StrArray `json:"describe,omitempty"`

	// Proxy proxies commands
	Proxy *ProxyCommands `json:"proxy,omitempty"`

	// Daemon commands
	Daemon *DaemonCommands `json:"daemon,omitempty"`
}

type ProxyCommands struct {
	// Up proxies the up command
	Up types.StrArray `json:"up,omitempty"`

	// Stop proxies the stop command
	Stop types.StrArray `json:"stop,omitempty"`

	// Delete proxies the delete command
	Delete types.StrArray `json:"delete,omitempty"`

	// Ssh proxies the ssh command
	Ssh types.StrArray `json:"ssh,omitempty"`

	// Status proxies the status command
	Status types.StrArray `json:"status,omitempty"`

	// Health checks the health of the platform
	Health types.StrArray `json:"health,omitempty"`

	// Create creates entities associated with this provider
	Create CreateProxyCommands `json:"create"`

	// Get gets entities associated with this provider
	Get GetProxyCommands `json:"get"`

	// List lists all entities associated with this provider
	List ListProxyCommands `json:"list"`

	// Watch lists all entities associated with this provider and then watches for changes
	Watch WatchProxyCommands `json:"watch"`

	// Update updates entities associated with this provider
	Update UpdateProxyCommands `json:"update"`
}

type ListProxyCommands struct {
	// Workspaces lists all workspaces
	Workspaces types.StrArray `json:"workspaces,omitempty"`

	// Projects lists all projects
	Projects types.StrArray `json:"projects,omitempty"`

	// Templates lists all templates in a project
	Templates types.StrArray `json:"templates,omitempty"`

	// Clusters lists all clusters and runners in a project
	Clusters types.StrArray `json:"clusters,omitempty"`
}

type WatchProxyCommands struct {
	// Workspaces watches all workspaces and updates on changes
	Workspaces types.StrArray `json:"workspaces,omitempty"`
}

type CreateProxyCommands struct {
	// Workspace creates a workspace instance
	Workspace types.StrArray `json:"workspace,omitempty"`
}

type GetProxyCommands struct {
	// Workspace gets a workspace instance
	Workspace types.StrArray `json:"workspace,omitempty"`

	// Self gets self for this provider
	Self types.StrArray `json:"self,omitempty"`

	// Version gets the for this platform instance
	Version types.StrArray `json:"version,omitempty"`
}

type UpdateProxyCommands struct {
	// Workspace updates a workspace instance
	Workspace types.StrArray `json:"workspace,omitempty"`
}

type DaemonCommands struct {
	// Start starts the daemon
	Start types.StrArray `json:"start,omitempty"`
	// Status gets the daemon status
	Status types.StrArray `json:"status,omitempty"`
}

type SubOptions struct {
	Options map[string]*types.Option `json:"options,omitempty"`
}

func (c *ProviderConfig) IsMachineProvider() bool {
	return len(c.Exec.Create) > 0
}

func (c *ProviderConfig) IsProxyProvider() bool {
	return c.Exec.Proxy != nil
}

func (c *ProviderConfig) HasHealthCheck() bool {
	return c.Exec.Proxy != nil && len(c.Exec.Proxy.Health) > 0
}

func (c *ProviderConfig) IsDaemonProvider() bool {
	return c.Exec.Daemon != nil
}
