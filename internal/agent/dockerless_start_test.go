//go:build !windows

package agent

import (
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const startImageConfigEnv = "DEVSY_TEST_START_IMAGE_CONFIG"

// TestStartDockerlessImage_Helper is the process that the test below replaces.
func TestStartDockerlessImage_Helper(t *testing.T) {
	imageConfig := os.Getenv(startImageConfigEnv)
	if imageConfig == "" {
		t.Skip("only runs as a subprocess")
	}
	current, err := user.Current()
	require.NoError(t, err)
	require.NoError(t, StartDockerlessImage(imageConfig, current.Uid, []string{
		"/bin/sh", "-c", `echo "[$FROM_IMAGE] [$FROM_BUILDER] [$HOME] $(pwd -P)"`,
	}))
}

func TestStartDockerlessImage(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	require.NoError(t, err)
	workingDir := filepath.Join(root, "srv", "app")
	imageConfig := filepath.Join(root, "image.json")
	require.NoError(t, os.WriteFile(imageConfig, []byte(
		`{"config":{"Env":["FROM_IMAGE=a b"],"WorkingDir":"`+workingDir+`"}}`), 0o600))
	current, err := user.Current()
	require.NoError(t, err)

	// #nosec G204 G702 -- runs this test binary
	cmd := exec.CommandContext(
		t.Context(),
		os.Args[0],
		"-test.run=^TestStartDockerlessImage_Helper$",
	)
	cmd.Env = append(os.Environ(), startImageConfigEnv+"="+imageConfig, "FROM_BUILDER=leaked")
	out, err := cmd.CombinedOutput()

	require.NoError(t, err, string(out))
	require.Equal(t, "[a b] [] ["+current.HomeDir+"] "+workingDir, strings.TrimSpace(string(out)))
}

func TestStartDockerlessImage_Errors(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "image.json")
	require.ErrorContains(t, StartDockerlessImage(missing, "", nil), "no command")
	require.ErrorContains(t, StartDockerlessImage(missing, "", []string{"sh"}), "read image config")

	_, err := lookupContainerUser("devsy-no-such-user")
	require.ErrorContains(t, err, "devsy-no-such-user")
}

func TestLookupContainerUser(t *testing.T) {
	current, err := user.Current()
	require.NoError(t, err)
	uid, err := strconv.Atoi(current.Uid)
	require.NoError(t, err)

	for _, tt := range []struct {
		name string
		want containerAccount
	}{
		{"7654321", containerAccount{uid: 7654321, home: "/"}},
		{"7654321:8765432", containerAccount{uid: 7654321, gid: 8765432, home: "/"}},
		{current.Uid + ":8765432", containerAccount{uid: uid, gid: 8765432, home: current.HomeDir}},
		{
			current.Username + ":8765432",
			containerAccount{uid: uid, gid: 8765432, home: current.HomeDir},
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := lookupContainerUser(tt.name)
			require.NoError(t, err)
			require.Equal(t, tt.want, *got)
		})
	}

	own, err := lookupContainerUser(current.Username)
	require.NoError(t, err)
	require.Equal(t, current.Gid, strconv.Itoa(own.gid))
	require.NotEmpty(t, own.groups)

	_, err = lookupContainerUser(current.Uid + ":devsy-no-such-group")
	require.ErrorContains(t, err, "devsy-no-such-group")
}

func TestContainerAccountEnviron_HasOneHome(t *testing.T) {
	account := &containerAccount{home: "/home/dev"}
	require.Equal(t, []string{"HOME=/home/dev", "A=1"}, account.environ([]string{"A=1"}))
	require.Equal(t, []string{"HOME=/srv"}, account.environ([]string{"HOME=/srv"}))
}

func TestStartUser(t *testing.T) {
	require.Equal(t, "app", startUser("", "app"))
	require.Equal(t, "app:extra", startUser("app", "app:extra"))
	require.Equal(t, "app", startUser("app", "root"))
	require.Equal(t, "app", startUser("app", "app2:extra"))
}
