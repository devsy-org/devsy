package clierr

import "fmt"

// CommandExitError preserves a guest command's exit status at the CLI boundary.
type CommandExitError struct {
	Code  int
	Cause error
}

func (e *CommandExitError) Error() string {
	if e.Cause != nil {
		if e.Code == 0 {
			return fmt.Sprintf("workspace command output: %v", e.Cause)
		}
		return fmt.Sprintf("workspace command failed with exit code %d: %v", e.Code, e.Cause)
	}
	return fmt.Sprintf("workspace command failed with exit code %d", e.Code)
}

func (e *CommandExitError) Unwrap() error { return e.Cause }
