package workspace

import (
	"context"
	"io"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/netlimit"
	"github.com/devsy-org/devsy/internal/netlimit/vm"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeSandbox struct {
	calls []string
	input []string
}

func (f *fakeSandbox) SupportsConfine() bool { return true }

func (f *fakeSandbox) Confine(context.Context, string, string, uint32) error {
	f.calls = append(f.calls, "confine")
	return nil
}

func (f *fakeSandbox) Release(context.Context, string) error {
	f.calls = append(f.calls, "release")
	return nil
}

func (f *fakeSandbox) CommandDevContainer(_ context.Context, p *driver.CommandParams) error {
	data, err := io.ReadAll(p.Stdin)
	f.calls = append(f.calls, p.User+": "+p.Command)
	f.input = append(f.input, string(data))
	return err
}

func TestSandboxEnterAndLift(t *testing.T) {
	runtime := &fakeSandbox{}
	sandbox := &Sandbox{
		id:      "default-ab-12345",
		runtime: runtime,
		proxy:   vm.Host{Dir: t.TempDir(), Socket: filepath.Join(t.TempDir(), "p.sock")},
	}
	state := &netlimit.State{Sandbox: true, Keys: []netlimit.Key{{Provider: "openai"}}}

	require.NoError(t, sandbox.Enter(t.Context(), state))

	assert.Contains(t, runtime.input[0], "export HTTPS_PROXY='http://127.0.0.1:3128'")
	assert.Contains(t, runtime.input[0], "export OPENAI_BASE_URL='http://127.0.0.1:3128/openai/v1'")
	assert.Contains(t, runtime.calls[len(runtime.calls)-1], "vsock-forward --background")

	runtime.calls = nil
	require.NoError(t, sandbox.Lift(t.Context()))
	assert.Equal(t, "release", runtime.calls[0])
}
