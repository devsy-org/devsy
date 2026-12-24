package setup

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/pkg/agent/tunnel"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/secretmask"
	"github.com/devsy-org/devsy/pkg/subprocess"
	"github.com/devsy-org/devsy/pkg/types"
	"github.com/devsy-org/devsy/pkg/workspacelogs"
)

// LifecyclePhase identifies a devcontainer lifecycle command.
type LifecyclePhase string

const (
	PhaseInitializeCommand LifecyclePhase = "initializeCommand"
	PhaseOnCreate          LifecyclePhase = "onCreateCommand"
	PhaseUpdateContent     LifecyclePhase = "updateContentCommand"
	PhasePostCreate        LifecyclePhase = "postCreateCommand"
	PhasePostStart         LifecyclePhase = "postStartCommand"
	PhasePostAttach        LifecyclePhase = "postAttachCommand"
)

// DefaultWaitFor is the spec-defined default for the waitFor property.
const DefaultWaitFor = PhaseUpdateContent

// phaseOrder defines the canonical lifecycle ordering per the devcontainer spec.
var phaseOrder = []LifecyclePhase{
	PhaseOnCreate,
	PhaseUpdateContent,
	PhasePostCreate,
	PhasePostStart,
	PhasePostAttach,
}

// validWaitForPhase returns true when phase is an allowed waitFor value.
// initializeCommand is a valid waitFor value (host-side phase) even though
// it is not in phaseOrder (which lists only container-side phases).
func validWaitForPhase(phase LifecyclePhase) bool {
	return phase == PhaseInitializeCommand || slices.Contains(phaseOrder, phase)
}

// phaseHasCommands reports whether any phaseHook for the given phase
// carries actual work (either a runFunc or non-empty commands list).
func phaseHasCommands(all []phaseHook, phase LifecyclePhase) bool {
	for _, ph := range all {
		if ph.phase != phase {
			continue
		}
		if ph.runFunc != nil || len(ph.params.commands) > 0 {
			return true
		}
	}
	return false
}

// resolveWaitFor normalises the raw waitFor string from the config, falling
// back to the spec default for empty or invalid values. A valid floor raises
// the effective phase but never lowers it, so a later waitFor the user
// configured is always honoured.
func resolveWaitFor(raw string, floor LifecyclePhase) LifecyclePhase {
	waitFor := DefaultWaitFor
	if p := LifecyclePhase(raw); validWaitForPhase(p) {
		waitFor = p
	}
	if validWaitForPhase(floor) && phaseIndex(floor) > phaseIndex(waitFor) {
		return floor
	}
	return waitFor
}

// promoteDotfilesWaitFor ensures that when dotfiles are configured, the
// effective waitFor phase is at least PhaseDotfiles. This guarantees dotfiles
// are installed synchronously before "devsy up" returns, matching the behavior
// of the official devcontainer CLI (devcontainers/cli) where dotfiles always
// complete before the command exits.
func promoteDotfilesWaitFor(waitFor LifecyclePhase, dotfiles DotfilesConfig) LifecyclePhase {
	if dotfiles.Repository == "" {
		return waitFor
	}
	// initializeCommand is a host-side phase that precedes all container
	// lifecycle phases. The user explicitly wants everything deferred, so
	// dotfiles promotion must not override that.
	if waitFor == PhaseInitializeCommand {
		return waitFor
	}
	// PhaseDotfiles sits between PostCreate and PostStart in the hook list.
	// If waitFor is already at or past that position, no promotion needed.
	if phaseIndex(waitFor) >= phaseIndex(PhaseDotfiles) {
		return waitFor
	}
	return PhaseDotfiles
}

// phaseIndex returns the position of a phase in the canonical lifecycle order.
// PhaseDotfiles is treated as sitting between PostCreate and PostStart.
// Unknown phases return -1.
func phaseIndex(p LifecyclePhase) int {
	// Canonical phases plus the synthetic dotfiles phase.
	order := []LifecyclePhase{
		PhaseOnCreate,
		PhaseUpdateContent,
		PhasePostCreate,
		PhaseDotfiles,
		PhasePostStart,
		PhasePostAttach,
	}
	return slices.Index(order, p)
}

