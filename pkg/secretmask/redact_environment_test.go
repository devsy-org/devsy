package secretmask

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEnvironmentRedactorIgnoresShortValues(t *testing.T) {
	r := NewEnvironmentRedactor([]string{
		"CI_AUTH=1", "API_TOKEN=ab", "DB_PASSWORD=abc", "APP_SECRET=wxyz",
	})

	assert.Equal(t, "exit 1: ab abc ***", r.Redact("exit 1: ab abc wxyz"))
	assert.Equal(t, "pin ***", NewRedactor([]string{"PIN=12"}).Redact("pin 12"))
}
