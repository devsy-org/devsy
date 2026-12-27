package config

import (
	"encoding/json"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/devsy-org/devsy/internal/secrets"
	"github.com/devsy-org/devsy/internal/types"
)

type MergedDevContainerConfig struct {
	DevContainerConfigBase  `json:",inline"`
	UpdatedConfigProperties `json:",inline"`
	NonComposeBase          `json:",inline"`
	ImageContainer          `json:",inline"`
	ComposeContainer        `json:",inline"`
	DockerfileContainer     `json:",inline"`
	RunningContainer        `json:",inline"`

	// Origin is the origin from where this config was loaded
	Origin string `json:"-"`
}

type DevContainerConfig struct {
	DevContainerConfigBase `json:",inline"`
	DevContainerActions    `json:",inline"`
	NonComposeBase         `json:",inline"`
	ImageContainer         `json:",inline"`
	ComposeContainer       `json:",inline"`
	DockerfileContainer    `json:",inline"`
	RunningContainer       `json:",inline"`

	// Sources retains declaring-file provenance for phase-aware overlays.
	Sources []ConfigSource `json:"-"`

	// Origin is the origin from where this config was loaded
	Origin string `json:"-"`
}

func CloneDevContainerConfig(config *DevContainerConfig) *DevContainerConfig {
	out := &DevContainerConfig{}
	_ = convert(config, out)
	out.Origin = config.Origin
	out.Sources = append([]ConfigSource(nil), config.Sources...)
	return out
}

type DevContainerConfigBase struct {
	// Path(s) to other devcontainer.json files to inherit from.
	Extends ExtendsRef `json:"extends,omitempty"`

	// A name for the dev container which can be displayed to the user.
	Name string `json:"name,omitempty"`

	// Features to add to the dev container.
	Features map[string]any `json:"features,omitempty"`

	// Array consisting of the Feature id (without the semantic version) of Features in the order the user wants them to be
	// installed.
	OverrideFeatureInstallOrder []string `json:"overrideFeatureInstallOrder,omitempty"`

	// Ports that are forwarded from the container to the local machine. Can be an integer port number, or a string of the
	// format "host:port_number".
	ForwardPorts types.StrIntArray `json:"forwardPorts,omitempty"`

	// Set default properties that are applied when a specific port number is forwarded.
	PortsAttributes map[string]PortAttribute `json:"portsAttributes,omitempty"`

	// Set default properties that are applied to all ports that don't get properties from the setting
	// `remote.portsAttributes`.
	OtherPortsAttributes *PortAttribute `json:"otherPortsAttributes,omitempty"`

	// Controls whether on Linux the container's user should be updated with the local user's UID and GID. On by default
	// when opening from a local folder.
	UpdateRemoteUserUID *bool `json:"updateRemoteUserUID,omitempty"`

	// Remote environment variables to set for processes spawned in the container including lifecycle scripts and any
	// remote editor/IDE server process.
	RemoteEnv map[string]*string `json:"remoteEnv,omitempty"`

	// The username to use for spawning processes in the container including lifecycle scripts and any remote editor/IDE
	// server process. The default is the same user as the container.
	RemoteUser string `json:"remoteUser,omitempty"`

	// A command to run locally before anything else. This command is run before "onCreateCommand". If this is a single
	// string, it will be run in a shell. If this is an array of strings, it will be run as a single command without shell.
	InitializeCommand types.LifecycleHook `json:"initializeCommand,omitempty"`

	// Action to take when the user disconnects from the container in their editor. The default is to stop the container.
	ShutdownAction string `json:"shutdownAction,omitempty"`

	// The user command to wait for before continuing execution in the background while the UI is starting up. The default
	// is "updateContentCommand".
	WaitFor string `json:"waitFor,omitempty"`

	// User environment probe to run. The default is "loginInteractiveShell".
	UserEnvProbe string `json:"userEnvProbe,omitempty"`

	// Host hardware requirements.
	HostRequirements *HostRequirements `json:"hostRequirements,omitempty"`

	// Whether to overwrite the command specified in the image. The default is true.
	OverrideCommand *bool `json:"overrideCommand,omitempty"`

	// The path of the workspace folder inside the container.
	WorkspaceFolder string `json:"workspaceFolder,omitempty"`

	// Deprecated: Use 'customizations/vscode/settings' instead
	// Machine specific settings that should be copied into the container. These are only copied when connecting to the
	// container for the first time, rebuilding the container then triggers it again.
	Settings map[string]any `json:"settings,omitempty"`

	// Deprecated: Use 'customizations/vscode/extensions' instead
	// An array of extensions that should be installed into the container.
	Extensions []string `json:"extensions,omitempty"`

	// Deprecated: Use 'customizations/vscode/devPort' instead
	// The port VS Code can use to connect to its backend.
	DevPort int `json:"devPort,omitempty"`

	// Secrets declared by the dev container. Keys are secret names; values describe the secret.
	// At runtime, each key is looked up in the host environment and, if set, injected into lifecycle commands.
	Secrets map[string]SecretConfig `json:"secrets,omitempty"`
}