// hookRunParams groups the arguments for running a single lifecycle phase.
type hookRunParams struct {
	ctx      context.Context
	commands []types.LifecycleHook
	env      lifecycleEnv
	redactor *secretmask.Redactor
	name     string
	content  string
	// hook is the lifecycle property name recorded for retained history.
	hook string
	// index is the merged-config position of the command being run.
	index int
	// plan shares invocation IDs between planning and execution.
	plan     *hookPlan
	terminal tunnel.TerminalSession
}

// lifecycleEnv holds the resolved environment for running lifecycle hooks.
type lifecycleEnv struct {
	remoteUser      string
	workspaceFolder string
	remoteEnv       map[string]string
}

// mergeSecretsEnv injects secretsEnv into the hook env (config keys win) and
// builds the log redactor. secretsMount values are added to the redactor only:
// mount secrets are files, never injected into the env, but must still be masked.
func mergeSecretsEnv(
	env map[string]string,
	secretsEnv, secretsMount []string,
) *secretmask.Redactor {
	redactor := secretmask.NewRedactor(slices.Concat(secretsEnv, secretsMount))
	for _, entry := range secretsEnv {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if _, exists := env[key]; !exists {
			env[key] = value
		}
	}
	return redactor
}

// MountSecretsForRedaction reads SecretsMountDir into "name=value" entries so a
// re-exec'd hook process (which lacks the mount values in its env) can still
// mask them in logs. Best-effort: unreadable entries are skipped.
func MountSecretsForRedaction() []string {
	dirEntries, err := os.ReadDir(config.SecretsMountDir)
	if err != nil {
		return nil
	}
	var entries []string
	for _, e := range dirEntries {
		if e.IsDir() {
			continue
		}
		value, err := os.ReadFile(
			filepath.Join(config.SecretsMountDir, e.Name()),
		) // #nosec G304 -- fixed secrets dir.
		if err != nil {
			continue
		}
		entries = append(entries, e.Name()+"="+string(value))
	}

	return entries
}

func resolveLifecycleEnv(
	ctx context.Context,
	setupInfo *config.Result,
) lifecycleEnv {
	mergedConfig := setupInfo.MergedConfig
	remoteUser := config.GetRemoteUser(setupInfo)
	probedEnv, err := config.ProbeUserEnv(ctx, mergedConfig.UserEnvProbe, remoteUser)
	if err != nil {
		log.Errorf(
			"failed to probe environment, this might lead to an incomplete setup of your workspace: error=%v",
			err,
		)
	}

	env := mergeRemoteEnv(mergedConfig.RemoteEnv, probedEnv, remoteUser)

	// Resolve declared secrets from the host environment.
	for name := range mergedConfig.Secrets {
		if val := os.Getenv(name); val != "" {
			env[name] = val
		}
	}

	return lifecycleEnv{
		remoteUser:      remoteUser,
		workspaceFolder: setupInfo.SubstitutionContext.ContainerWorkspaceFolder,
		remoteEnv:       env,
	}
}

// preAttachPhaseParams returns the hookRunParams for each pre-attach
// lifecycle phase in spec order.
func preAttachPhaseParams(
	ctx context.Context,
	setupInfo *config.Result,
	env lifecycleEnv,
	prebuild bool,
) []phaseHook {
	cd := setupInfo.ContainerDetails
	mc := setupInfo.MergedConfig

	updateContentMarker := cd.Created
	if prebuild {
		updateContentMarker = ""
	}

	return []phaseHook{
		{
			phase: PhaseOnCreate,
			params: hookRunParams{
				ctx:      ctx,
				commands: mc.OnCreateCommands,
				env:      env,
				name:     "onCreateCommands",
				hook:     string(PhaseOnCreate),
				content:  cd.Created,
			},
		},
		{
			phase: PhaseUpdateContent,
			params: hookRunParams{
				ctx:      ctx,
				commands: mc.UpdateContentCommands,
				env:      env,
				name:     "updateContentCommands",
				hook:     string(PhaseUpdateContent),
				content:  updateContentMarker,
			},
		},
		{
			phase: PhasePostCreate,
			params: hookRunParams{
				ctx:      ctx,
				commands: mc.PostCreateCommands,
				env:      env,
				name:     "postCreateCommands",
				hook:     string(PhasePostCreate),
				content:  cd.Created,
			},
		},
		{
			phase: PhasePostStart,
			params: hookRunParams{
				ctx:      ctx,
				commands: mc.PostStartCommands,
				env:      env,
				name:     "postStartCommands",
				hook:     string(PhasePostStart),
				content:  cd.State.StartedAt,
			},
		},
	}
}

