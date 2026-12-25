package git

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/devsy-org/devsy/pkg/command"
	"gotest.tools/assert"
	"gotest.tools/assert/cmp"
)

// Shared literals used across Repo tests.
const (
	testRepoURL   = "git@host:org/repo.git"
	testGitHubURL = "https://github.com/org/repo.git"
	testGitLabURL = "git@gitlab.com:org/repo.git"
	testPRRef     = "pull/996/head"
	testPRLocal   = "PR996"
	testPRRefSpec = testPRRef + ":" + testPRLocal
	testMRLocal   = "MR7"
	testMRRefSpec = "merge-requests/7/head:" + testMRLocal
	testCommit    = "abc123"
	subFetch      = "fetch"
	subSwitch     = "switch"
	originRemote  = "origin"
	testTarget    = "/tmp/target"
)

// fakeRunner records the invocations it receives and returns canned output,
// letting git operations be tested without a real repository.
type fakeRunner struct {
	calls    []RunOptions
	stdout   []byte
	err      error
	errUntil int
}

func (f *fakeRunner) Run(_ context.Context, opts RunOptions) (RunResult, error) {
	f.calls = append(f.calls, opts)
	if len(f.calls) <= f.errUntil {
		return RunResult{}, &CommandError{
			Args:     opts.Args,
			ExitCode: 128,
			Stderr:   "fatal: couldn't find remote ref " + opts.Args[len(opts.Args)-1],
			Err:      errors.New("exit status 128"),
		}
	}
	return RunResult{Stdout: f.stdout}, f.err
}

func (f *fakeRunner) lastArgs() []string {
	if len(f.calls) == 0 {
		return nil
	}
	return f.calls[len(f.calls)-1].Args
}

func expectedCloneArgs(base ...string) []string {
	if !command.Exists(binGitLFS) {
		return append(append([]string{}, base...), lfsDisableFilterArgs...)
	}
	return append([]string{}, base...)
}

func TestRepoFetch(t *testing.T) {
	fake := &fakeRunner{}
	repo := At("/tmp/repo", WithRunner(fake))

	assert.NilError(t, repo.Fetch(context.Background(), testPRRefSpec))
	assert.DeepEqual(t, []string{subFetch, originRemote, testPRRefSpec}, fake.lastArgs())
	assert.Equal(t, "/tmp/repo", fake.calls[0].Dir)
}

func TestRepoReset(t *testing.T) {
	fake := &fakeRunner{}
	repo := At("/tmp/repo", WithRunner(fake))

	assert.NilError(t, repo.Reset(context.Background(), testCommit, ResetHard))
	assert.DeepEqual(t, []string{"reset", "--hard", testCommit}, fake.lastArgs())
}

func TestRepoCheckoutPR(t *testing.T) {
	fake := &fakeRunner{}
	repo := At("/tmp/repo", WithRunner(fake))

	err := repo.CheckoutPR(context.Background(), testGitHubURL, testPRRef)
	assert.NilError(t, err)
	assert.DeepEqual(t, []string{subFetch, originRemote, testPRRefSpec}, fake.calls[0].Args)
	assert.DeepEqual(t, []string{subSwitch, testPRLocal}, fake.calls[1].Args)
}

func TestRepoCheckoutPRGitLab(t *testing.T) {
	fake := &fakeRunner{}
	repo := At("/tmp/repo", WithRunner(fake))

	err := repo.CheckoutPR(context.Background(), testGitLabURL, "merge-requests/7/head")
	assert.NilError(t, err)
	assert.DeepEqual(t, []string{subFetch, originRemote, testMRRefSpec}, fake.calls[0].Args)
	assert.DeepEqual(t, []string{subSwitch, testMRLocal}, fake.calls[1].Args)
}

func TestRepoCheckoutPRGitLabFromGitHubStyleRef(t *testing.T) {
	fake := &fakeRunner{}
	repo := At("/tmp/repo", WithRunner(fake))

	err := repo.CheckoutPR(context.Background(), testGitLabURL, "pull/7/head")
	assert.NilError(t, err)
	assert.DeepEqual(t, []string{subFetch, originRemote, testMRRefSpec}, fake.calls[0].Args)
	assert.DeepEqual(t, []string{subSwitch, testMRLocal}, fake.calls[1].Args)
}

func TestRepoCheckoutPRFallback(t *testing.T) {
	fake := &fakeRunner{errUntil: 1}
	repo := At("/tmp/repo", WithRunner(fake))

	err := repo.CheckoutPR(
		context.Background(),
		"https://git.internal.example/org/repo.git",
		"pull/7/head",
	)
	assert.NilError(t, err)
	assert.DeepEqual(t, []string{subFetch, originRemote, "pull/7/head:PR7"}, fake.calls[0].Args)
	assert.DeepEqual(t, []string{subFetch, originRemote, testMRRefSpec}, fake.calls[1].Args)
	assert.DeepEqual(t, []string{subSwitch, testMRLocal}, fake.calls[2].Args)
}