// SecretConfig describes a secret declared in devcontainer.json.
type SecretConfig struct {
	Description      string `json:"description,omitempty"`
	DocumentationUrl string `json:"documentationUrl,omitempty"`
}

type DevContainerActions struct {
	// A command to run when creating the container. This command is run after "initializeCommand" and before
	// "updateContentCommand". If this is a single string, it will be run in a shell. If this is an array of strings, it
	// will be run as a single command without shell.
	OnCreateCommand types.LifecycleHook `json:"onCreateCommand,omitempty"`

	// A command to run when creating the container and rerun when the workspace content was updated while creating the
	// container.
	// This command is run after "onCreateCommand" and before "postCreateCommand". If this is a single string, it will be
	// run in a shell.
	// If this is an array of strings, it will be run as a single command without shell.
	UpdateContentCommand types.LifecycleHook `json:"updateContentCommand,omitempty"`

	// A command to run after creating the container. This command is run after "updateContentCommand" and before
	// "postStartCommand".
	// If this is a single string, it will be run in a shell. If this is an array of strings, it will be run as a single
	// command without shell.
	PostCreateCommand types.LifecycleHook `json:"postCreateCommand,omitempty"`

	// A command to run after starting the container. This command is run after "postCreateCommand" and before
	// "postAttachCommand".
	// If this is a single string, it will be run in a shell. If this is an array of strings, it will be run as a single
	// command without shell.
	PostStartCommand types.LifecycleHook `json:"postStartCommand,omitempty"`

	// A command to run when attaching to the container. This command is run after "postStartCommand".
	// If this is a single string, it will be run in a shell. If this is an array of strings, it will be run as a single
	// command without shell.
	PostAttachCommand types.LifecycleHook `json:"postAttachCommand,omitempty"`

	// Tool-specific configuration. Each tool should use a JSON object subproperty with a unique name to group its
	// customizations.
	Customizations map[string]any `json:"customizations,omitempty"`
}

type UpdatedConfigProperties struct {
	// Entrypoint script that should fire at container start up.
	Entrypoints []string `json:"entrypoints,omitempty"`

	// A command to run when creating the container. This command is run after "initializeCommand" and before
	// "updateContentCommand". If this is a single string, it will be run in a shell. If this is an array of strings, it
	// will be run as a single command without shell.
	OnCreateCommands []types.LifecycleHook `json:"onCreateCommand,omitempty"`

	// A command to run when creating the container and rerun when the workspace content was updated while creating the
	// container.
	// This command is run after "onCreateCommand" and before "postCreateCommand". If this is a single string, it will be
	// run in a shell.
	// If this is an array of strings, it will be run as a single command without shell.
	UpdateContentCommands []types.LifecycleHook `json:"updateContentCommand,omitempty"`

	// A command to run after creating the container. This command is run after "updateContentCommand" and before
	// "postStartCommand".
	// If this is a single string, it will be run in a shell. If this is an array of strings, it will be run as a single
	// command without shell.
	PostCreateCommands []types.LifecycleHook `json:"postCreateCommand,omitempty"`

	// A command to run after starting the container. This command is run after "postCreateCommand" and before
	// "postAttachCommand".
	// If this is a single string, it will be run in a shell. If this is an array of strings, it will be run as a single
	// command without shell.
	PostStartCommands []types.LifecycleHook `json:"postStartCommand,omitempty"`

	// A command to run when attaching to the container. This command is run after "postStartCommand".
	// If this is a single string, it will be run in a shell. If this is an array of strings, it will be run as a single
	// command without shell.
	PostAttachCommands []types.LifecycleHook `json:"postAttachCommand,omitempty"`

	// Tool-specific configuration. Each tool should use a JSON object subproperty with a unique name to group its
	// customizations.
	Customizations map[string][]any `json:"customizations,omitempty"`
}

