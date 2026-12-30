package goal

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func (f *fixture) release(task Task, wrap func(Target) Target) *Record {
	f.t.Helper()
	record, err := Run(
		f.t.Context(),
		task,
		Options{StateDir: f.state, ReleaseApproved: true, Wrap: wrap},
	)
	require.NoError(f.t, err)
	return record
}

func TestRemoteReleaseWaitsAndPushesOnlyTheCheckedBase(t *testing.T) {
	f, task := newSourceFixture(t)
	task.Deliver = DeliverMerge
	base := f.main()
	waiting := f.run(task, nil)
	wantOutcome(t, waiting, OutcomeNeedsPerson)
	assert.Equal(t, awaitingRelease, waiting.Awaiting)
	assert.Equal(t, base, f.main())
	assert.Empty(t, f.git(f.source, "branch", "--list", "goal/*"))

	released := f.release(task, nil)
	wantOutcome(t, released, OutcomeDelivered)
	assert.Equal(t, waiting.Commit, f.main())
	assert.Equal(t, waiting.Spent.AgentRuns, released.Spent.AgentRuns)
	assert.Empty(t, f.git(f.source, "branch", "--list", "goal/*"))
	assert.Equal(t, released.Commit, f.run(task, nil).Commit)
}

func TestRemoteReleaseRejectsABaseThatMovedBeforeApproval(t *testing.T) {
	f, task := newSourceFixture(t)
	task.Deliver = DeliverMerge
	wantOutcome(t, f.run(task, nil), OutcomeNeedsPerson)
	f.change(
		"someone else releases",
		func(dir string) { f.write(filepath.Join(dir, "other.txt"), "other\n") },
	)
	moved := f.main()
	record := f.release(task, nil)
	wantOutcome(t, record, OutcomeRejected)
	assert.Contains(t, record.Reason, "the base moved")
	assert.Equal(t, moved, f.main())
}

func TestRemoteReleaseUsesLeaseAfterTheLastFetch(t *testing.T) {
	f, task := newSourceFixture(t)
	task.Deliver = DeliverMerge
	wantOutcome(t, f.run(task, nil), OutcomeNeedsPerson)
	var moved string
	record, err := Run(
		t.Context(),
		task,
		Options{StateDir: f.state, ReleaseApproved: true, beforeRelease: func() error {
			f.change(
				"moves at push",
				func(dir string) { f.write(filepath.Join(dir, "other.txt"), "other\n") },
			)
			moved = f.main()
			return nil
		}},
	)
	require.NoError(t, err)
	wantOutcome(t, record, OutcomeRejected)
	assert.Contains(t, record.Reason, "the base moved")
	assert.Equal(t, moved, f.main())
	assert.NoFileExists(t, journalPath(f.state, task.ID))
}

type promotionObserver struct {
	Target
	observe func()
}

func (p promotionObserver) Promote(ctx context.Context, release string) (string, error) {
	p.observe()
	return p.Target.Promote(ctx, release)
}

func TestRemoteRollbackUsesLeaseAndAsksIfTheRemoteMoved(t *testing.T) {
	t.Run("restored", func(t *testing.T) { testRemoteRollback(t, false) })
	t.Run("moved", func(t *testing.T) { testRemoteRollback(t, true) })
}

func testRemoteRollback(t *testing.T, moves bool) {
	t.Helper()
	f, task := newSourceFixture(t)
	f.change("add site", func(dir string) {
		f.write(filepath.Join(dir, "index.html"), "<h1>Ready</h1>\n")
		f.write(
			filepath.Join(dir, contractFile),
			`{"build":"mkdir -p out; cp index.html out/","output":"out","test":"test -f base.txt"}`,
		)
	})
	base := f.main()
	task.Deliver = DeliverMerge
	waiting := f.run(task, nil)
	wantOutcome(t, waiting, OutcomeNeedsPerson)
	stale := httptest.NewServer(http.NotFoundHandler())
	defer stale.Close()
	var moved string
	record := f.release(task, func(target Target) Target {
		return promotionObserver{
			Target: &staleTarget{Target: target, stale: stale.URL},
			observe: func() {
				require.Equal(t, waiting.Commit, f.main())
				if moves {
					f.change(
						"concurrent push",
						func(dir string) { f.write(filepath.Join(dir, "new.txt"), "new\n") },
					)
					moved = f.main()
				}
			},
		}
	})
	require.NotNil(t, record.Deployment)
	assert.True(t, record.Deployment.RolledBack)
	assert.Empty(t, f.live())
	if moves {
		wantOutcome(t, record, OutcomeNeedsPerson)
		assert.Equal(t, moved, f.main())
		assert.FileExists(t, journalPath(f.state, task.ID))
		return
	}
	wantOutcome(t, record, OutcomeRejected)
	assert.Equal(t, base, f.main())
	assert.NoFileExists(t, journalPath(f.state, task.ID))
}

func TestInterruptedRemoteReleaseDoesNotResumeEvenWithAnAnswer(t *testing.T) {
	f, task := newSourceFixture(t)
	task.Deliver = DeliverMerge
	waiting := f.run(task, nil)
	wantOutcome(t, waiting, OutcomeNeedsPerson)
	interrupted := errors.New("release interrupted")
	_, err := Run(
		t.Context(),
		task,
		Options{StateDir: f.state, ReleaseApproved: true, beforeRelease: func() error {
			f.git(waiting.Repository, "push", "-q", task.Source, waiting.Commit+":refs/heads/main")
			return interrupted
		}},
	)
	require.ErrorIs(t, err, interrupted)
	stopped := f.release(task, nil)
	wantOutcome(t, stopped, OutcomeNeedsPerson)
	assert.Contains(t, stopped.Reason, "was stopped while it was releasing")
	assert.Contains(t, stopped.Reason, "base already points at the change")
	assert.Equal(t, waiting.Commit, f.main())
	assert.FileExists(t, journalPath(f.state, task.ID))
}