func TestRepoCheckoutPRNonRefErrorNoFallback(t *testing.T) {
	authErr := &CommandError{
		Args:     []string{subFetch},
		ExitCode: 128,
		Stderr:   "fatal: Authentication failed for 'https://host/org/repo.git'",
		Err:      errors.New("exit status 128"),
	}
	fake := &fakeRunner{err: authErr}
	repo := At("/tmp/repo", WithRunner(fake))

	err := repo.CheckoutPR(context.Background(), testGitHubURL, testPRRef)
	assert.ErrorContains(t, err, "Authentication failed")
	assert.Equal(t, 1, len(fake.calls))
}

func TestRepoCheckoutPRTracksSourceBranch(t *testing.T) {
	// for-each-ref resolves the source branch by commit; a single match is
	// adopted as the local branch's upstream.
	fake := &fakeRunner{stdout: []byte("origin/feature-x\n")}
	repo := At("/tmp/repo", WithRunner(fake))

	err := repo.CheckoutPR(context.Background(), testGitLabURL, "merge-requests/7/head")
	assert.NilError(t, err)
	assert.DeepEqual(t, []string{subFetch, originRemote, testMRRefSpec}, fake.calls[0].Args)
	assert.DeepEqual(t, []string{subSwitch, testMRLocal}, fake.calls[1].Args)
	assert.DeepEqual(t, []string{
		"for-each-ref", "--points-at", testMRLocal,
		"--format=%(refname:short)", "refs/remotes/origin",
	}, fake.calls[2].Args)
	assert.DeepEqual(t, []string{
		"branch", "--set-upstream-to=origin/feature-x", testMRLocal,
	}, fake.calls[3].Args)
}

func TestRepoCheckoutPRAmbiguousSourceBranchLeftUntracked(t *testing.T) {
	// More than one origin branch points at the head (e.g. the default branch
	// too): the match is ambiguous, so no upstream is configured.
	fake := &fakeRunner{stdout: []byte("origin/HEAD\norigin/main\norigin/feature-x\n")}
	repo := At("/tmp/repo", WithRunner(fake))

	err := repo.CheckoutPR(context.Background(), testGitLabURL, "merge-requests/7/head")
	assert.NilError(t, err)
	assert.Equal(t, 3, len(fake.calls)) // fetch, switch, for-each-ref - no set-upstream
	assert.Equal(t, "for-each-ref", fake.calls[2].Args[0])
}

func TestRepoLsRemote(t *testing.T) {
	fake := &fakeRunner{}
	repo := At("", WithRunner(fake))

	assert.NilError(t, repo.LsRemote(context.Background(), testRepoURL))
	assert.DeepEqual(t, []string{"ls-remote", "--quiet", testRepoURL}, fake.lastArgs())
}

func TestRepoLsTree(t *testing.T) {
	fake := &fakeRunner{stdout: []byte("a/b.txt\n\n  c.txt \nd/e/f.go\n")}
	repo := At("/tmp/repo", WithRunner(fake))

	paths, err := repo.LsTree(context.Background(), "HEAD")
	assert.NilError(t, err)
	assert.DeepEqual(
		t,
		[]string{"ls-tree", "-r", "--full-name", "--name-only", "HEAD"},
		fake.lastArgs(),
	)
	// Blank lines dropped, surrounding whitespace trimmed.
	assert.DeepEqual(t, []string{"a/b.txt", "c.txt", "d/e/f.go"}, paths)
}

func TestRepoCloneArgsThroughRunner(t *testing.T) {
	fake := &fakeRunner{}
	repo := At(testTarget, WithRunner(fake))

	err := repo.Clone(context.Background(), testRepoURL,
		WithCloneStrategy(ShallowCloneStrategy),
		WithBranch(testBranch),
	)
	assert.NilError(t, err)
	assert.DeepEqual(t, expectedCloneArgs(
		subClone, "--depth=1", flagBranch, testBranch,
		testRepoURL, testTarget, flagProgress,
	), fake.lastArgs())
}

func TestRepoEnvThreadedToRunner(t *testing.T) {
	fake := &fakeRunner{}
	repo := At("/tmp/repo", WithRunner(fake), WithEnv([]string{"GIT_TERMINAL_PROMPT=0"}))

	assert.NilError(t, repo.Fetch(context.Background(), "main"))
	assert.Assert(t, cmp.Contains(fake.calls[0].Env, "GIT_TERMINAL_PROMPT=0"))
}

func TestRepoEnvOptionsCompose(t *testing.T) {
	fake := &fakeRunner{}
	// Both env-setting options must contribute; neither should overwrite the other.
	repo := At("/tmp/repo",
		WithRunner(fake),
		WithStrictHostKeyChecking(false),
		WithEnv([]string{"CUSTOM=1"}),
	)

	assert.NilError(t, repo.Fetch(context.Background(), "main"))
	env := fake.calls[0].Env
	assert.Assert(t, cmp.Contains(env, "GIT_TERMINAL_PROMPT=0")) // from strict-host-key option
	assert.Assert(t, cmp.Contains(env, "CUSTOM=1"))              // from WithEnv
}

