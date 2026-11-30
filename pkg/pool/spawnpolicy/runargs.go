package spawnpolicy

import (
	"slices"
	"strings"
)

const (
	flagVolume      = "volume"
	flagMount       = "mount"
	flagSecurityOpt = "security-opt"
)

type kind int

const (
	kindDeny kind = iota
	kindBool
	kindValue
	kindChecked
)

// flag is one runArgs element. exact is false when it needed trimming or case
// folding, which Docker would not accept, so it is never on the allow list.
type flag struct {
	name     string
	value    string
	hasValue bool
	exact    bool
}

func parseFlag(tok string) flag {
	t := strings.TrimSpace(tok)
	switch {
	case strings.HasPrefix(t, "--"):
		raw, val, has := strings.Cut(t[2:], "=")
		name := strings.ToLower(raw)
		if fields := strings.Fields(name); len(fields) > 0 {
			name = fields[0]
		}
		return flag{name: name, value: val, hasValue: has, exact: tok == t && name == raw}
	case strings.HasPrefix(t, "-") && len(t) > 1:
		name, val := parseShort(t)
		return flag{name: name, value: val, hasValue: val != "", exact: tok == t}
	}
	return flag{}
}

// parseShort reads one short flag like pflag: the rest of the element is its
// value, after an optional "=". Bundled letters such as -it are not accepted.
func parseShort(t string) (name, value string) {
	if t[1] == 'P' {
		return "publish-all", ""
	}
	rest := t[2:]
	if len(rest) > 1 && rest[0] == '=' {
		rest = rest[1:]
	}
	return shortNames[t[1]], rest
}

var shortNames = map[byte]string{
	'v': flagVolume, 'p': "publish", 'm': "memory", 'u': "user", 'w': "workdir",
}

// kind is the explicit allow list. Anything not named here is refused.
func (f flag) kind() kind {
	if !f.exact {
		return kindDeny
	}
	switch f.name {
	case "init", "read-only":
		return kindBool
	case flagVolume, flagMount, flagSecurityOpt:
		return kindChecked
	case "shm-size", "memory", "memory-swap", "memory-reservation", "cpus", "cpu-shares",
		"cpuset-cpus", "pids-limit", "ulimit", "user", "workdir", "hostname",
		"stop-timeout", "stop-signal", "platform":
		return kindValue
	}
	return kindDeny
}

func (f flag) reason() Reason {
	byReason := map[Reason][]string{
		ReasonNetwork:     {"network", "net", "link"},
		ReasonPrivileged:  {"privileged"},
		ReasonCapAdd:      {"cap-add", "cap-drop"},
		ReasonDNS:         {"dns", "dns-search", "dns-option", "dns-opt", "add-host"},
		ReasonPID:         {"pid"},
		ReasonIPC:         {"ipc"},
		ReasonUserNS:      {"userns"},
		ReasonDevice:      {"device", "device-cgroup-rule", "gpus"},
		ReasonPublish:     {"publish", "publish-all"},
		ReasonSecurityOpt: {flagSecurityOpt},
		ReasonMount:       {flagVolume, flagMount, "volumes-from"},
	}
	for reason, names := range byReason {
		if slices.Contains(names, f.name) {
			return reason
		}
	}
	return ReasonRunArg
}

// fill takes the next element as the value when none is attached. Only flags
// on the allow list call it, so an unknown flag never hides its neighbour. An
// element that looks like a flag is never taken, whatever Docker would do.
func (f *flag) fill(args []string, i *int) {
	if f.hasValue || *i+1 >= len(args) {
		return
	}
	next := strings.TrimSpace(args[*i+1])
	if strings.HasPrefix(next, "-") && (len(next) < 2 || next[1] < '0' || next[1] > '9') {
		return
	}
	*i++
	f.value, f.hasValue = args[*i], true
}

func (c *collector) runArgs(args []string) {
	for i := 0; i < len(args); i++ {
		f := parseFlag(args[i])
		field := indexed("runArgs", i)
		switch f.kind() {
		case kindBool:
		case kindValue:
			if f.fill(args, &i); !f.hasValue {
				c.add(ReasonRunArg, field)
			}
		case kindChecked:
			f.fill(args, &i)
			c.checked(f, field)
		default:
			c.add(f.reason(), field)
		}
	}
}

func (c *collector) checked(f flag, field string) {
	switch {
	case !f.hasValue:
		c.add(f.reason(), field)
	case f.name == flagSecurityOpt:
		c.securityOpt(f.value, field)
	case f.name == flagVolume:
		c.volume(f.value, field)
	default:
		c.mountSpec(f.value, field)
	}
}

func (c *collector) volume(value, field string) {
	parts := strings.SplitN(value, ":", 4)
	switch len(parts) {
	case 1:
		return
	case 2, 3:
		c.hostPath(parts[0], field)
		if len(parts) == 3 && !allowedVolumeOptions(parts[2]) {
			c.add(ReasonMount, field)
		}
	default:
		c.add(ReasonMount, field)
	}
}

func allowedVolumeOptions(options string) bool {
	for option := range strings.SplitSeq(options, ",") {
		switch option {
		case "ro",
			"rw",
			"z",
			"Z",
			"private",
			"rprivate",
			"consistent",
			"cached",
			"delegated",
			"nocopy":
		default:
			return false
		}
	}
	return true
}
