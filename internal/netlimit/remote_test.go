package netlimit

import (
	"context"
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRemoteRunsQuotedDockerCommands(t *testing.T) {
	var ran string
	remote := Remote{Exec: func(
		_ context.Context, command string, _ io.Reader, stdout, _ io.Writer,
	) error {
		ran = command
		_, err := io.WriteString(stdout, "27.0.0\n")
		return err
	}}

	out, err := remote.Run(context.Background(), nil, "version", "--format", "it's $HOME")

	require.NoError(t, err)
	assert.Equal(t, "27.0.0\n", string(out))
	assert.Equal(t, `'docker' 'version' '--format' 'it'\''s $HOME'`, ran)
}

func TestRemoteBindSourcesAreReadOnThatMachine(t *testing.T) {
	remote := Remote{Exec: func(
		_ context.Context, command string, _ io.Reader, stdout, _ io.Writer,
	) error {
		resolved := "/srv/elsewhere"
		if command == `readlink -e -- '/srv/work'` {
			resolved = "/srv/work"
		}
		_, err := io.WriteString(stdout, resolved+"\n")
		return err
	}}
	writable := map[string]string{"/srv": "/srv"}

	require.NoError(t, checkBindSource(context.Background(), remote, "/srv/work", nil))
	require.ErrorContains(t,
		checkBindSource(context.Background(), remote, "/srv/work", writable), "inside writable")
	require.ErrorContains(t,
		checkBindSource(context.Background(), remote, "/srv/link", nil), "resolves elsewhere")
}
