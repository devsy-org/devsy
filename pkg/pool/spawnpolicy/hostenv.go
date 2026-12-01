package spawnpolicy

import (
	"encoding/json"
	"slices"
	"strings"
)

// Pool workspaces never read the host environment, so any reference to it is refused.
// The scan cannot see a reference that substitution already expanded, so the caller runs
// it on the raw config first.
const hostEnvPlaceholder = "${localEnv:unscannable}"

func hostEnvRef(v string) bool {
	v = strings.ToLower(v)
	return strings.Contains(v, "${localenv:") || strings.Contains(v, "${env:")
}

func (c *collector) hostEnvRefs(s Settings) {
	c.refsIn(s.RunArgs, "runArgs")
	c.refIn("build.context", s.BuildContext)
	c.refIn("build.dockerfile", s.BuildDockerfile)
	c.refIn("context", s.LegacyContext)
	c.refIn("dockerFile", s.LegacyDockerfile)
	c.refIn("workspaceMount", s.WorkspaceMount)
	for i, m := range s.Mounts {
		c.refIn(indexed("mounts", i), append([]string{m.Type, m.Source, m.Target}, m.Other...)...)
	}
	c.envRefs(s.ContainerEnv, "containerEnv")
	c.envRefs(s.RemoteEnv, "remoteEnv")
}

func (c *collector) refsIn(values []string, field string) {
	for i, v := range values {
		c.refIn(indexed(field, i), v)
	}
}

func (c *collector) refIn(field string, values ...string) {
	if slices.ContainsFunc(values, hostEnvRef) {
		c.add(ReasonHostEnvRef, field)
	}
}

// CheckRaw refuses a host environment reference in any string or key of a decoded JSON
// document. Substitution expands every string in the config, not only the ones Check reads,
// so run this on the raw document before extends and substitution, and on every extends
// parent. A value of any other Go type is scanned through a JSON round trip, and one that
// cannot be encoded is refused.
func CheckRaw(doc any) error {
	if reason := rawRef(doc, 128); reason != "" {
		return &Refusal{Reason: reason, Field: "config"}
	}
	return nil
}

func rawRef(v any, remaining int) Reason {
	if remaining == 0 {
		return ReasonConfigDepth
	}
	switch t := v.(type) {
	case nil, bool, float64, json.Number:
		return ""
	case string:
		if hostEnvRef(t) {
			return ReasonHostEnvRef
		}
	case []any:
		return rawListRef(t, remaining-1)
	case map[string]any:
		return rawMapRef(t, remaining-1)
	default:
		return rawRef(normalized(v), remaining-1)
	}
	return ""
}

func rawListRef(list []any, remaining int) Reason {
	for _, x := range list {
		if reason := rawRef(x, remaining); reason != "" {
			return reason
		}
	}
	return ""
}

func rawMapRef(m map[string]any, remaining int) Reason {
	for k, x := range m {
		if hostEnvRef(k) {
			return ReasonHostEnvRef
		}
		if reason := rawRef(x, remaining); reason != "" {
			return reason
		}
	}
	return ""
}

// normalized re-decodes a typed value into JSON types. A value that does not encode or
// decode comes back as a reference, so the scan fails closed.
func normalized(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return hostEnvPlaceholder
	}
	var out any
	if err := json.Unmarshal(b, &out); err != nil {
		return hostEnvPlaceholder
	}
	return out
}

func (c *collector) envRefs(env map[string]string, field string) {
	for k, v := range env {
		if hostEnvRef(k) || hostEnvRef(v) {
			c.add(ReasonHostEnvRef, field)
		}
	}
}
