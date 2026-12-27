package workspace

import (
	"testing"

	"github.com/devsy-org/devsy/internal/workspacemove"
	"github.com/stretchr/testify/assert"
)

func TestComposeRewriteKeepsLookalikeFolders(t *testing.T) {
	move := &composeMove{Replace: []replacement{
		{Old: "/home/a/app", New: "/srv/app", Prefix: true},
		{Old: "v1:old", New: "v1:new"},
	}}

	got := move.rewrite(`/home/a/app/compose.yml,/home/a/app-old/x "/home/a/app" v1:old`)

	assert.Equal(t, `/srv/app/compose.yml,/home/a/app-old/x "/srv/app" v1:new`, got)
}

func TestComposeRelabelAndHashArgs(t *testing.T) {
	journal := &workspacemove.Journal{Containers: []workspacemove.ContainerPlan{
		{Labels: map[string]string{
			"dev.containers.id":     "w",
			composeConfigFiles:      "/a/c.yml,/o/.docker-compose/o.yml",
			composeWorkingDir:       "/a",
			"unrelated.path":        "/a",
			"devsy.compose.other":   "/a",
			"com.docker.compose.no": "/a",
		}},
	}}
	move := &composeMove{Project: "p", Replace: []replacement{
		{Old: "/o/.docker-compose", New: "/r/.docker-compose", Prefix: true},
		{Old: "/a", New: "/b", Prefix: true},
	}}

	move.relabel(journal)

	assert.Equal(t, map[string]string{
		composeConfigFiles: "/b/c.yml,/r/.docker-compose/o.yml",
		composeWorkingDir:  "/b",
	}, journal.Containers[0].Relabel)
	assert.Equal(t, []string{
		"--project-name", "p", "--project-directory", "/b",
		"-f", "/b/c.yml", "-f", "/r/.docker-compose/o.yml",
	}, hashArgs(move, journal))
}

func TestWithin(t *testing.T) {
	assert.True(t, within("/a/app", "/a/app/.devcontainer/c.yml"))
	assert.False(t, within("/a/app", "/a/app-old/c.yml"))
	assert.False(t, within("/a/app", "/a/c.yml"))
}