// phaseHook pairs a lifecycle phase with the parameters needed to run it.
// When runFunc is set it is called instead of runHook (used for dotfiles).
type phaseHook struct {
	phase   LifecyclePhase
	params  hookRunParams
	runFunc func() error
}

// SkipPhases controls which lifecycle phases should be skipped.
type SkipPhases struct {
	PostCreate bool
	PostStart  bool
	PostAttach bool
}

// PreAttachOptions configures a RunPreAttachHooks invocation. WaitFor is a
// floor: it raises the effective waitFor phase but never lowers the value
// configured in the devcontainer. Empty means use the configured value.
type PreAttachOptions struct {
	Prebuild     bool
	Dotfiles     DotfilesConfig
	SecretsEnv   []string
	SecretsMount []string
	Skip         SkipPhases
	WaitFor      LifecyclePhase
	Terminal     tunnel.TerminalSession
}

// RunPreAttachHooks runs lifecycle hooks up to and including the waitFor phase
// synchronously and returns a slice of deferred phases that should run in the
// background. Dotfiles are installed between postCreateCommand and
// postStartCommand per the devcontainer spec.
//
// When Prebuild is true, only onCreateCommand and updateContentCommand are
// executed and waitFor is ignored.
func RunPreAttachHooks(
	ctx context.Context,
	setupInfo *config.Result,
	opts PreAttachOptions,
) (DeferredHooks, error) {
	if opts.Terminal != nil {
		if err := ValidateInteractivePostStart(
			setupInfo.MergedConfig.PostStartCommands,
		); err != nil {
			return DeferredHooks{}, err
		}
	}
	env := resolveLifecycleEnv(ctx, setupInfo)
	redactor := mergeSecretsEnv(env.remoteEnv, opts.SecretsEnv, opts.SecretsMount)
	all := preAttachPhaseParams(ctx, setupInfo, env, opts.Prebuild)
	for i := range all {
		all[i].params.redactor = redactor
		if all[i].phase == PhasePostStart {
			all[i].params.terminal = opts.Terminal
		}
	}

	// Insert the dotfiles phase between postCreate and postStart.
	created := setupInfo.ContainerDetails.Created
	all = insertDotfilesPhase(ctx, all, opts.Dotfiles, created)

	recordExcludedPhases(ctx, all, opts)

	// Remove skipped phases.
	all = filterSkippedPhases(all, opts.Skip)
	planPhases(ctx, all, opts.Prebuild)

	if opts.Prebuild {
		return DeferredHooks{}, runPrebuildHooks(all)
	}

	floor := opts.WaitFor
	if opts.Terminal != nil {
		floor = resolveWaitFor(string(floor), PhasePostStart)
	}
	waitFor := resolveWaitFor(setupInfo.MergedConfig.WaitFor, floor)
	waitFor = promoteDotfilesWaitFor(waitFor, opts.Dotfiles)

	if !phaseHasCommands(all, waitFor) {
		log.Debugf(
			"waitFor phase %q has no commands configured; the split point is a no-op",
			waitFor,
		)
	}

	deferred, err := runWithWaitFor(all, waitFor)
	return DeferredHooks{hooks: deferred}, err
}

func filterSkippedPhases(all []phaseHook, skip SkipPhases) []phaseHook {
	skipped := map[LifecyclePhase]bool{
		PhasePostCreate: skip.PostCreate,
		PhasePostStart:  skip.PostStart,
		PhasePostAttach: skip.PostAttach,
	}

	filtered := make([]phaseHook, 0, len(all))
	for _, ph := range all {
		if skipped[ph.phase] {
			log.Debugf("skipping %s (--skip flag set)", ph.phase)
			continue
		}
		filtered = append(filtered, ph)
	}
	return filtered
}

