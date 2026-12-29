package agenttask

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	reviewName    = "inspect"
	reviewBranch  = "agent/inspect"
	reviewCommand = "echo reviewed > update.txt"
)

func reviewTask(t *testing.T, store Store) *Review {
	t.Helper()
	_, err := store.Start(t.Context(), Request{Name: reviewName, Command: reviewCommand})
	require.NoError(t, err)
	require.Equal(t, StatusDone, finished(t, store, reviewName).Status)
	review, err := store.Review(t.Context(), reviewName)
	require.NoError(t, err)
	require.NotEmpty(t, review.ID)
	require.Contains(t, review.Diff, "+reviewed")
	return review
}

func rejectOldReview(t *testing.T, store Store, id string) {
	t.Helper()
	_, err := store.Keep(t.Context(), reviewName, KeepOptions{ReviewID: id, Branch: reviewBranch})
	require.ErrorContains(t, err, "changed after review")
	require.Empty(t, git(t, store.Dir, "branch", "--list", reviewBranch))
	require.Empty(t, git(t, store.Dir, "for-each-ref", KeptRef(reviewName)))
	state, err := store.Observe(reviewName)
	require.NoError(t, err)
	require.False(t, state.Kept)
}

func TestReviewRefusesLaterFilesAndKeepsTheNewReview(t *testing.T) {
	store := newRepo(t)
	first := reviewTask(t, store)
	path := filepath.Join(store.Dir, "update.txt")
	require.NoError(t, os.WriteFile(path, []byte("new contents\n"), 0o600))
	rejectOldReview(t, store, first.ID)
	current, err := store.Review(t.Context(), reviewName)
	require.NoError(t, err)
	require.NotEmpty(t, current.ID)
	require.NotEqual(t, first.ID, current.ID)
	require.Contains(t, current.Diff, "+new contents")
	opts := KeepOptions{Branch: reviewBranch, ReviewID: current.ID}
	kept, err := store.Keep(t.Context(), reviewName, opts)
	require.NoError(t, err)
	require.Equal(t, "new contents", git(t, store.Dir, "show", reviewBranch+":update.txt"))
	again, err := store.Keep(t.Context(), reviewName, opts)
	require.NoError(t, err)
	require.Equal(t, kept.KeptCommit, again.KeptCommit)
}

func TestReviewRefusesAnotherTurnOrReplacementWithTheSameTree(t *testing.T) {
	store := newRepo(t)
	first := reviewTask(t, store)
	_, err := store.Continue(t.Context(), Request{Name: reviewName, Answer: "repeat"})
	require.NoError(t, err)
	require.Equal(t, 2, finished(t, store, reviewName).Turn)
	rejectOldReview(t, store, first.ID)
	_, err = store.Start(
		t.Context(),
		Request{Name: reviewName, Command: reviewCommand, Replace: true},
	)
	require.NoError(t, err)
	require.Equal(t, 1, finished(t, store, reviewName).Turn)
	rejectOldReview(t, store, first.ID)
}

func TestReviewDoesNotOfferATruncatedChangeForKeep(t *testing.T) {
	store := newRepo(t)
	reviewTask(t, store)
	path := filepath.Join(store.Dir, "large.txt")
	require.NoError(t, os.WriteFile(path, []byte(strings.Repeat("a", ReviewLimit+1)), 0o600))
	cut, err := store.Review(t.Context(), reviewName)
	require.NoError(t, err)
	require.Empty(t, cut.ID)
	require.Len(t, cut.Diff, ReviewLimit+1)
}

func TestReviewRequiresAnInactiveNamedTask(t *testing.T) {
	store := newRepo(t)
	_, err := store.Start(t.Context(), Request{Name: reviewName, Command: "sleep 60"})
	require.NoError(t, err)
	defer func() { _, _ = store.Stop(t.Context(), reviewName) }()
	_, err = store.Review(t.Context(), "")
	require.ErrorContains(t, err, "invalid task name")
	_, err = store.Review(t.Context(), reviewName)
	require.ErrorContains(t, err, "still running")
}