type ComposeContainer struct {
	// The name of the docker-compose file(s) used to start the services.
	DockerComposeFile types.StrArray `json:"dockerComposeFile,omitempty"`

	// The service you want to work on. This is considered the primary container for your dev environment which your editor
	// will connect to.
	Service string `json:"service,omitempty"`

	// An array of services that should be started and stopped.
	RunServices []string `json:"runServices,omitempty"`
}

type ImageContainer struct {
	// The docker image that will be used to create the container.
	Image string `json:"image,omitempty"`
}

type NonComposeBase struct {
	// Application ports that are exposed by the container. This can be a single port or an array of ports. Each port can
	// be a number or a string.
	// A number is mapped to the same port on the host. A string is passed to Docker unchanged and can be used to map ports
	// differently,
	// e.g. "8000:8010".
	AppPort types.StrIntArray `json:"appPort,omitempty"`

	// Container environment variables.
	ContainerEnv map[string]string `json:"containerEnv,omitempty"`

	// The user the container will be started with. The default is the user on the Docker image.
	ContainerUser string `json:"containerUser,omitempty"`

	// Mounts points to set up when creating the container. See Docker's documentation for the --mount option for the
	// supported syntax.
	Mounts []*Mount `json:"mounts,omitempty"`

	// Passes the --init flag when creating the dev container.
	Init *bool `json:"init,omitempty"`

	// Passes the --privileged flag when creating the dev container.
	Privileged *bool `json:"privileged,omitempty"`

	// Passes docker capabilities to include when creating the dev container.
	CapAdd []string `json:"capAdd,omitempty"`

	// Passes docker security options to include when creating the dev container.
	SecurityOpt []string `json:"securityOpt,omitempty"`

	// The arguments required when starting in the container.
	RunArgs []string `json:"runArgs,omitempty"`

	// The --mount parameter for docker run. The default is to mount the project folder at /workspaces/$project.
	// Per the devcontainer spec, empty string suppresses the default workspace mount.
	WorkspaceMount *string `json:"workspaceMount,omitempty"`
}

type DockerfileContainer struct {
	// The location of the Dockerfile that defines the contents of the container. The path is relative to the folder
	// containing the `devcontainer.json` file.
	Dockerfile string `json:"dockerFile,omitempty"`

	// The location of the context folder for building the Docker image. The path is relative to the folder containing the
	// `devcontainer.json` file.
	Context string `json:"context,omitempty"`

	// Docker build-related options.
	Build *ConfigBuildOptions `json:"build,omitempty"`
}

type RunningContainer struct {
	ContainerID string `json:"containerID,omitempty"`
}

func (d DockerfileContainer) GetDockerfile() string {
	if d.Dockerfile != "" {
		return d.Dockerfile
	}
	if d.Build != nil && d.Build.Dockerfile != "" {
		return d.Build.Dockerfile
	}
	return ""
}

func (d DockerfileContainer) GetContext() string {
	if d.Context != "" {
		return d.Context
	}
	if d.Build != nil && d.Build.Context != "" {
		return d.Build.Context
	}
	return ""
}

