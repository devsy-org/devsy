package connector

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

// idContainer answers the `id` probes of a container with a fixed user table.
func idContainer(t *testing.T, users map[string][2]string) *container {
	return newContainer(t, func(cmd string, ch ssh.Channel) {
		defer func() { _ = ch.Close() }()
		fields := strings.Fields(strings.NewReplacer("'", "").Replace(cmd))
		status := uint32(0)
		switch {
		case len(fields) == 4 && fields[0] == "id" && fields[2] == "--":
			ids, ok := users[fields[3]]
			if !ok {
				_, _ = io.WriteString(ch.Stderr(), "id: '"+fields[3]+"': no such user\n")
				status = 1

				break
			}
			value := ids[0]
			if fields[1] == "-g" {
				value = ids[1]
			}
			_, _ = io.WriteString(ch, value+"\n")
		default:
			status = 127
		}
		_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{status}))
	})
}

func TestProbeAccountResolvesNonRootUsers(t *testing.T) {
	c := idContainer(t, map[string][2]string{
		"developer": {"1000", "1001"},
		"root":      {"0", "0"},
		"gidroot":   {"1002", "0"},
	})
	client := c.intermediate()
	defer func() { _ = client.Close() }()
	ctx := context.Background()
	agent := provider.ProviderAgentConfig{}

	id, err := probeAccount(ctx, client, "developer", agent)
	require.NoError(t, err)
	require.Equal(t, "developer", id.User)
	require.Equal(t, 1000, id.UID)
	require.Equal(t, 1001, id.GID)

	_, err = probeAccount(ctx, client, testRoot, agent)
	require.ErrorIs(t, err, ErrUnsafeIdentity, "UID 0 is rejected at grant time")
	_, err = probeAccount(ctx, client, "gidroot", agent)
	require.ErrorIs(t, err, ErrUnsafeIdentity, "GID 0 is rejected too")
	_, err = probeAccount(ctx, client, "ghost", agent)
	require.ErrorContains(t, err, "does not exist", "a missing user is rejected")
}

func TestProbeAccountQuotesTheUserNameAsOneArgument(t *testing.T) {
	var seen string
	c := newContainer(t, func(cmd string, ch ssh.Channel) {
		seen = cmd
		_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{1}))
		_ = ch.Close()
	})
	client := c.intermediate()
	defer func() { _ = client.Close() }()

	_, err := probeAccount(
		context.Background(),
		client,
		"dev; touch /tmp/pwn",
		provider.ProviderAgentConfig{},
	)
	require.Error(t, err)
	require.Contains(t, seen, "'dev; touch /tmp/pwn'", "the name must stay one quoted argument")
}

func TestProbeMachineRechecksUIDUnderTheLock(t *testing.T) {
	// The record on disk was recreated with a new UID after the grant lookup.
	saveRecordWithHome(
		t,
		&provider.Workspace{ID: testWorkspaceID, UID: "uid-recreated", Context: testContext},
	)
	fm := &fakeMachine{ws: newWorkspace(), statuses: []client.Status{client.StatusStopped}}
	probed := false

	err := probeMachine(context.Background(), fm, probeTarget{
		cfg:          &config.Config{},
		contextName:  testContext,
		workspaceUID: testWorkspaceUID,
		probe: func(context.Context, *ssh.Client) error {
			probed = true

			return nil
		},
	})

	require.ErrorIs(t, err, ErrWorkspaceChanged)
	require.Equal(t, []string{evLock, evUnlock}, fm.events, "no start for a changed workspace")
	require.False(t, probed)
}
