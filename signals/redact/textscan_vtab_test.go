package redact

import "testing"

func TestFlagValueDashThenVerticalTab(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		"-token -\v", "--token -\v", "--token -\vx", "--token -\f", "-token -\v-",
	} {
		compareScanToRegex(t, text)
	}
}
