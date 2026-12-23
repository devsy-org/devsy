package docker

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestRedactLogLines(t *testing.T) {
	line := "/opt/devsy/devsy: /lib/libc.so.6: version `GLIBC_2.38' not found (required by /opt/devsy/devsy)"
	logs := strings.Repeat("Container started\n"+line+"\n", 6) +
		"Authorization: Bearer synthetic-header-value\ntoken is synthetic-env-value"

	got := redactLogLines([]string{"API_TOKEN=synthetic-env-value"}, logs)

	assert.Equal(t, 6, strings.Count(got, line))
	assert.NotContains(t, got, "synthetic-header-value")
	assert.NotContains(t, got, "synthetic-env-value")
}