func (d DockerfileContainer) GetTarget() string {
	if d.Build != nil {
		return d.Build.Target
	}
	return ""
}

func (d DockerfileContainer) GetArgs() map[string]string {
	if d.Build != nil {
		return d.Build.Args
	}
	return nil
}

func (d DockerfileContainer) GetOptions() []string {
	if d.Build != nil {
		return d.Build.Options
	}
	return nil
}

func (d DockerfileContainer) GetCacheFrom() types.StrArray {
	if d.Build != nil {
		return d.Build.CacheFrom
	}
	return nil
}

type ConfigBuildOptions struct {
	// The location of the Dockerfile that defines the contents of the container. The path is relative to the folder
	// containing the `devcontainer.json` file.
	Dockerfile string `json:"dockerfile,omitempty"`

	// The location of the context folder for building the Docker image. The path is relative to the folder containing the
	// `devcontainer.json` file.
	Context string `json:"context,omitempty"`

	// Target stage in a multi-stage build.
	Target string `json:"target,omitempty"`

	// Build arguments.
	Args map[string]string `json:"args,omitempty"`

	// The image to consider as a cache. Use an array to specify multiple images.
	CacheFrom types.StrArray `json:"cacheFrom,omitempty"`

	// Build cli options
	Options []string `json:"options,omitempty"`
}

type HostRequirements struct {
	// Number of required CPUs.
	CPUs int `json:"cpus,omitempty"`

	// Amount of required RAM in bytes. Supports units tb, gb, mb and kb.
	Memory string `json:"memory,omitempty"`

	// Amount of required disk space in bytes. Supports units tb, gb, mb and kb.
	Storage string `json:"storage,omitempty"`

	// If GPU support should be enabled. Accepts bool, string ("optional"), or object with cores/memory.
	GPU *GPURequirement `json:"gpu,omitempty"`
}

// GPURequirement represents the gpu field in hostRequirements.
// It supports bool, string, and object formats per the devcontainer spec.
type GPURequirement struct {
	Value     string // "true", "false", or "optional"
	Cores     int    // Object format, advisory
	GPUMemory string // Object format, advisory
}

// UnmarshalJSON handles bool, string, and object formats for the gpu field.
func (g *GPURequirement) UnmarshalJSON(data []byte) error {
	var raw any
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	switch v := raw.(type) {
	case bool:
		g.Value = strconv.FormatBool(v)
	case string:
		g.Value = v
	case map[string]any:
		g.parseObject(v)
	default:
		return fmt.Errorf("gpu: %w", types.ErrUnsupportedType)
	}
	return nil
}

// MarshalJSON produces the canonical JSON format so that round-tripping
// through json.Marshal/Unmarshal (used by Convert for deep copies) is lossless.
func (g GPURequirement) MarshalJSON() ([]byte, error) {
	if g.Cores > 0 || g.GPUMemory != "" {
		obj := map[string]any{}
		if g.Cores > 0 {
			obj["cores"] = g.Cores
		}
		if g.GPUMemory != "" {
			obj["memory"] = g.GPUMemory
		}
		return json.Marshal(obj)
	}
	b, err := strconv.ParseBool(g.Value)
	if err == nil {
		return json.Marshal(b)
	}
	return json.Marshal(g.Value)
}

func (g *GPURequirement) parseObject(obj map[string]any) {
	g.Value = "true"
	if f, ok := obj["cores"].(float64); ok {
		g.Cores = int(f)
	}
	if s, ok := obj["memory"].(string); ok {
		g.GPUMemory = s
	}
}

// ShouldEnableGPU determines if GPU should be enabled based on requirements and availability.
func (h *HostRequirements) ShouldEnableGPU(gpuAvailable bool) (enable bool, warnIfMissing bool) {
	if h == nil || h.GPU == nil {
		return false, false
	}

	if h.GPU.Value == gpuOptional {
		return gpuAvailable, false
	}

	required, err := strconv.ParseBool(h.GPU.Value)
	if err != nil {
		return false, false
	}

	if required && !gpuAvailable {
		return false, true
	}
	if !required {
		return false, false
	}
	return true, false
}

