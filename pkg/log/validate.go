package log

import (
	"fmt"
	"slices"
	"strings"
)

var formatNames = []string{FormatAuto, "text", "plain", "json", "logfmt"}

func ValidateFormat(format string) error {
	if format == "" || slices.Contains(formatNames, format) {
		return nil
	}
	return fmt.Errorf(
		"invalid log format %q, expected one of: %s",
		format,
		strings.Join(formatNames, ", "),
	)
}

func ValidateLevel(level string) error {
	if level == "" {
		return nil
	}
	if _, ok := LevelFromString(level); !ok {
		return fmt.Errorf(
			"invalid log level %q, expected one of: %s",
			level,
			strings.Join(ValidLevels(), ", "),
		)
	}
	return nil
}