// insertDotfilesPhase splices a dotfiles phaseHook after postCreateCommand
// when a dotfiles repository is configured.
func insertDotfilesPhase(
	ctx context.Context,
	all []phaseHook,
	dotfiles DotfilesConfig,
	created string,
) []phaseHook {
	if dotfiles.Repository == "" {
		return all
	}

	idx := -1
	for i, ph := range all {
		if ph.phase == PhasePostCreate {
			idx = i + 1
			break
		}
	}
	if idx == -1 {
		idx = len(all)
	}

	cfg := dotfiles
	dotfilesHook := phaseHook{
		phase: PhaseDotfiles,
		params: hookRunParams{
			name:    "dotfilesInstall",
			content: created,
		},
		runFunc: func() error {
			release, claimed, err := claimMarker(ctx, "dotfilesInstall", created)
			if err != nil || !claimed {
				return err
			}
			defer release()
			return finishMarker("dotfilesInstall", created, RunDotfiles(ctx, cfg))
		},
	}

	return slices.Insert(all, idx, dotfilesHook)
}

// runPrebuildHooks runs only onCreateCommand and updateContentCommand.
func runPrebuildHooks(all []phaseHook) error {
	for i, ph := range all {
		if ph.phase != PhaseOnCreate && ph.phase != PhaseUpdateContent {
			continue
		}
		if err := runPhaseHook(ph); err != nil {
			recordNotReached(slices.DeleteFunc(slices.Clone(all[i+1:]), func(rest phaseHook) bool {
				return prebuildExcluded(rest.phase)
			}))
			return err
		}
	}
	return nil
}

// runWithWaitFor runs hooks up to and including waitFor synchronously
// and returns the remaining hooks as deferred.
//
// When waitFor is initializeCommand (a host-side phase that precedes all
// container lifecycle phases), every container phase is deferred.
func runWithWaitFor(
	all []phaseHook,
	waitFor LifecyclePhase,
) ([]phaseHook, error) {
	if waitFor == PhaseInitializeCommand {
		for _, ph := range all {
			ph.params.recordAll(workspacelogs.InvocationDeferred, "")
		}
		return append([]phaseHook(nil), all...), nil
	}

	pastWaitFor := false
	var deferred []phaseHook

	for i, ph := range all {
		if pastWaitFor {
			ph.params.recordAll(workspacelogs.InvocationDeferred, "")
			deferred = append(deferred, ph)
			continue
		}
		if err := runPhaseHook(ph); err != nil {
			recordNotReached(all[i+1:])
			return nil, err
		}
		if ph.phase == waitFor {
			pastWaitFor = true
		}
	}

	return deferred, nil
}

// runPhaseHook dispatches to either the custom runFunc or the standard
// runHook depending on the phaseHook configuration.
func runPhaseHook(ph phaseHook) error {
	if ph.runFunc != nil {
		return ph.runFunc()
	}
	return runHook(ph.params)
}

// DeferredHooks holds lifecycle hooks that should run in the background
// after the foreground (waitFor) hooks have completed.
type DeferredHooks struct {
	hooks []phaseHook
}

// Empty returns true when there are no deferred hooks with work to run.
func (d DeferredHooks) Empty() bool {
	for _, ph := range d.hooks {
		if ph.runFunc != nil || len(ph.params.commands) > 0 {
			return false
		}
	}
	return true
}

// Run executes all deferred hooks sequentially.
func (d DeferredHooks) Run() error {
	for i, ph := range d.hooks {
		if err := runPhaseHook(ph); err != nil {
			recordNotReached(d.hooks[i+1:])
			return err
		}
	}
	return nil
}

// RunPostAttachHooks runs postAttachCommand only.
// These run after the IDE has been opened and can be long-running.
// PostAttachOptions carries the inputs of RunPostAttachHooks.
type PostAttachOptions struct {
	SecretsEnv   []string
	SecretsMount []string
	Skip         bool
}

