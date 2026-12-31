package config

import (
	"regexp"
	"strconv"
	"strings"
)

type PortRules struct {
	attrs    map[string]PortAttribute
	ranges   []string
	patterns []*regexp.Regexp
	fallback *PortAttribute
}

var servicePortKey = regexp.MustCompile(`^[a-zA-Z0-9_.-]+:\d+$`)

func NewPortRules(attrs map[string]PortAttribute, fallback *PortAttribute) *PortRules {
	rules := &PortRules{attrs: attrs, fallback: fallback}
	for _, key := range sortedPortAttrKeys(attrs) {
		if exactOrRangeKeyPattern.MatchString(key) {
			if strings.Contains(key, "-") {
				rules.ranges = append(rules.ranges, key)
			}
			continue
		}
		if servicePortKey.MatchString(key) {
			continue
		}
		if pattern, err := regexp.Compile(key); err == nil {
			rules.patterns = append(rules.patterns, pattern)
		}
	}
	return rules
}

func (r *PortRules) Number(port int) (PortAttribute, bool) {
	decimal := strconv.Itoa(port)
	if attr, ok := r.attrs[decimal]; ok {
		return attr, true
	}
	if attr, ok := findPortRangeMatch(r.ranges, r.attrs, port); ok {
		return attr, true
	}
	for _, pattern := range r.patterns {
		if pattern.MatchString(decimal) {
			return r.attrs[pattern.String()], true
		}
	}
	return PortAttribute{}, false
}

func (r *PortRules) HasPatterns() bool {
	return len(r.patterns) != 0
}

func (r *PortRules) MatchCommand(command []byte) string {
	for _, pattern := range r.patterns {
		if pattern.Match(command) {
			return pattern.String()
		}
	}
	return ""
}

func (r *PortRules) FromPattern(key string) PortAttribute {
	if key != "" {
		for _, pattern := range r.patterns {
			if pattern.String() == key {
				return r.attrs[key]
			}
		}
	}
	if r.fallback != nil {
		return *r.fallback
	}
	return PortAttribute{}
}
