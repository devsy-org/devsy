package toolcontract

import (
	"bufio"
	"context"
	"encoding/json"
	"os/exec"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/gomega"
)

type watched struct {
	Kind      string          `json:"kind"`
	ID        string          `json:"id"`
	Workspace json.RawMessage `json:"workspace"`
}

func (w watched) state(id string) string {
	var status map[string]any
	if w.Kind != "workspace" || json.Unmarshal(w.Workspace, &status) != nil || status["id"] != id {
		return ""
	}
	state, _ := status["state"].(string)
	return state
}

func (t *tool) watch(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	//nolint:gosec // the binary under test
	command := exec.CommandContext(ctx, t.binary, "workspace", "watch")
	stdout, err := command.StdoutPipe()
	framework.ExpectNoError(err)
	framework.ExpectNoError(command.Start())
	defer func() {
		cancel()
		_ = command.Wait()
	}()

	lines := make(chan watched, 100)
	go func() {
		defer close(lines)
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			var line watched
			if json.Unmarshal(scanner.Bytes(), &line) == nil {
				lines <- line
			}
		}
	}()
	expect := func(match func(watched) bool) {
		gomega.Eventually(ctx, lines).
			WithTimeout(framework.TimeoutShort()).
			Should(gomega.Receive(gomega.Satisfy(match)))
	}
	inState := func(state string) func(watched) bool {
		return func(line watched) bool { return line.state(t.workspace) == state }
	}

	expect(inState("Running"))
	expect(func(line watched) bool { return line.Kind == "synced" })
	t.succeed(ctx, "workspace", "stop", t.workspace)
	expect(inState("Stopped"))
	t.succeed(ctx, "workspace", "delete", t.workspace)
	expect(func(line watched) bool {
		return line.Kind == "workspaceRemoved" && line.ID == t.workspace
	})
}
