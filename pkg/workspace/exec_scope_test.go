package workspace

import (
	"context"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
)

const scopeTeamLabel = "scope-team"

// labelMatchRuntime mimics `docker ps --filter label=...`: every requested
// label must be present on a container for it to match.
type labelMatchRuntime struct {
	fakeRuntime
	containers []*devcconfig.ContainerDetails
}

func (r *labelMatchRuntime) FindRunning(
	ctx context.Context,
	workspaceID string,
	idLabels []string,
) (*devcconfig.ContainerDetails, error) {
	return findRunningContainer(
		ctx, workspaceID, idLabels,
		func(_ context.Context, labels []string) (*devcconfig.ContainerDetails, error) {
			for _, c := range r.containers {
				if hasAllLabels(c, labels) {
					return c, nil
				}
			}
			return nil, nil
		},
	)
}

func hasAllLabels(c *devcconfig.ContainerDetails, labels []string) bool {
	for _, l := range labels {
		k, v, _ := strings.Cut(l, "=")
		if got, ok := c.Config.Labels[k]; !ok || got != v {
			return false
		}
	}
	return true
}

func runningContainer(id, workspaceID, team string) *devcconfig.ContainerDetails {
	c := &devcconfig.ContainerDetails{ID: id}
	c.State.Status = devcconfig.ContainerStatusRunning
	c.Config.Labels = map[string]string{
		config.DevcontainerIDLabel: workspaceID,
		scopeTeamLabel:             team,
	}
	return c
}

func scopeWorkspace(id string) *provider2.Workspace {
	return &provider2.Workspace{ID: id, UID: id}
}

func TestFindWorkspaceContainer_CallerLabelsCannotSelectOtherWorkspace(t *testing.T) {
	rt := &labelMatchRuntime{containers: []*devcconfig.ContainerDetails{
		runningContainer("ctr-a", "ws-a", "x"),
		runningContainer("ctr-b", "ws-b", "y"),
	}}

	tests := []struct {
		name   string
		labels []string
	}{
		{"other workspace id label", []string{config.DevcontainerIDLabel + "=ws-b"}},
		{"label only the other workspace container carries", []string{scopeTeamLabel + "=y"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := findWorkspaceContainer(
				context.Background(), rt, scopeWorkspace("ws-a"), tt.labels,
			)
			if err == nil {
				t.Fatalf("got container %q, want no match", got.ID)
			}
		})
	}
}

func TestFindWorkspaceContainer_CallerLabelsNarrowWithinWorkspace(t *testing.T) {
	rt := &labelMatchRuntime{containers: []*devcconfig.ContainerDetails{
		runningContainer("ctr-b", "ws-b", "x"),
		runningContainer("ctr-a", "ws-a", "x"),
	}}

	for _, labels := range [][]string{nil, {scopeTeamLabel + "=x"}} {
		got, err := findWorkspaceContainer(
			context.Background(), rt, scopeWorkspace("ws-a"), labels,
		)
		if err != nil {
			t.Fatalf("labels %v: %v", labels, err)
		}
		if got.ID != "ctr-a" {
			t.Fatalf("labels %v: got %q, want ctr-a", labels, got.ID)
		}
	}
}
