package main

import (
	"bytes"
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	if os.Getenv("CLIBENCH_FAKE_DEVSY") == "1" {
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestRunReportsEveryScenario(t *testing.T) {
	t.Setenv("CLIBENCH_FAKE_DEVSY", "1")
	var out bytes.Buffer

	err := run(t.Context(), options{binary: os.Args[0], workspace: "ws", runs: 1}, &out)

	require.NoError(t, err)
	assert.Contains(t, out.String(), "workspace ssh ws --command true")
	assert.Contains(t, out.String(), "workspace stop ws (after up)")
}

func TestRunRejectsZeroRuns(t *testing.T) {
	require.Error(t, run(t.Context(), options{}, &bytes.Buffer{}))
}
