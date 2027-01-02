package desktopclient

import (
	"archive/tar"
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/workspaceaddress"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakeConn struct {
	commands *[]string
	out      string
	err      error
}

func (f fakeConn) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, errors.New("unused")
}
func (f fakeConn) Done() <-chan struct{} { return nil }
func (f fakeConn) Close() error          { return nil }
func (f fakeConn) Output(command string) ([]byte, error) {
	*f.commands = append(*f.commands, command)
	return []byte(f.out), f.err
}

func fakeClient(out string, err error) (client *Client, commands *[]string) {
	commands = &[]string{}
	client = &Client{
		Record: workspaceaddress.Record{Workspace: "app"},
		connect: func(
			context.Context, workspaceaddress.Record, workspaceaddress.Purpose,
		) (workspaceaddress.Conn, error) {
			return fakeConn{commands: commands, out: out, err: err}, nil
		},
	}
	return client, commands
}

func TestTypeQuotesTextForTheWorkspaceShell(t *testing.T) {
	client, commands := fakeClient("", nil)
	require.NoError(t, client.Type(t.Context(), "it's $(rm -rf /)"))
	assert.Equal(t, []string{
		`/usr/local/bin/devsy-desktop type 'it'"'"'s $(rm -rf /)' 2>&1`,
	}, *commands)
}

func TestActionsReportWhatTheDesktopSaid(t *testing.T) {
	client, _ := fakeClient("The desktop is not running.\n", errors.New("exit 1"))
	require.ErrorContains(t, client.Click(t.Context(), 1, 2, 1), "The desktop is not running.")

	client, _ = fakeClient("", errors.New("exit 127"))
	assert.ErrorContains(t, client.Key(t.Context(), "Return"), "up app --desktop --recreate")
}

func TestTaskScreenshotsKeepOnlyPNGFilesInsideTheFolder(t *testing.T) {
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	for _, name := range []string{"./one.png", "../../escape.png", "./notes.txt"} {
		require.NoError(t, writer.WriteHeader(&tar.Header{
			Name: name, Typeflag: tar.TypeReg, Size: 3, Mode: 0o600,
		}))
		_, err := writer.Write([]byte("png"))
		require.NoError(t, err)
	}
	require.NoError(t, writer.Close())

	folder := filepath.Join(t.TempDir(), "shots")
	saved, err := unpackScreenshots(&archive, folder)
	require.NoError(t, err)
	assert.Equal(t, []string{
		filepath.Join(folder, "one.png"), filepath.Join(folder, "escape.png"),
	}, saved)
	entries, err := os.ReadDir(folder)
	require.NoError(t, err)
	assert.Len(t, entries, 2)

	client, commands := fakeClient("", nil)
	_, err = client.TaskScreenshots(t.Context(), "../etc", folder)
	require.Error(t, err)
	assert.Empty(t, *commands)
}
