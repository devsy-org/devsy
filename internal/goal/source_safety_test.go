package goal

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devsy-org/devsy/cmd/trust"
	truststore "github.com/devsy-org/devsy/internal/trust"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRemoteSourceRefusesHostModeAndInitializeCommand(t *testing.T) {
	f, task := newSourceFixture(t)
	host := task
	host.Workspace = nil
	_, err := Run(t.Context(), host, Options{StateDir: f.state})
	require.ErrorContains(t, err, "require generated workspaces")

	f.change("add initialize", func(dir string) {
		folder := filepath.Join(dir, ".devcontainer")
		require.NoError(t, os.Mkdir(folder, 0o750))
		f.write(filepath.Join(folder, "devcontainer.json"),
			`{"image":"alpine","initializeCommand":"echo unexpected"}`)
	})
	_, err = Run(t.Context(), task, Options{StateDir: f.state})
	require.ErrorContains(t, err, "initializeCommand runs on the host")
}

func TestRemoteContractHostCommandsNeedExplicitTrust(t *testing.T) {
	t.Run("deploy", func(t *testing.T) { testHostCommands(t, true) })
	t.Run("live-check", func(t *testing.T) { testHostCommands(t, false) })
}

func testHostCommands(t *testing.T, deploy bool) {
	t.Helper()
	f, task := newSourceFixture(t)
	t.Setenv("DEVSY_HOME", filepath.Join(f.root, "devsy"))
	store, err := truststore.Open()
	require.NoError(t, err)
	require.NoError(t, store.Add(truststore.KeyFor(task.Source)))
	seen := filepath.Join(f.root, "host-command")
	contract := Contract{Build: "mkdir -p out; cp index.html out/", Output: "out"}
	if deploy {
		contract.Deploy = &DeployCommands{Preview: "touch " + quote(seen) + "; exit 9"}
	} else {
		contract.Checks = []Check{{Name: "guard", Run: "touch " + quote(seen)}}
	}
	f.change("configure host commands", func(dir string) {
		f.write(filepath.Join(dir, "index.html"), "<h1>Ready</h1>\n")
		body, err := json.Marshal(contract)
		require.NoError(t, err)
		f.write(filepath.Join(dir, contractFile), string(body))
	})
	_, err = Run(t.Context(), task, Options{StateDir: f.state})
	require.ErrorContains(t, err, "devsy trust add")
	assert.NoFileExists(t, seen)

	workspace := filepath.Join(f.root, "workspace")
	f.git(f.root, "clone", "-q", task.Source, workspace)
	cmd := trust.NewTrustCmd()
	cmd.SetArgs([]string{"add", task.Source})
	require.NoError(t, cmd.ExecuteContext(t.Context()))
	byWorkspace := task
	byWorkspace.Source = sourceWorkspaceID
	_, err = Run(t.Context(), byWorkspace, Options{
		StateDir:        f.state,
		SourceWorkspace: WorkspaceAccess{Context: "remote", Exec: localWorkspace(t, workspace)},
	})
	require.ErrorContains(t, err, "could not tell whether you trust it")
	assert.NoFileExists(t, seen)

	record, err := Run(t.Context(), task, Options{StateDir: f.state})
	if deploy {
		require.ErrorContains(t, err, "preview exited 9")
	} else {
		require.NoError(t, err)
		wantOutcome(t, record, OutcomeDelivered)
	}
	assert.FileExists(t, seen)
}

func TestCaptureAndVerificationIgnoreWritableGitMetadata(t *testing.T) {
	f, task := newSourceFixture(t)
	const dirtyGit = `printf '[invalid\n' > .git/config`
	task.Agent += "; " + dirtyGit
	f.change("check without using project Git metadata", func(dir string) {
		f.write(filepath.Join(dir, contractFile), `{"test":`+jsonString(t, dirtyGit)+`}`)
	})
	record := f.run(task, nil)
	wantOutcome(t, record, OutcomeDelivered)
	assert.Equal(t, "first base", f.git(record.Repository, "show", record.Commit+":result.txt"))

	f.change("checking edits a tracked file", func(dir string) {
		run := dirtyGit + "; if test -f result.*; then echo changed > base.txt; fi"
		f.write(filepath.Join(dir, contractFile), `{"test":`+jsonString(t, run)+`}`)
	})
	record = f.run(task, nil)
	wantOutcome(t, record, OutcomeRejected)
	assert.Contains(t, failedGates(record), "the checked files are still the delivered commit")
}

func jsonString(t *testing.T, value string) string {
	t.Helper()
	data, err := json.Marshal(value)
	require.NoError(t, err)
	return string(data)
}

func TestAutomaticBranchImportDoesNotRunRefHooks(t *testing.T) {
	f, task := newSourceFixture(t)
	clone := filepath.Join(f.root, "clone")
	f.git(f.root, "clone", "-q", f.source, clone)
	hooks := t.TempDir()
	deny, err := exec.LookPath("false")
	require.NoError(t, err)
	require.NoError(t, os.Symlink(deny, filepath.Join(hooks, "reference-transaction")))
	f.git(clone, "config", "core.hooksPath", hooks)
	t.Chdir(clone)
	record := f.run(task, nil)
	wantOutcome(t, record, OutcomeDelivered)
	assert.Equal(t, record.Commit, f.git(clone, "rev-parse", record.Branch))
}