func RunPostAttachHooks(
	ctx context.Context,
	setupInfo *config.Result,
	opts PostAttachOptions,
) error {
	secretsEnv, secretsMount := opts.SecretsEnv, opts.SecretsMount
	skipPostAttach := []bool{opts.Skip}
	params := hookRunParams{
		ctx:      ctx,
		commands: setupInfo.MergedConfig.PostAttachCommands,
		name:     "postAttachCommands",
		content:  "",
		hook:     string(PhasePostAttach),
		plan:     &hookPlan{},
	}
	if len(skipPostAttach) > 0 && skipPostAttach[0] {
		log.Debugf("skipping postAttachCommand (--skip-post-attach set)")
		params.recordSkipped(reasonExplicitSkip)
		return nil
	}
	params.env = resolveLifecycleEnv(ctx, setupInfo)
	params.redactor = mergeSecretsEnv(params.env.remoteEnv, secretsEnv, secretsMount)
	if len(params.commands) == 0 {
		params.recordSkipped(reasonNoCommand)
		return nil
	}
	params.recordAll(workspacelogs.InvocationPending, "")

	return runHook(params)
}

func runHook(p hookRunParams) error {
	if len(p.commands) == 0 {
		return nil
	}

	if p.terminal != nil {
		return runInteractiveHook(p)
	}
	release, claimed, err := claimMarker(p.ctx, p.name, p.content)
	if err != nil {
		p.recordAll(workspacelogs.InvocationFailed, reasonMarkerCheckFailed)
		return err
	}
	if !claimed {
		p.recordSkipped(reasonAlreadyAttempted)
		return nil
	}
	defer release()

	envArr := buildEnvArr(p.env.remoteEnv)
	return finishMarker(p.name, p.content, executeHookCommands(p.ctx, p, envArr))
}

func buildEnvArr(remoteEnv map[string]string) []string {
	arr := make([]string, 0, len(remoteEnv))
	for k, v := range remoteEnv {
		arr = append(arr, k+"="+v)
	}
	return arr
}

func executeHookCommands(ctx context.Context, p hookRunParams, envArr []string) error {
	for i, cmd := range p.commands {
		if len(cmd) == 0 {
			continue
		}
		p.index = i
		if err := executeLifecycleHook(ctx, p, envArr, cmd); err != nil {
			p.recordFrom(i+1, workspacelogs.InvocationSkipped, reasonNotReached)
			return err
		}
	}
	return nil
}

// executeLifecycleHook runs the sub-commands within a single LifecycleHook.
// When the hook has multiple named keys (object syntax), the sub-commands run
// concurrently per the devcontainer spec. Single-key hooks run directly.
func executeLifecycleHook(
	ctx context.Context,
	p hookRunParams,
	envArr []string,
	hook types.LifecycleHook,
) error {
	if len(hook) <= 1 {
		for k, c := range hook {
			return runSingleHookCommand(ctx, p, envArr, hookCommand{key: k, c: c})
		}
	}

	var (
		wg   sync.WaitGroup
		mu   sync.Mutex
		errs []error
	)

	wg.Add(len(hook))
	for k, c := range hook {
		go func() {
			defer wg.Done()
			if err := runSingleHookCommand(ctx, p, envArr, hookCommand{key: k, c: c}); err != nil {
				mu.Lock()
				errs = append(errs, fmt.Errorf("named command %q failed: %w", k, err))
				mu.Unlock()
			}
		}()
	}

	wg.Wait()
	return errors.Join(errs...)
}

// hookCommand is one named command of a lifecycle phase.
type hookCommand struct {
	key string
	c   []string
}

