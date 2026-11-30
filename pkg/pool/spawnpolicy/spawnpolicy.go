// Package spawnpolicy refuses devcontainer settings that would let a pool
// workspace bypass egress enforcement or reach the host. Check takes the
// config after image and feature metadata is merged, and the devcontainer's
// own runArgs only, never the arguments the pool adds itself.
package spawnpolicy

import (
	"fmt"
	"slices"
	"strings"
)

// Reason is a stable code for one refusal rule.
type Reason string

const (
	ReasonPrivileged      Reason = "privileged"
	ReasonCapAdd          Reason = "cap_add"
	ReasonDockerSocket    Reason = "docker_socket"
	ReasonDockerInDocker  Reason = "docker_in_docker"
	ReasonNetwork         Reason = "network"
	ReasonDNS             Reason = "dns"
	ReasonPID             Reason = "pid"
	ReasonIPC             Reason = "ipc"
	ReasonUserNS          Reason = "userns"
	ReasonDevice          Reason = "device"
	ReasonSecurityOpt     Reason = "security_opt"
	ReasonMount           Reason = "mount"
	ReasonSystemPath      Reason = "system_path"
	ReasonPublish         Reason = "publish"
	ReasonRunArg          Reason = "run_arg"
	ReasonInitializeCmd   Reason = "initialize_command"
	ReasonCompose         Reason = "compose"
	ReasonBuild           Reason = "build"
	ReasonEnv             Reason = "env"
	ReasonCapDrop         Reason = "cap_drop"
	ReasonResourceLimit   Reason = "resource_limit"
	ReasonHostEnvRef      Reason = "host_env_reference"
	ReasonConfig          Reason = "config"
	ReasonConfigDepth     Reason = "config_depth"
	ReasonDuplicateKey    Reason = "duplicate_key"
	ReasonWorkspaceFolder Reason = "workspace_folder"
)

// Refusal names the first refused rule and the field that broke it, with a
// list index where one applies. It never carries a setting value, because
// runArgs can hold secrets.
type Refusal struct {
	Reason Reason
	Field  string
}

func (r *Refusal) Error() string {
	return fmt.Sprintf("spawn policy refuses %s in %s", r.Reason, r.Field)
}

type Mount struct {
	Type   string
	Source string
	Target string
	Other  []string
}

// HostPaths identifies the pool user and the machine the bind sources live on. A
// non-nil Settings.HostPaths replaces the process values in full: an empty RuntimeDir means
// no XDG runtime directory, and an empty OS follows the process OS.
type HostPaths struct {
	OS         string
	Home       string
	RuntimeDir string
	TmpDir     string
}

// Settings holds the parsed devcontainer fields the policy reads.
type Settings struct {
	RunArgs        []string
	CapAdd         []string
	SecurityOpt    []string
	Privileged     bool
	Mounts         []Mount
	WorkspaceMount string
	Features       []string // feature IDs
	// InitializeCommand and DockerComposeFile take any decoded form; a non-empty value is refused.
	InitializeCommand any
	DockerComposeFile any
	Service           string
	BuildOptions      []string
	BuildCacheFrom    []string
	BuildContext      string
	BuildDockerfile   string
	// LegacyContext and LegacyDockerfile are the top-level context and dockerFile, which
	// the build reads in place of build.context and build.dockerfile.
	LegacyContext    string
	LegacyDockerfile string
	ContainerEnv     map[string]string
	RemoteEnv        map[string]string
	CapDrop          []string
	// AppPort and ForwardPorts hold decoded JSON entries. Only whole numbers pass, so a
	// "host:port" string must reach here as a string, not be converted to a number.
	AppPort      []any
	ForwardPorts []any
	// ResolvePath, when set, catches symlinks to the daemon socket. Pass filepath.EvalSymlinks.
	ResolvePath func(string) (string, error)
	// HostPaths describes the machine the bind sources live on: its OS and the pool
	// user's home, XDG runtime directory and temp directory. Nil reads the process.
	HostPaths *HostPaths
}

// Check returns a *Refusal for the first forbidden setting, or nil.
func Check(s Settings) error {
	c := collector{resolve: s.ResolvePath, host: s.HostPaths}
	c.fields(s)
	c.hostSide(s)
	c.mounts(s)
	for i, id := range s.Features {
		if dockerInDocker(id) {
			c.add(ReasonDockerInDocker, indexed("features", i))
		}
	}
	c.runArgs(s.RunArgs)
	c.hostEnvRefs(s)
	if len(c.found) == 0 {
		return nil
	}
	return &c.found[0]
}

type collector struct {
	found   []Refusal
	resolve func(string) (string, error)
	host    *HostPaths
}

func (c *collector) add(reason Reason, field string) {
	c.found = append(c.found, Refusal{Reason: reason, Field: field})
}

func (c *collector) fields(s Settings) {
	if s.Privileged {
		c.add(ReasonPrivileged, "privileged")
	}
	for i := range s.CapAdd {
		c.add(ReasonCapAdd, indexed("capAdd", i))
	}
	for i, opt := range s.SecurityOpt {
		c.securityOpt(opt, indexed("securityOpt", i))
	}
}

// securityOpt accepts only no-new-privileges, the one option that tightens.
func (c *collector) securityOpt(opt, field string) {
	allowed := []string{"no-new-privileges", "no-new-privileges=true", "no-new-privileges:true"}
	if !slices.Contains(allowed, strings.ToLower(strings.TrimSpace(opt))) {
		c.add(ReasonSecurityOpt, field)
	}
}

// dockerInDocker matches any path segment, so a registry path, a local directory and a
// tag or digest suffix all name the same feature.
func dockerInDocker(id string) bool {
	markers := []string{"in-docker", "outside-of-docker", "from-docker", "dind"}
	for seg := range strings.SplitSeq(strings.ReplaceAll(strings.ToLower(id), `\`, "/"), "/") {
		seg, _, _ = strings.Cut(seg, "@")
		seg, _, _ = strings.Cut(seg, ":")
		if slices.ContainsFunc(markers, func(m string) bool { return strings.Contains(seg, m) }) {
			return true
		}
	}
	return false
}

func indexed(name string, i int) string {
	return fmt.Sprintf("%s[%d]", name, i)
}
