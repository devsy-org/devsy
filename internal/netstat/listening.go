package netstat

import (
	"slices"
	"strings"
)

func ListeningPorts(table []byte) []int {
	var ports []int
	for line := range strings.Lines(string(table)) {
		entry, err := parseSockTabLine(line)
		if err == nil && eligibleListener(&entry) {
			ports = append(ports, int(entry.LocalAddr.Port))
		}
	}
	slices.Sort(ports)
	return slices.Compact(ports)
}
