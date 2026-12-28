package workspacemove

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFinishKeepsOriginalWhenTargetContainerIsMissingOrReplaced(t *testing.T) {
	for _, tc := range []struct {
		name    string
		running bool
	}{
		{name: "stopped copy was pruned"},
		{name: "healthy replacement has the same name", running: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			removed := false
			j := &Journal{
				ID:    "move-project",
				State: StateMoved,
				path:  filepath.Join(t.TempDir(), "move.json"),
				Containers: []ContainerPlan{
					{ID: "source-id", Name: "project", WasRunning: tc.running},
				},
				Source: Host{
					Name:   "source",
					Remote: true,
					Exec: func(_ context.Context, command string, pipes Pipes) error {
						if strings.HasPrefix(command, "docker rm ") {
							removed = true
						}
						_, err := io.WriteString(pipes.Stdout, "false\n")
						return err
					},
				},
				Target: Host{
					Name:   "target",
					Remote: true,
					Exec: func(_ context.Context, command string, pipes Pipes) error {
						if !tc.running {
							return errors.New("no such container: project")
						}
						if strings.Contains(command, LabelMoveID) {
							return nil
						}
						_, err := io.WriteString(pipes.Stdout, "true none 0\n")
						return err
					},
				},
			}

			err := (&Engine{Journal: j}).Finish(t.Context())

			assert.False(t, removed, "the only copy must stay on the source host")
			assert.Equal(t, StateMoved, j.State)
			require.Error(t, err)
		})
	}
}
