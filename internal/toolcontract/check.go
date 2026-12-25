package toolcontract

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const optionalSuffix = "?"

func (c Contract) CheckOutput(name string, value map[string]any) error {
	fields, ok := c.Outputs[name]
	if !ok {
		return fmt.Errorf("the contract has no output named %q", name)
	}
	var problems []error
	for _, path := range slices.Sorted(maps.Keys(fields)) {
		if err := checkField(value, path, fields[path]); err != nil {
			problems = append(problems, fmt.Errorf("%s.%s: %w", name, path, err))
		}
	}
	return errors.Join(problems...)
}

func checkField(value map[string]any, path, spec string) error {
	want, optional := strings.CutSuffix(spec, optionalSuffix)
	found, ok := lookup(value, strings.Split(path, "."))
	if !ok {
		if optional {
			return nil
		}
		return errors.New("missing")
	}
	if got := jsonType(found); got != want {
		return fmt.Errorf("is %s, want %s", got, want)
	}
	return nil
}

func lookup(value map[string]any, path []string) (any, bool) {
	found, ok := value[path[0]]
	if !ok || len(path) == 1 {
		return found, ok
	}
	nested, ok := found.(map[string]any)
	if !ok {
		return nil, false
	}
	return lookup(nested, path[1:])
}

func jsonType(value any) string {
	switch value.(type) {
	case string:
		return "string"
	case bool:
		return "bool"
	case float64:
		return "number"
	case map[string]any:
		return "object"
	case []any:
		return "array"
	default:
		return "null"
	}
}
