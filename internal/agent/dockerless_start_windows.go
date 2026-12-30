package agent

import "errors"

// StartDockerlessImage is only available in Linux containers.
func StartDockerlessImage(_, _ string, _ []string) error {
	return errors.New("dockerless containers are not supported on Windows")
}
