package up

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/trust"
	config2 "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testSource = "source"

func TestConfirmTrust(t *testing.T) {
	for answer, want := range map[string]bool{
		"y\n": true, "YES\n": true, "n\n": false, "\n": false, "": false,
	} {
		trusted, err := confirmTrust(context.Background(), strings.NewReader(answer),
			io.Discard, trustQuestion{source: testSource, settings: []string{"setting"}})
		require.NoError(t, err)
		assert.Equal(t, want, trusted, answer)
	}
}

func TestConfirmTrustStripsTerminalControlCharacters(t *testing.T) {
	out := &strings.Builder{}
	_, err := confirmTrust(context.Background(), strings.NewReader("n\n"), out,
		trustQuestion{source: testSource, settings: []string{"run \x1b[2J\rclear"}})
	require.NoError(t, err)

	assert.NotContains(t, out.String(), "\x1b")
	assert.NotContains(t, out.String(), "\r")
}

func TestHeadlessTrustErrorKeepsContextOptInAvailable(t *testing.T) {
	isolateDevsyHome(t)
	previous := canAskForTrust
	t.Cleanup(func() { canAskForTrust = previous })
	canAskForTrust = func() bool { return false }

	client := newRunClient(t)
	source := provider.WorkspaceSource{GitRepository: "https://github.com/acme/app"}
	client.workspace.Source = source
	settings := []string{"run a command before the container starts: touch marker"}
	err := (&UpCmd{}).askToTrust(t.Context(), client, &config2.Result{UntrustedSettings: settings})

	var failure *clierr.CLIError
	require.ErrorAs(t, err, &failure)
	assert.Equal(t, clierr.CodeWorkspaceUntrusted, failure.Code)
	assert.Equal(t, settings[0], failure.Context["settings"])
	assert.Contains(t, failure.Message, "devsy trust add")
	assert.Contains(t, failure.Message, "--trust")
	assert.Empty(t, trust.Mode("", trust.Always, source))
}

func TestOnlyARefusedNewWorkspaceIsRemoved(t *testing.T) {
	for _, test := range []struct {
		name             string
		created, refused bool
	}{
		{name: "refused new", created: true, refused: true},
		{name: "refused existing", refused: true},
		{name: "trusted new", created: true},
	} {
		client := &recordingDeleteClient{}
		cmd := &UpCmd{createdWorkspace: test.created, trustRefused: test.refused}

		require.NoError(t, cmd.removeRefused(context.Background(), client))

		assert.Equal(t, test.created && test.refused, client.deleted, test.name)
	}
}
