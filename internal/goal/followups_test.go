package goal

import (
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFailedReleaseRebuildCountsItsTime(t *testing.T) {
	f := newFixture(t)
	hosting := t.TempDir()
	broken := filepath.Join(t.TempDir(), "broken")
	server := httptest.NewServer(liveHandler(hosting))
	defer server.Close()
	f.change("deploy with commands", func(dir string) {
		deploy := `"deploy": {
    "preview": "if test -f ` + broken + `; then sleep 2; exit 9; fi; cp -r $DEVSY_RELEASE_DIR ` +
			hosting + `/$DEVSY_RELEASE && echo ` + server.URL + `/$DEVSY_RELEASE",
    "promote": "ln -sfn $DEVSY_RELEASE ` + hosting + `/live && echo ` + server.URL + `/live",
    "rollback": "true",
    "remove": "true"
  },
  "build"`
		f.replace(filepath.Join(dir, filepath.FromSlash(contractFile)), `"build"`, deploy)
	})
	task := f.task("slow-release", modeBroken)
	waiting := f.run(task, nil)
	require.Equal(t, awaitingRelease, waiting.Awaiting, waiting.Reason)
	spent := waiting.Spent.Seconds

	f.write(broken, "")
	task.Answer = AnswerRelease
	rejected := f.run(task, nil)
	wantOutcome(t, rejected, OutcomeRejected)
	assert.GreaterOrEqual(t, rejected.Spent.Seconds, spent+2)
}