func TestPreviewCopiesOnlyOutputInsideCheckout(t *testing.T) {
	f := &fixture{t: t}
	root := t.TempDir()
	checkout := filepath.Join(root, "checkout")
	outside := filepath.Join(root, "outside")
	out := filepath.Join(checkout, "out")
	require.NoError(t, os.MkdirAll(out, 0o750))
	require.NoError(t, os.MkdirAll(filepath.Join(outside, "nested"), 0o750))
	f.write(filepath.Join(outside, "nested", "index.html"), "outside\n")
	f.write(filepath.Join(out, "index.html"), "inside\n")
	require.NoError(t, os.Symlink("../outside", filepath.Join(checkout, "escape")))
	require.NoError(
		t,
		os.Symlink("../../outside/nested/index.html", filepath.Join(out, "escape.html")),
	)
	target, err := newLocalTarget(filepath.Join(root, "target"))
	require.NoError(t, err)
	defer target.Close()
	for _, folder := range []string{"../outside/nested", "escape/nested", filepath.Join(outside, "nested")} {
		_, err := target.Preview(t.Context(), "refused", buildOutput{checkout, folder})
		require.ErrorContains(t, err, "inside the checkout")
		assert.NoDirExists(t, target.releaseDir("refused"))
	}
	_, err = target.Preview(t.Context(), "confined", buildOutput{checkout, "out"})
	require.NoError(t, err)
	assert.Equal(t, "inside\n", f.read(filepath.Join(target.releaseDir("confined"), "index.html")))
	assert.NoFileExists(t, filepath.Join(target.releaseDir("confined"), "escape.html"))
}

func TestLongSchemelessCredentialIsNotTreatedAsAPath(t *testing.T) {
	f, task := newSourceFixture(t)
	secret := strings.Repeat("token", 300)
	task.Source = secret + "@example.invalid/project.git"
	task.Workspace = nil
	_, err := Run(t.Context(), task, Options{StateDir: f.state})
	require.ErrorContains(t, err, "require generated workspaces")
	assert.NotContains(t, err.Error(), secret)

	task.Source = "./" + secret + "/project.git"
	_, err = Run(t.Context(), task, Options{StateDir: f.state})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), secret)
}

func TestRemoteGoalDoesNotReplaceAnUnownedCacheBranch(t *testing.T) {
	f, task := newSourceFixture(t)
	repo, err := openRepository(t.Context(), f.state, f.source)
	require.NoError(t, err)
	branch := headsPrefix + "goal/" + task.ID
	base := f.main()
	f.git(repo, "fetch", "-q", f.source, defaultBranch+":"+branch)
	_, err = Run(t.Context(), task, Options{StateDir: f.state})
	require.ErrorContains(t, err, "already exists and was left as it is")
	assert.Equal(t, base, f.git(repo, "rev-parse", branch))

	f.git(repo, "update-ref", "-d", branch)
	first := f.run(task, nil)
	wantOutcome(t, first, OutcomeDelivered)
	f.git(repo, "update-ref", branch, base)
	_, err = Run(t.Context(), task, Options{StateDir: f.state, Fresh: true})
	require.ErrorContains(t, err, "already exists and was left as it is")
	assert.Equal(t, base, f.git(repo, "rev-parse", branch))
}

func TestSuccessfulRemoteWriterCannotDeliverOverCost(t *testing.T) {
	f, task := newSourceFixture(t)
	task.MaxCostUSD = 0.4
	task.Deliver = DeliverMerge
	task.Agent += `; echo '{"cost_usd":0.5}'`
	base := f.main()
	record := f.run(task, nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	assert.Contains(t, record.Reason, "the limit for this run is $0.40")
	assert.Contains(t, gateNames(record), "agent finished")
	assert.Empty(t, record.Branch)
	assert.Empty(t, record.Awaiting)
	assert.Equal(t, base, f.main())
}

type previewObserver struct {
	Target
	observe func()
}

func (o previewObserver) Preview(
	ctx context.Context,
	release string,
	output buildOutput,
) (string, error) {
	if !strings.HasSuffix(release, "-base") {
		o.observe()
	}
	return o.Target.Preview(ctx, release, output)
}

func TestSuccessfulChecksCannotDeliverAfterTimeLimit(t *testing.T) {
	f, task := newSourceFixture(t)
	addSourceSite(f)
	task.MaxMinutes = 1
	p, err := prepare(task, Options{StateDir: f.state})
	require.NoError(t, err)
	require.NoError(t, p.claimSource(t.Context()))
	record := &Record{StartedAt: time.Now(), BaseCommit: f.main()}
	l := &loop{
		task: p.task, origin: p.origin, dir: p.dir, work: filepath.Join(p.dir, "work"),
		stateDir: f.state, targetAt: p.opts.TargetDir, record: record, progress: io.Discard,
		workspaces: map[string]string{},
		wrap: func(target Target) Target {
			return previewObserver{Target: target, observe: func() {
				record.StartedAt = time.Now().Add(-time.Minute)
			}}
		},
	}
	require.NoError(t, settle(record, l.run(t.Context())))
	wantOutcome(t, record, OutcomeNeedsPerson)
	assert.Contains(t, record.Reason, "the run has taken 1 minutes")
	require.Len(t, record.AttemptLog, 1)
	assert.Empty(t, record.AttemptLog[0].Failed)
	assert.Empty(t, record.Branch)
	assert.Empty(t, f.git(p.task.Source, "branch", "--list", "goal/*"))
}

func TestDefaultStateKeepsLegacyHomeAndHonorsDevsyHome(t *testing.T) {
	t.Setenv("DEVSY_HOME", "")
	home, err := os.UserHomeDir()
	require.NoError(t, err)
	state, err := StateDir()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(home, ".devsy", "goals"), state)

	override := t.TempDir()
	t.Setenv("DEVSY_HOME", override)
	state, err = StateDir()
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(override, "goals"), state)
}

func gateNames(record *Record) []string {
	names := make([]string, 0, len(record.Gates))
	for _, gate := range record.Gates {
		names = append(names, gate.Name)
	}
	return names
}