type PortAttribute struct {
	// Defines the action that occurs when the port is discovered for automatic forwarding
	// default=notify
	OnAutoForward string `json:"onAutoForward,omitempty"`

	// Automatically prompt for elevation (if needed) when this port is forwarded. Elevate is required if the local port is
	// a privileged port.
	ElevateIfNeeded bool `json:"elevateIfNeeded,omitempty"`

	// Label that will be shown in the UI for this port.
	// default=Application
	Label string `json:"label,omitempty"`

	// When true, a modal dialog will show if the chosen local port isn't used for forwarding.
	RequireLocalPort bool `json:"requireLocalPort,omitempty"`

	// The protocol to use when forwarding this port.
	Protocol string `json:"protocol,omitempty"`
}

const (
	ShutdownActionNone          = "none"
	ShutdownActionStopContainer = "stopContainer"
	ShutdownActionStopCompose   = "stopCompose"
)

// SecretsMountDir is the in-container tmpfs directory where file-delivered
// secrets are written, matching the Docker/Podman convention.
const SecretsMountDir = "/run/secrets"

const SecretsEnvDir = "/run/devsy/secrets-env" // #nosec G101 -- this is a mount path, not a credential.

const LimitEnvFile = "/etc/devsy/limit.env"

const (
	AutoForwardIgnore          = "ignore"
	AutoForwardNotify          = "notify"
	AutoForwardSilent          = "silent"
	AutoForwardOpenBrowser     = "openBrowser"
	AutoForwardOpenBrowserOnce = "openBrowserOnce"
	AutoForwardOpenPreview     = "openPreview"
	ProtocolHTTPS              = "https"
)

// ResolvePortAttribute checks portsAttributes in spec precedence order.
// It tries the exact port key first, then a range key such as "8080-8090",
// then any other key treated as a regex tested against the port number's
// decimal string, and finally falls back to fallback. When multiple range or
// regex keys match the same port, the lexicographically smallest key
// wins.
func ResolvePortAttribute(
	port int,
	portsAttrs map[string]PortAttribute,
	fallback *PortAttribute,
) PortAttribute {
	if portsAttrs != nil {
		portStr := strconv.Itoa(port)
		if attr, ok := portsAttrs[portStr]; ok {
			return attr
		}
		keys := sortedPortAttrKeys(portsAttrs)
		if attr, ok := findPortRangeMatch(keys, portsAttrs, port); ok {
			return attr
		}
		if attr, ok := findPortRegexMatch(keys, portsAttrs, portStr); ok {
			return attr
		}
	}
	if fallback != nil {
		return *fallback
	}
	return PortAttribute{}
}