func runSingleHookCommand(
	ctx context.Context,
	p hookRunParams,
	remoteEnvArr []string,
	cmd hookCommand,
) error {
	key, c := cmd.key, cmd.c
	log.Debugf(
		"running %s lifecycle hook: %s %s",
		p.name, key, p.redactor.Redact(strings.Join(c, " ")),
	)
	inv := p.invocation(ctx, key)
	currentUser, err := user.Current()
	if err != nil {
		inv.record(workspacelogs.InvocationFailed, reasonUserLookupFailed)
		return err
	}

	if len(c) == 0 {
		log.Debugf("skipping empty command for lifecycle hook %s", p.name)
		inv.record(workspacelogs.InvocationSkipped, reasonNoCommand)
		return nil
	}
	args := buildCommandArgs(c, p.env.remoteUser, currentUser.Username)

	resolvedPath, err := exec.LookPath(args[0])
	if err != nil {
		inv.record(workspacelogs.InvocationFailed, reasonCommandNotFound)
		return fmt.Errorf("command not found: %s: %w", args[0], err)
	}

	return executeAndCapture(ctx, executeCaptureOptions{
		binary: resolvedPath, args: args, phaseName: p.name, key: key,
		command: c, dir: p.env.workspaceFolder, env: remoteEnvArr, redactor: p.redactor,
		inv: inv, tracked: p.content != "",
	})
}

type executeCaptureOptions struct {
	binary, phaseName, key, dir string
	args, command, env          []string
	redactor                    *secretmask.Redactor
	inv                         invocationRef
	tracked                     bool
}

func executeAndCapture(ctx context.Context, options executeCaptureOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	sink, closeSink := options.inv.sink()
	options.inv.record(workspacelogs.InvocationRunning, "")
	track := newProcessTracker(options.phaseName, options.tracked)
	defer track.done()
	result, err := subprocess.Run(ctx, options.binary, options.args[1:], subprocess.Options{
		OnStart:    track.started,
		Dir:        options.dir,
		Env:        options.env,
		Redactor:   options.redactor,
		Diagnostic: sink,
	})
	// Flush retained output before the terminal record so readers never see
	// a finished invocation with output still pending.
	closeSink()
	options.inv.finish(ctx, result, err)
	if err != nil {
		// Include only the bounded, redacted tail in the returned error. This
		// gives normal users actionable diagnostics without replaying an
		// unbounded subprocess stream or requiring debug mode.
		details := joinDetails(result.DiagnosticOutput(), options.inv.hint())
		if details != "" {
			return fmt.Errorf(
				"%s: command %q failed: %s: %w",
				options.phaseName,
				options.redactor.Redact(strings.Join(options.command, " ")),
				details,
				err,
			)
		}
		return fmt.Errorf(
			"%s: command %q failed: %w",
			options.phaseName, options.redactor.Redact(strings.Join(options.command, " ")), err,
		)
	}

	log.Debugf(
		"ran lifecycle command: command=%s, duration=%s, outputBytes=%d",
		options.key, result.Duration.Round(time.Millisecond), len(result.Stdout)+len(result.Stderr),
	)
	return nil
}

func mergeRemoteEnv(
	remoteEnv map[string]*string,
	probedEnv map[string]string,
	remoteUser string,
) map[string]string {
	retEnv := map[string]string{}
	maps.Copy(retEnv, probedEnv)

	// Apply remoteEnv: nil means unset, non-nil means override.
	for k, v := range remoteEnv {
		if v == nil {
			delete(retEnv, k)
		} else {
			retEnv[k] = *v
		}
	}

	mergePATH(retEnv, remoteEnv, probedEnv, remoteUser)

	return retEnv
}

func mergePATH(
	retEnv map[string]string,
	remoteEnv map[string]*string,
	probedEnv map[string]string,
	remoteUser string,
) {
	remotePath, remoteOk := remoteEnv["PATH"]
	if !remoteOk {
		return
	}
	// nil PATH means unset - already handled by the delete above.
	if remotePath == nil {
		return
	}
	probedPath, probeOk := probedEnv["PATH"]
	if !probeOk {
		return
	}
	sbinRegex := regexp.MustCompile(`/sbin(/|$)`)
	probedTokens := strings.Split(probedPath, ":")
	insertAt := 0
	for e := range strings.SplitSeq(*remotePath, ":") {
		i := slices.Index(probedTokens, e)
		if i == -1 {
			if remoteUser == "root" || !sbinRegex.MatchString(e) {
				probedTokens = slices.Insert(probedTokens, insertAt, e)
			}
		} else {
			insertAt = i + 1
		}
	}
	retEnv["PATH"] = strings.Join(probedTokens, ":")
}

