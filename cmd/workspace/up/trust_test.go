package up

import (
	"context"
	"io"
	"strings"
	"testing"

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