func sortedPortAttrKeys(portsAttrs map[string]PortAttribute) []string {
	keys := make([]string, 0, len(portsAttrs))
	for key := range portsAttrs {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func findPortRangeMatch(
	keys []string,
	portsAttrs map[string]PortAttribute,
	port int,
) (PortAttribute, bool) {
	for _, key := range keys {
		if matchPortRange(key, port) {
			return portsAttrs[key], true
		}
	}
	return PortAttribute{}, false
}

func findPortRegexMatch(
	keys []string,
	portsAttrs map[string]PortAttribute,
	portStr string,
) (PortAttribute, bool) {
	for _, key := range keys {
		if exactOrRangeKeyPattern.MatchString(key) {
			continue
		}
		if matchPortRegex(key, portStr) {
			return portsAttrs[key], true
		}
	}
	return PortAttribute{}, false
}

// ShouldAutoForward returns true if the port attribute allows auto-forwarding.
func (p PortAttribute) ShouldAutoForward() bool {
	return p.OnAutoForward != AutoForwardIgnore
}

// IsOpenBrowserAction reports whether the port should trigger a browser
// open once forwarded. Devsy has no in-app preview pane, so openPreview
// is treated the same as openBrowser.
func (p PortAttribute) IsOpenBrowserAction() bool {
	switch p.OnAutoForward {
	case AutoForwardOpenBrowser, AutoForwardOpenBrowserOnce, AutoForwardOpenPreview:
		return true
	default:
		return false
	}
}

func (p PortAttribute) IsOpenOnceAction() bool {
	return p.OnAutoForward == AutoForwardOpenBrowserOnce
}

// exactOrRangeKeyPattern matches portsAttributes keys that are an exact
// port number or a "lo-hi" range per the dev container spec's
// patternProperties grammar.
var exactOrRangeKeyPattern = regexp.MustCompile(`^\d+(-\d+)?$`)

func matchPortRange(key string, port int) bool {
	parts := strings.SplitN(key, "-", 2)
	if len(parts) != 2 {
		return false
	}
	lo, err := strconv.Atoi(parts[0])
	if err != nil {
		return false
	}
	hi, err := strconv.Atoi(parts[1])
	if err != nil {
		return false
	}
	return port >= lo && port <= hi
}

func matchPortRegex(key, portStr string) bool {
	re, err := regexp.Compile(key)
	if err != nil {
		return false
	}
	return re.MatchString(portStr)
}

type DevsyCustomizations struct {
	PrebuildRepository         types.StrArray         `json:"prebuildRepository,omitempty"`
	FeatureDownloadHTTPHeaders map[string]string      `json:"featureDownloadHTTPHeaders,omitempty"`
	SecretSources              []secrets.SourceConfig `json:"secretSources,omitempty"`
	Secrets                    []string               `json:"secrets,omitempty"`
}

func (d *DevsyCustomizations) ToProjectConfig() *secrets.ProjectConfig {
	if d == nil {
		return nil
	}
	if len(d.SecretSources) == 0 && len(d.Secrets) == 0 {
		return nil
	}
	return &secrets.ProjectConfig{
		SecretSources: append([]secrets.SourceConfig(nil), d.SecretSources...),
		Secrets:       append([]string(nil), d.Secrets...),
	}
}

type VSCodeCustomizations struct {
	Settings   map[string]any `json:"settings,omitempty"`
	Extensions []string       `json:"extensions,omitempty"`
	DevPort    int            `json:"devPort,omitempty"`
}

type JetBrainsCustomizations struct {
	Plugins []string `json:"plugins,omitempty"`
}

type Mount struct {
	Type     string   `json:"type,omitempty"`
	Source   string   `json:"source,omitempty"`
	Target   string   `json:"target,omitempty"`
	External bool     `json:"external,omitempty"`
	Other    []string `json:"other,omitempty"`
}

// String renders the mount as a docker/podman --mount argument. The external
// flag is intentionally omitted: it is a Docker Compose volume-level directive
// (handled separately in the compose path) and is not a valid --mount option,
// so emitting it here would produce an invalid argument.
func (m *Mount) String() string {
	components := []string{}
	if m.Type != "" {
		components = append(components, "type="+m.Type)
	}
	if m.Source != "" {
		components = append(components, "src="+m.Source)
	}
	if m.Target != "" {
		components = append(components, "dst="+m.Target)
	}
	components = append(components, m.Other...)
	return strings.Join(components, ",")
}

func (m *Mount) IsReadOnly() bool {
	return m.hasFlag("readonly", "ro")
}

func (m *Mount) BindPropagation() string {
	return m.lookupOption("bind-propagation", "propagation")
}

func (m *Mount) IsBindNonRecursive() bool {
	return m.hasFlag("bind-nonrecursive")
}

func (m *Mount) Consistency() string {
	return m.lookupOption("consistency")
}

func (m *Mount) VolumeNoCopy() bool {
	return m.hasFlag("volume-nocopy", "nocopy")
}

func (m *Mount) VolumeSubpath() string {
	return m.lookupOption("volume-subpath", "subpath")
}

func (m *Mount) TmpfsSize() string {
	return m.lookupOption("tmpfs-size")
}

func (m *Mount) TmpfsMode() string {
	return m.lookupOption("tmpfs-mode")
}

func GetContextPath(parsedConfig *DevContainerConfig) string {
	configDir := path.Dir(filepath.ToSlash(parsedConfig.Origin))

	// Resolve path relative to config directory
	resolvePath := func(p string) string {
		if filepath.IsAbs(p) {
			return p
		}
		return filepath.FromSlash(path.Join(configDir, p))
	}

	if context := parsedConfig.GetContext(); context != "" {
		return resolvePath(context)
	}

	if dockerfilePath := parsedConfig.GetDockerfile(); dockerfilePath != "" {
		if filepath.IsAbs(dockerfilePath) {
			return filepath.Dir(dockerfilePath)
		}
		return resolvePath(path.Dir(dockerfilePath))
	}

	return configDir
}

func ParseMount(str string) Mount {
	retMount := Mount{}
	splitted := strings.SplitSeq(str, ",")
	for split := range splitted {
		splitted2 := strings.Split(split, "=")
		if len(splitted2) < 2 {
			retMount.Other = append(retMount.Other, split)
			continue
		}
		applyMountField(&retMount, splitted2[0], splitted2, split)
	}

	return retMount
}

func applyMountField(retMount *Mount, key string, splitted2 []string, split string) {
	switch key {
	case "src", "source":
		retMount.Source = splitted2[1]
	case "workspaceMount":
		retMount.Source = splitted2[1]
	case "workspaceFolder":
		retMount.Target = splitted2[1]
	case "dst", "destination", "target":
		retMount.Target = splitted2[1]
	case "type":
		retMount.Type = splitted2[1]
	case "external":
		retMount.External, _ = strconv.ParseBool(splitted2[1])
	default:
		retMount.Other = append(retMount.Other, split)
	}
}

func (m *Mount) UnmarshalJSON(data []byte) error {
	var jsonObj any
	err := json.Unmarshal(data, &jsonObj)
	if err != nil {
		return err
	}
	switch obj := jsonObj.(type) {
	case string:
		*m = ParseMount(obj)
		return nil
	case map[string]any:
		return m.unmarshalMountObject(obj)
	}
	return types.ErrUnsupportedType
}

func (m *Mount) unmarshalMountObject(obj map[string]any) error {
	if sourceStr, ok := obj["source"].(string); ok {
		m.Source = sourceStr
	}
	if targetStr, ok := obj["target"].(string); ok {
		m.Target = targetStr
	}
	if typeStr, ok := obj["type"].(string); ok {
		m.Type = typeStr
	}
	if externalStr, ok := obj["external"].(bool); ok {
		m.External = externalStr
	}
	if otherInterface, ok := obj["other"].([]any); ok {
		otherStr := make([]string, len(otherInterface))
		for i := range otherInterface {
			str, ok := otherInterface[i].(string)
			if !ok {
				return types.ErrUnsupportedType
			}
			otherStr[i] = str
		}
		m.Other = otherStr
	}
	return nil
}

// hasFlag returns true if any name appears in m.Other as a bare token or
// with a truthy value. Multiple names cover Docker --mount keys
// ("volume-nocopy") and their compose synonyms ("nocopy").
func (m *Mount) hasFlag(names ...string) bool {
	if m == nil {
		return false
	}
	for _, opt := range m.Other {
		key, value, hasValue := strings.Cut(strings.TrimSpace(opt), "=")
		if !nameMatches(key, names) {
			continue
		}
		if !hasValue || isTruthyMountValue(value) {
			return true
		}
	}
	return false
}

func (m *Mount) lookupOption(names ...string) string {
	if m == nil {
		return ""
	}
	for _, opt := range m.Other {
		key, value, _ := strings.Cut(strings.TrimSpace(opt), "=")
		if nameMatches(key, names) {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func nameMatches(key string, names []string) bool {
	for _, name := range names {
		if strings.EqualFold(key, name) {
			return true
		}
	}
	return false
}

func isTruthyMountValue(value string) bool {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "true", "1", "yes", "on":
		return true
	}
	return false
}
