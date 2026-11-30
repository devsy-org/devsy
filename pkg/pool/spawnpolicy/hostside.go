package spawnpolicy

import (
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

const maxPorts = 32

var (
	capName      = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*$`)
	windowsDrive = regexp.MustCompile(`^[A-Za-z]:`)
)

// present reports whether a decoded value is set. A type it does not know counts as set.
func present(v any) bool {
	rv := reflect.ValueOf(v)
	switch rv.Kind() {
	case reflect.Invalid:
		return false
	case reflect.Pointer:
		return !rv.IsNil()
	case reflect.String, reflect.Slice, reflect.Map, reflect.Array:
		return rv.Len() > 0
	}
	return true
}

// hostSide refuses settings that run on the host or reach the daemon, the build network
// or an egress proxy setting.
func (c *collector) hostSide(s Settings) {
	if present(s.InitializeCommand) {
		c.add(ReasonInitializeCmd, "initializeCommand")
	}
	if present(s.DockerComposeFile) {
		c.add(ReasonCompose, "dockerComposeFile")
	}
	if s.Service != "" {
		c.add(ReasonCompose, "service")
	}
	if len(s.BuildOptions) > 0 {
		c.add(ReasonBuild, "build.options")
	}
	if len(s.BuildCacheFrom) > 0 {
		c.add(ReasonBuild, "build.cacheFrom")
	}
	c.buildPath(s.BuildContext, "build.context")
	c.buildPath(s.BuildDockerfile, "build.dockerfile")
	c.buildPath(s.LegacyContext, "context")
	c.buildPath(s.LegacyDockerfile, "dockerFile")
	c.env(s.ContainerEnv, "containerEnv")
	c.env(s.RemoteEnv, "remoteEnv")
	for i, name := range s.CapDrop {
		if !capName.MatchString(name) {
			c.add(ReasonCapDrop, indexed("capDrop", i))
		}
	}
	c.ports(s.AppPort, "appPort")
	c.ports(s.ForwardPorts, "forwardPorts")
}

// buildPath keeps the build inside the workspace: a context or Dockerfile outside it
// reads host files into the image.
func (c *collector) buildPath(p, field string) {
	p = strings.ReplaceAll(p, `\`, "/")
	if strings.HasPrefix(p, "/") || strings.Contains(p, "://") || windowsDrive.MatchString(p) ||
		slices.Contains(strings.Split(p, "/"), "..") {
		c.add(ReasonBuild, field)
	}
}

func (c *collector) env(env map[string]string, field string) {
	for key := range env {
		k := strings.ToUpper(strings.TrimSpace(key))
		if strings.HasPrefix(k, "DOCKER_") || strings.HasSuffix(k, "_PROXY") ||
			strings.ContainsAny(k, "=\x00") {
			c.add(ReasonEnv, field)
		}
	}
}

func (c *collector) ports(list []any, field string) {
	if len(list) > maxPorts {
		c.add(ReasonPublish, field)
	}
	for i, p := range list {
		if !validPort(p) {
			c.add(ReasonPublish, indexed(field, i))
		}
	}
}

func validPort(p any) bool {
	var n float64
	switch v := p.(type) {
	case int:
		n = float64(v)
	case int64:
		n = float64(v)
	case float64:
		n = v
	default:
		return false
	}
	return n >= 1 && n <= math.MaxUint16 && n == math.Trunc(n)
}
