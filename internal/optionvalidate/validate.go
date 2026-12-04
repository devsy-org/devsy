package optionvalidate

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
)

// PatternRule configures regex validation for an option value.
type PatternRule struct {
	Pattern string
	Message string
}

// ValidatePattern validates value against rule.Pattern when non-empty.
func ValidatePattern(optionName, value string, rule PatternRule) error {
	if rule.Pattern == "" {
		return nil
	}

	matcher, err := regexp.Compile(rule.Pattern)
	if err != nil {
		return err
	}

	if matcher.MatchString(value) {
		return nil
	}

	if rule.Message != "" {
		return errors.New(rule.Message)
	}

	return fmt.Errorf(
		"invalid value %q for option %q, has to match the following regEx: %s",
		value,
		optionName,
		rule.Pattern,
	)
}

// ValidateEnum validates that value is in allowed when allowed is non-empty.
func ValidateEnum(optionName, value string, allowed []string) error {
	if len(allowed) == 0 || slices.Contains(allowed, value) {
		return nil
	}

	return fmt.Errorf(
		"invalid value %q for option %q, has to match one of the following values: %v",
		value,
		optionName,
		allowed,
	)
}
