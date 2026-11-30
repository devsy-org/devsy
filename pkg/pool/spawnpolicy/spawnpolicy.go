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
	ReasonPrivileged     Reason = "privileged"
	ReasonCapAdd         Reason = "cap_add"
	ReasonDockerSocket   Reason = "docker_socket"
	ReasonDockerInDocker Reason = "docker_in_docker"
	ReasonNetwork        Reason = "network"
	ReasonDNS            Reason = "dns"
	ReasonPID            Reason = "pid"
	ReasonIPC            Reason = "ipc"
	ReasonUserNS         Reason = "userns"
	ReasonDevice         Reason = "device"
	ReasonSecurityOpt    Reason = "security_opt"
	ReasonMount          Reason = "mount"
	ReasonPublish        Reason = "publish"
	ReasonRunArg         Reason = "run_arg"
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

// Settings holds the parsed devcontainer fields the policy reads.
type Settings struct {
	RunArgs        []string
	CapAdd         []string
	SecurityOpt    []string
	Privileged     bool
	Mounts         []Mount
	WorkspaceMount string
	Features       []string // feature IDs
	// ResolvePath, when set, catches symlinks to the daemon socket. Pass filepath.EvalSymlinks.
	ResolvePath func(string) (string, error)
}

// Check returns a *Refusal for the first forbidden setting, or nil.
func Check(s Settings) error {
	c := collector{resolve: s.ResolvePath}
	c.fields(s)
	c.mounts(s)
	for i, id := range s.Features {
		if dockerInDocker(id) {
			c.add(ReasonDockerInDocker, indexed("features", i))
		}
	}
	c.runArgs(s.RunArgs)
	if len(c.found) == 0 {
		return nil
	}
	return &c.found[0]
}

type collector struct {
	found   []Refusal
	resolve func(string) (string, error)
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

func dockerInDocker(id string) bool {
	id = strings.ToLower(id)
	markers := []string{"docker-in-docker", "outside-of-docker", "from-docker", "dind"}
	return slices.ContainsFunc(markers, func(m string) bool { return strings.Contains(id, m) })
}

func indexed(name string, i int) string {
	return fmt.Sprintf("%s[%d]", name, i)
}
