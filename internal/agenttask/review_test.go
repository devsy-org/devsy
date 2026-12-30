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

func TestTruncatedReviewCannotGuardDiscard(t *testing.T) {
	store := newRepo(t)
	reviewTask(t, store)
	path := filepath.Join(store.Dir, "large.txt")
	require.NoError(t, os.WriteFile(path, []byte(strings.Repeat("a", ReviewLimit+1)), 0o600))
	cut, err := store.Review(t.Context(), reviewName)
	require.NoError(t, err)
	require.Empty(t, cut.ID)
	require.Len(t, cut.Diff, ReviewLimit+1)
	_, err = store.DiscardReviewed(t.Context(), reviewName, cut.ID)
	require.ErrorContains(t, err, "a review ID is required")
	require.FileExists(t, path)
	assertNotDiscarded(t, store, "reviewed\n")
}

func TestReviewedDiscardRefusesLaterEditsAndSavesTheNewReview(t *testing.T) {
	store := newRepo(t)
	first := reviewTask(t, store)
	path := filepath.Join(store.Dir, "update.txt")
	require.NoError(t, os.WriteFile(path, []byte("new contents\n"), 0o600))

	_, err := store.DiscardReviewed(t.Context(), reviewName, first.ID)
	require.ErrorIs(t, err, errStaleReview)
	assertNotDiscarded(t, store, "new contents\n")

	current, err := store.Review(t.Context(), reviewName)
	require.NoError(t, err)
	require.Contains(t, current.Diff, "+new contents")
	discarded, err := store.DiscardReviewed(t.Context(), reviewName, current.ID)
	require.NoError(t, err)
	require.True(t, discarded.Discarded)
	require.NoFileExists(t, path)
	require.Equal(t, "?? draft.txt", git(t, store.Dir, "status", "--porcelain"))
	ref := DiscardedRef(reviewName)
	require.Equal(t, "new contents", git(t, store.Dir, "show", ref+":update.txt"))
	_, err = store.DiscardReviewed(t.Context(), reviewName, current.ID)
	require.ErrorIs(t, err, errStaleReview)
	require.Equal(t, "new contents", git(t, store.Dir, "show", ref+":update.txt"))
}

func TestDiscardPreservesChangesAfterSnapshotValidation(t *testing.T) {
	store := newRepo(t)
	review := reviewTask(t, store)
	snapshot, err := store.snapshotForKeep(t.Context(), reviewName)
	require.NoError(t, err)
	require.NoError(t, snapshot.checkReview(review.ID))
	path := filepath.Join(store.Dir, "update.txt")
	require.NoError(t, os.WriteFile(path, []byte("editor save\n"), 0o600))
	_, err = store.finishDiscard(t.Context(), snapshot)
	require.ErrorIs(t, err, errStaleReview)
	data, err := os.ReadFile(filepath.Join(store.Dir, "update.txt"))
	require.NoError(t, err)
	require.Equal(t, "editor save\n", string(data))
	state, err := store.Observe(reviewName)
	require.NoError(t, err)
	require.False(t, state.Discarded)
	require.Equal(t, "reviewed", git(t, store.Dir, "show", DiscardedRef(reviewName)+":update.txt"))
}

func TestDiscardDoesNotOverwriteAFileRecreatedAfterReview(t *testing.T) {
	store := newRepo(t)
	_, err := store.Start(t.Context(), Request{Name: reviewName, Command: "rm kept.txt"})
	require.NoError(t, err)
	require.Equal(t, StatusDone, finished(t, store, reviewName).Status)
	snapshot, err := store.snapshotForKeep(t.Context(), reviewName)
	require.NoError(t, err)
	path := filepath.Join(store.Dir, "kept.txt")
	require.NoError(t, os.WriteFile(path, []byte("new draft\n"), 0o600))
	_, err = store.finishDiscard(t.Context(), snapshot)
	require.ErrorIs(t, err, errStaleReview)
	data, err := os.ReadFile(filepath.Join(store.Dir, "kept.txt"))
	require.NoError(t, err)
	require.Equal(t, "new draft\n", string(data))
}

func TestReviewedDiscardRefusesANewTurnWithTheSameFiles(t *testing.T) {
	store := newRepo(t)
	first := reviewTask(t, store)
	_, err := store.Continue(t.Context(), Request{Name: reviewName, Answer: "repeat"})
	require.NoError(t, err)
	require.Equal(t, 2, finished(t, store, reviewName).Turn)
	current, err := store.Review(t.Context(), reviewName)
	require.NoError(t, err)
	require.Equal(t, first.Diff, current.Diff)

	_, err = store.DiscardReviewed(t.Context(), reviewName, first.ID)
	require.ErrorIs(t, err, errStaleReview)
	assertNotDiscarded(t, store, "reviewed\n")
}

func TestReviewedDiscardRequiresAReviewID(t *testing.T) {
	store := newRepo(t)
	reviewTask(t, store)
	for _, id := range []string{"", " \t"} {
		_, err := store.DiscardReviewed(t.Context(), reviewName, id)
		require.ErrorContains(t, err, "a review ID is required")
	}
	assertNotDiscarded(t, store, "reviewed\n")
}

func assertNotDiscarded(t *testing.T, store Store, contents string) {
	t.Helper()
	state, err := store.Observe(reviewName)
	require.NoError(t, err)
	require.False(t, state.Discarded)
	require.Empty(t, git(t, store.Dir, "for-each-ref", DiscardedRef(reviewName)))
	got, err := os.ReadFile(filepath.Join(store.Dir, "update.txt"))
	require.NoError(t, err)
	require.Equal(t, contents, string(got))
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

func TestKeepLeavesUncommittedWorkOffTheBranch(t *testing.T) {
	store := newRepo(t)
	kept := filepath.Join(store.Dir, "kept.txt")
	require.NoError(t, os.WriteFile(kept, []byte("my edit\n"), 0o600))
	reviewTask(t, store)

	_, err := store.Keep(t.Context(), reviewName, KeepOptions{Branch: reviewBranch})
	require.NoError(t, err)

	require.Equal(t, "update.txt",
		git(t, store.Dir, "diff", "--name-only", "main", reviewBranch))
	require.FileExists(t, filepath.Join(store.Dir, "draft.txt"))
}

func TestKeepRefusesABranchThatWouldCarryUncommittedWork(t *testing.T) {
	store := newRepo(t)
	_, err := store.Start(t.Context(), Request{Name: reviewName, Command: "echo more >> draft.txt"})
	require.NoError(t, err)
	require.Equal(t, StatusDone, finished(t, store, reviewName).Status)

	_, err = store.Keep(t.Context(), reviewName, KeepOptions{Branch: reviewBranch})
	require.ErrorIs(t, err, errBuildsOnUncommitted)
	require.Empty(t, git(t, store.Dir, "branch", "--list", reviewBranch))

	state, err := store.Keep(t.Context(), reviewName, KeepOptions{})
	require.NoError(t, err)
	require.True(t, state.Kept)
}