func TestRepoCloneFromInfoBranch(t *testing.T) {
	fake := &fakeRunner{}
	repo := At(testTarget, WithRunner(fake))
	info := &GitInfo{Repository: testRepoURL, Branch: testBranch}

	assert.NilError(t, repo.CloneFromInfo(context.Background(), info, ""))
	// Branch becomes a clone flag; no separate checkout call.
	assert.DeepEqual(t, expectedCloneArgs(
		subClone, flagBranch, testBranch,
		testRepoURL, testTarget, flagProgress,
	), fake.calls[0].Args)
}

func TestRepoCloneFromInfoCommit(t *testing.T) {
	fake := &fakeRunner{}
	repo := At(testTarget, WithRunner(fake))
	info := &GitInfo{Repository: testRepoURL, Commit: testCommit}

	assert.NilError(t, repo.CloneFromInfo(context.Background(), info, ""))
	// clone, then hard reset to the commit.
	assert.Equal(t, subClone, fake.calls[0].Args[0])
	assert.DeepEqual(t, []string{"reset", "--hard", testCommit}, fake.calls[1].Args)
}

func TestRepoCloneFromInfoPR(t *testing.T) {
	fake := &fakeRunner{}
	repo := At(testTarget, WithRunner(fake))
	info := &GitInfo{Repository: testRepoURL, PR: testPRRef}

	assert.NilError(t, repo.CloneFromInfo(context.Background(), info, ""))
	assert.Equal(t, subClone, fake.calls[0].Args[0])
	assert.DeepEqual(t, []string{subFetch, originRemote, testPRRefSpec}, fake.calls[1].Args)
	assert.DeepEqual(t, []string{subSwitch, testPRLocal}, fake.calls[2].Args)
}

func TestRepoCloneFromInfoRecursiveSubmodulesAfterCheckout(t *testing.T) {
	for _, info := range []*GitInfo{
		{Repository: testRepoURL, Commit: testCommit},
		{Repository: testGitHubURL, PR: testPRRef},
	} {
		t.Run(info.Commit+info.PR, func(t *testing.T) {
			fake := &fakeRunner{}
			repo := At(testTarget, WithRunner(fake))
			assert.NilError(
				t,
				repo.CloneFromInfo(
					context.Background(),
					info,
					"",
					WithRecursiveSubmodules(),
					WithLFSMode(LFSSkip),
				),
			)
			assert.DeepEqual(
				t,
				expectedCloneArgs(subClone, info.Repository, testTarget, flagProgress),
				fake.calls[0].Args,
			)
			assert.DeepEqual(
				t,
				append(submoduleArgsForLFS(), "submodule", "update", "--init", "--recursive"),
				fake.lastArgs(),
			)
		})
	}
}

func TestRepoCloneFromInfoSubmoduleUpdateLFSEnv(t *testing.T) {
	hasSmudgeSkip := func(env []string) bool {
		return slices.Contains(env, "GIT_LFS_SKIP_SMUDGE=1")
	}
	for _, tc := range []struct {
		name string
		mode LFSMode
		skip bool
	}{
		{lfsModeSkip, LFSSkip, true},
		{"setup only", LFSSetupOnly, true},
		{"full", LFSFull, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := &fakeRunner{}
			repo := At(testTarget, WithRunner(fake), WithEnv([]string{"CUSTOM=1"}))
			info := &GitInfo{Repository: testRepoURL, Commit: testCommit}
			assert.NilError(t, repo.CloneFromInfo(
				context.Background(), info, "", WithRecursiveSubmodules(), WithLFSMode(tc.mode),
			))

			var update *RunOptions
			for i := range fake.calls {
				if slices.Contains(fake.calls[i].Args, "submodule") {
					update = &fake.calls[i]
				}
			}
			assert.Assert(t, update != nil, "no submodule update call")
			assert.Assert(t, cmp.Contains(update.Env, "CUSTOM=1"))
			// The env is only set when git-lfs is installed.
			assert.Equal(t, tc.skip && command.Exists(binGitLFS), hasSmudgeSkip(update.Env))
		})
	}
}

func TestRepoCloneFromInfoHelper(t *testing.T) {
	fake := &fakeRunner{}
	repo := At(testTarget, WithRunner(fake))
	info := &GitInfo{Repository: "https://host/org/repo.git"}

	assert.NilError(t, repo.CloneFromInfo(context.Background(), info, "store"))
	assert.DeepEqual(t, expectedCloneArgs(
		subClone, flagConfig, "credential.helper=store",
		"https://host/org/repo.git", testTarget, flagProgress,
	), fake.calls[0].Args)
}