func buildCommandArgs(c []string, remoteUser, currentUsername string) []string {
	if len(c) == 1 {
		if remoteUser != currentUsername {
			return []string{"su", remoteUser, "-c", c[0]}
		}
		return []string{"sh", "-c", c[0]}
	}
	if remoteUser != currentUsername {
		return []string{"su", remoteUser, "-c", shellescape.QuoteCommand(c)}
	}
	return c
}

// Skip and failure reasons recorded without command text or environment.
const (
	reasonNoCommand         = "no_command_configured"
	reasonExplicitSkip      = "explicit_skip"
	reasonAlreadyAttempted  = "already_attempted"
	reasonPrebuildExcluded  = "prebuild_excluded"
	reasonMarkerCheckFailed = "marker_check_failed"
	reasonNotReached        = "not_reached"
	reasonUserLookupFailed  = "user_lookup_failed"
	reasonCommandNotFound   = "command_not_found"
	reasonStartFailed       = "start_failed"
	reasonSignaled          = "signaled"
	hookPhase               = "lifecycle"
)

type hookCmdKey struct {
	index int
	key   string
}

// hookPlan hands out one invocation ID per command so the planned, deferred
// and executed records of a command share an identity.
type hookPlan struct {
	mu  sync.Mutex
	ids map[hookCmdKey]string
}

func (pl *hookPlan) id(runID, hook string, index int, key string) string {
	if pl == nil {
		return workspacelogs.NewID()
	}
	if runID != "" {
		return workspacelogs.DeterministicID(runID, hook, strconv.Itoa(index), key)
	}
	pl.mu.Lock()
	defer pl.mu.Unlock()
	k := hookCmdKey{index: index, key: key}
	if id, ok := pl.ids[k]; ok {
		return id
	}
	if pl.ids == nil {
		pl.ids = map[hookCmdKey]string{}
	}
	id := workspacelogs.NewID()
	pl.ids[k] = id

	return id
}

// invocationRef records transitions of one hook command. The zero value
// records nothing.
type invocationRef struct {
	rec *workspacelogs.Recorder
	inv workspacelogs.Invocation
}

func recorderFrom(ctx context.Context) *workspacelogs.Recorder {
	if ctx == nil {
		return nil
	}

	return workspacelogs.RecorderFrom(ctx)
}

func (p hookRunParams) invocation(ctx context.Context, key string) invocationRef {
	rec := recorderFrom(ctx)
	if rec == nil {
		return invocationRef{}
	}
	index := p.index

	return invocationRef{rec: rec, inv: workspacelogs.Invocation{
		ID: p.plan.id(
			rec.RunID(),
			p.hook,
			index,
			key,
		),
		Phase: hookPhase,
		Hook:  p.hook,
		Index: &index,
		Key:   key,
	}}
}

// recordAll records state for every command of the phase. A phase with no
// commands has nothing to record.
func (p hookRunParams) recordAll(state workspacelogs.InvocationState, reason string) {
	p.recordFrom(0, state, reason)
}

// recordFrom records state for every command of the phase from index first on.
func (p hookRunParams) recordFrom(first int, state workspacelogs.InvocationState, reason string) {
	if recorderFrom(p.ctx) == nil || p.hook == "" {
		return
	}
	for i := first; i < len(p.commands); i++ {
		for _, key := range slices.Sorted(maps.Keys(p.commands[i])) {
			q := p
			q.index = i
			q.invocation(p.ctx, key).record(state, reason)
		}
	}
}

// recordNotReached marks the commands of phases that never started because an
// earlier phase failed.
func recordNotReached(phases []phaseHook) {
	for _, ph := range phases {
		ph.params.recordFrom(0, workspacelogs.InvocationSkipped, reasonNotReached)
	}
}

// recordSkipped records every command of the phase as skipped. A phase with
// no commands records one skipped invocation with no index.
func (p hookRunParams) recordSkipped(reason string) {
	rec := recorderFrom(p.ctx)
	if rec == nil || p.hook == "" {
		return
	}
	if len(p.commands) == 0 {
		rec.Invocation(workspacelogs.Invocation{
			ID: workspacelogs.NewID(), Phase: hookPhase, Hook: p.hook,
			State: workspacelogs.InvocationSkipped, Reason: reasonNoCommand,
		})
		return
	}
	p.recordAll(workspacelogs.InvocationSkipped, reason)
}

