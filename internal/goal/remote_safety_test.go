package goal

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRemoteTransportIgnoresExtraPushAndRewriteDestinations(t *testing.T) {
	f, task := newSourceFixture(t)
	task.Deliver = DeliverMerge
	base := f.main()
	fork := filepath.Join(f.root, "fork.git")
	f.git(f.root, "clone", "-q", "--bare", f.source, fork)
	waiting := f.run(task, nil)
	wantOutcome(t, waiting, OutcomeNeedsPerson)
	f.git(waiting.Repository, "config", "remote.devsy-goal-source.pushurl", fileAddress(fork))
	f.git(waiting.Repository, "config", "url."+fileAddress(fork)+".pushInsteadOf", task.Source)
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "url."+fileAddress(fork)+".insteadOf")
	t.Setenv("GIT_CONFIG_VALUE_0", task.Source)
	released := f.release(task, nil)
	wantOutcome(t, released, OutcomeDelivered)
	assert.Equal(t, waiting.Commit, f.main())
	assert.Equal(t, base, f.git(fork, "rev-parse", defaultBranch))
}

func TestCanceledPushKeepsJournalEvenWhenRemoteStillShowsOldTip(t *testing.T) {
	f, task := newSourceFixture(t)
	task.Deliver = DeliverMerge
	base := f.main()
	waiting := f.run(task, nil)
	wantOutcome(t, waiting, OutcomeNeedsPerson)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	record, err := Run(ctx, task, Options{
		StateDir: f.state, ReleaseApproved: true,
		beforeRelease: func() error { cancel(); return nil },
	})
	require.NoError(t, err)
	wantOutcome(t, record, OutcomeNeedsPerson)
	assert.Contains(t, record.Reason, "push outcome is uncertain")
	assert.Equal(t, base, f.main())
	require.FileExists(t, journalPath(f.state, task.ID))

	f.git(
		waiting.Repository,
		"push",
		"-q",
		task.Source,
		waiting.Commit+":"+headsPrefix+defaultBranch,
	)
	recovered := f.release(task, nil)
	wantOutcome(t, recovered, OutcomeNeedsPerson)
	assert.Contains(t, recovered.Reason, "base already points at the change")
}

type closeObserver struct {
	Target
	observe func()
}

func (o closeObserver) Close() {
	o.Target.Close()
	o.observe()
}

func TestReleaseKeepsJournalWhenFinalRecordCannotBeSaved(t *testing.T) {
	f, task := newSourceFixture(t)
	task.Deliver = DeliverMerge
	waiting := f.run(task, nil)
	wantOutcome(t, waiting, OutcomeNeedsPerson)
	path := filepath.Join(waiting.EvidenceDir, "report.html")
	_, err := Run(
		t.Context(),
		task,
		Options{StateDir: f.state, ReleaseApproved: true, Wrap: func(target Target) Target {
			return closeObserver{Target: target, observe: func() {
				require.Equal(t, waiting.Commit, f.main())
				require.NoError(t, os.Remove(path))
				require.NoError(t, os.Mkdir(path, 0o750))
			}}
		}},
	)
	require.ErrorContains(t, err, path)
	require.FileExists(t, journalPath(f.state, task.ID))
	saved, err := readRecord(waiting.EvidenceDir)
	require.NoError(t, err)
	assert.Equal(t, awaitingRelease, saved.Awaiting)
	require.NoError(t, os.Remove(path))
	record := f.release(task, nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	assert.Contains(t, record.Reason, "was stopped while it was releasing")
}

func TestRemoteRollbackIgnoresAdditionalPushDestination(t *testing.T) {
	f, task := newSourceFixture(t)
	addSourceSite(f)
	task.Deliver = DeliverMerge
	base := f.main()
	waiting := f.run(task, nil)
	wantOutcome(t, waiting, OutcomeNeedsPerson)
	fork := filepath.Join(f.root, "fork.git")
	f.git(f.root, "clone", "-q", "--bare", f.source, fork)
	f.git(waiting.Repository, "push", "-q", fork, waiting.Commit+":"+headsPrefix+defaultBranch)
	stale := httptest.NewServer(http.NotFoundHandler())
	defer stale.Close()
	record := f.release(task, func(target Target) Target {
		return promotionObserver{
			Target: &staleTarget{Target: target, stale: stale.URL},
			observe: func() {
				f.git(
					waiting.Repository,
					"config",
					"remote.devsy-goal-source.pushurl",
					fileAddress(fork),
				)
			},
		}
	})
	wantOutcome(t, record, OutcomeRejected)
	assert.Equal(t, base, f.main())
	assert.Equal(t, waiting.Commit, f.git(fork, "rev-parse", defaultBranch))
}

func addSourceSite(f *fixture) {
	f.t.Helper()
	f.change("add site", func(dir string) {
		f.write(filepath.Join(dir, "index.html"), "<h1>Ready</h1>\n")
		f.write(filepath.Join(dir, contractFile),
			`{"build":"mkdir -p out; cp index.html out/","output":"out","test":"test -f base.txt"}`)
	})
}
