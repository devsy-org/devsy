package restricted

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"
)

var hostVariablePattern = regexp.MustCompile(`(?i)\$\{(?:localenv|env):([^:}$]*)`)

var identityVariables = []string{"HOME", "USERPROFILE", "USER", "USERNAME"}

func HostVariables(values ...any) []string {
	var names []string
	for _, value := range values {
		data, err := json.Marshal(value)
		if err != nil {
			return []string{"variables from your computer's environment"}
		}
		for _, match := range hostVariablePattern.FindAllStringSubmatch(string(data), -1) {
			if !slices.Contains(identityVariables, strings.ToUpper(match[1])) {
				names = append(names, match[1])
			}
		}
	}
	slices.Sort(names)
	return slices.Compact(names)
}

func HostVariableSettings(values ...any) []string {
	names := HostVariables(values...)
	if len(names) == 0 {
		return nil
	}
	return []string{"read variables from your computer: " + strings.Join(names, ", ")}
}