func (r invocationRef) record(state workspacelogs.InvocationState, reason string) {
	if r.rec == nil {
		return
	}
	inv := r.inv
	inv.State = state
	inv.Reason = reason
	r.rec.Invocation(inv)
}

// finish records the terminal state from the command result.
func (r invocationRef) finish(ctx context.Context, res subprocess.Result, err error) {
	if r.rec == nil {
		return
	}
	inv := r.inv
	inv.Duration = res.Duration
	inv.Signal = res.Signal
	inv.State, inv.Reason = outcomeState(ctx, res, err)
	if err == nil || res.ExitCode >= 0 {
		code := res.ExitCode
		inv.ExitCode = &code
	}
	r.rec.Invocation(inv)
}

func outcomeState(
	ctx context.Context,
	res subprocess.Result,
	err error,
) (workspacelogs.InvocationState, string) {
	switch {
	case err == nil:
		return workspacelogs.InvocationSucceeded, ""
	case ctx.Err() != nil:
		return workspacelogs.InvocationCanceled, ""
	case res.Signal != "":
		return workspacelogs.InvocationFailed, reasonSignaled
	case res.ExitCode < 0:
		return workspacelogs.InvocationFailed, reasonStartFailed
	default:
		return workspacelogs.InvocationFailed, ""
	}
}

// sink returns the diagnostic destinations and a function that flushes them.
func (r invocationRef) sink() (subprocess.DiagnosticSink, func()) {
	if r.rec == nil {
		return subprocess.DiagnosticSink{}, func() {}
	}
	stdout := r.rec.Writer(r.inv.ID, workspacelogs.StreamStdout)
	stderr := r.rec.Writer(r.inv.ID, workspacelogs.StreamStderr)

	return subprocess.DiagnosticSink{Stdout: stdout, Stderr: stderr}, func() {
		_ = stdout.Close()
		_ = stderr.Close()
	}
}

// hint tells the reader where retained output lives. It is empty when no run
// is being recorded.
func (r invocationRef) hint() string {
	if r.rec == nil || r.rec.RunID() == "" {
		return ""
	}
	hint := "full output: devsy workspace logs --source setup --run " + r.rec.RunID()
	if r.inv.Hook != "" {
		hint += " --hook " + r.inv.Hook
	}

	return hint
}

func joinDetails(output, hint string) string {
	if hint == "" {
		return output
	}
	if output == "" {
		return hint
	}

	return output + "\n" + hint
}

// recordExcludedPhases records phases that will not run because of a skip flag
// or prebuild mode, or because they have no command.
func recordExcludedPhases(ctx context.Context, all []phaseHook, opts PreAttachOptions) {
	skipped := map[LifecyclePhase]bool{
		PhasePostCreate: opts.Skip.PostCreate,
		PhasePostStart:  opts.Skip.PostStart,
		PhasePostAttach: opts.Skip.PostAttach,
	}
	for _, ph := range all {
		p := ph.params
		p.ctx = ctx
		switch {
		case len(p.commands) == 0:
			p.recordSkipped(reasonNoCommand)
		case skipped[ph.phase]:
			p.recordSkipped(reasonExplicitSkip)
		case opts.Prebuild && prebuildExcluded(ph.phase):
			p.recordSkipped(reasonPrebuildExcluded)
		}
	}
}

func prebuildExcluded(phase LifecyclePhase) bool {
	return phase != PhaseOnCreate && phase != PhaseUpdateContent
}

// planPhases assigns the pending state to every command that may still run.
func planPhases(ctx context.Context, all []phaseHook, prebuild bool) {
	for i := range all {
		p := &all[i].params
		p.plan = &hookPlan{}
		if prebuild && prebuildExcluded(all[i].phase) {
			continue
		}
		pc := *p
		pc.ctx = ctx
		pc.recordAll(workspacelogs.InvocationPending, "")
	}
}
