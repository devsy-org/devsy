package cmd

import (
	"fmt"
	"regexp"

	"github.com/spf13/cobra"
)

var (
	unknownLongFlag  = regexp.MustCompile(`^unknown flag: --([^\s=]+)`)
	unknownShortFlag = regexp.MustCompile(`^unknown shorthand flag: '(.)' in -`)
)

// retiredFlags maps each removed flag to what replaces it. The flags stay
// unregistered so they fail; this only makes the failure say what to use.
var retiredFlags = map[string]string{
	"debug":      "--log-level debug",
	"verbose":    "--log-level info, debug or trace",
	"v":          "--log-level info, debug or trace",
	"quiet":      "--log-level error",
	"q":          "--log-level error",
	"log-output": "--log-format",
}

const retiredVersionsJSONPath = "devsy provider versions"

// retiredFlagError keeps removed flags failing, with the replacement named.
func retiredFlagError(cmd *cobra.Command, err error) error {
	if err == nil {
		return nil
	}
	msg := err.Error()
	name := ""
	if m := unknownLongFlag.FindStringSubmatch(msg); m != nil {
		name = m[1]
	} else if m := unknownShortFlag.FindStringSubmatch(msg); m != nil {
		name = m[1]
	}
	if name == "json" && cmd.CommandPath() == retiredVersionsJSONPath {
		return fmt.Errorf("%w (removed, use --result-format json)", err)
	}
	if replacement, ok := retiredFlags[name]; ok {
		return fmt.Errorf("%w (removed, use %s)", err, replacement)
	}
	return err
}
