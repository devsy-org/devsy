package agentcontainer

import (
	"bytes"
	"os"
	"strconv"

	"github.com/devsy-org/devsy/internal/netstat"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
)

func listenerResolver(rules *config.PortRules) netstat.PortAttributeResolver {
	return func(port string, pid int) netstat.PortForwardAttribute {
		number, err := strconv.Atoi(port)
		if err != nil {
			return netstat.PortForwardAttribute{}
		}
		var pattern string
		attr, ok := rules.Number(number)
		if !ok {
			if pid > 0 && rules.HasPatterns() {
				pattern = listenerPattern(rules, pid)
			}
			attr = rules.FromPattern(pattern)
		}
		return netstat.PortForwardAttribute{
			ProcessPattern:   pattern,
			Label:            attr.Label,
			Protocol:         attr.Protocol,
			OnAutoForward:    attr.OnAutoForward,
			RequireLocalPort: attr.RequireLocalPort,
			ElevateIfNeeded:  attr.ElevateIfNeeded,
		}
	}
}

func listenerPattern(rules *config.PortRules, pid int) string {
	command, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/cmdline")
	if err != nil || len(command) == 0 {
		return ""
	}
	command = bytes.TrimSuffix(command, []byte{0})
	for i, b := range command {
		if b == 0 {
			command[i] = ' '
		}
	}
	return rules.MatchCommand(command)
}
