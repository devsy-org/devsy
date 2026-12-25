package workspacemove

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

var ErrCrash = errors.New("simulated crash")

type Hooks struct {
	BeforeStep func(name string) error
	AfterStep  func(name string) error
	CutStream  func(name string) int64
}

type Engine struct {
	Journal        *Journal
	Hooks          Hooks
	Logf           func(format string, args ...any)
	VerifyCommands map[string]string
	HealthTimeout  time.Duration
}

type stepFunc func(ctx context.Context, step *Step) error

type namedStep struct {
	name string
	run  stepFunc
}

func (e *Engine) logf(format string, args ...any) {
	if e.Logf != nil {
		e.Logf(format, args...)
	}
}

func (e *Engine) steps() []namedStep {
	j := e.Journal
	steps := []namedStep{
		{"preflight", e.preflight},
		{"stop-source", e.stopSource},
	}
	for i := range j.Containers {
		if j.KeepImages {
			break
		}
		c := &j.Containers[i]
		steps = append(steps, namedStep{"commit:" + c.Name, func(ctx context.Context, step *Step) error {
			return e.commit(ctx, c, step)
		}})
	}
	steps = append(steps, namedStep{"copy-images", e.copyImages})
	for _, v := range j.Volumes {
		steps = append(steps, namedStep{"copy-volume:" + v.Name, func(ctx context.Context, step *Step) error {
			return e.copyVolume(ctx, v, step)
		}})
	}
	for _, b := range j.Binds {
		steps = append(steps, namedStep{"copy-bind:" + b.Source, func(ctx context.Context, step *Step) error {
			return e.copyBind(ctx, b, step)
		}})
	}
	steps = append(steps,
		namedStep{"create-networks", e.createNetworks},
		namedStep{"create-containers", e.createContainers},
	)
	for _, c := range j.Containers {
		if !j.KeepImages {
			break
		}
		steps = append(steps, namedStep{"copy-layer:" + c.Name, func(ctx context.Context, step *Step) error {
			return e.copyLayer(ctx, c, step)
		}})
	}
	return append(steps,
		namedStep{"start-target", e.startTarget},
		namedStep{"check-target", e.checkTarget},
	)
}

func (e *Engine) Run(ctx context.Context) error {
	j := e.Journal
	if j.State != StatePlanned && j.State != StateInProgress {
		return fmt.Errorf("move %s is %s and cannot be run", j.ID, j.State)
	}
	if err := os.MkdirAll(filepath.Dir(j.path), 0o700); err != nil {
		return err
	}
	unlock, err := j.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	if j.StartedAt.IsZero() {
		j.StartedAt = time.Now().UTC()
	}
	j.State = StateInProgress
	if err := j.Save(); err != nil {
		return err
	}
	for _, host := range []Host{j.Source, j.Target} {
		if err := e.removeHelpers(ctx, host); err != nil {
			return fmt.Errorf("clear leftovers of an earlier attempt: %w", err)
		}
	}
	for _, s := range e.steps() {
		step := j.step(s.name)
		if step.Done {
			e.logf("skip %s (already done)", s.name)
			continue
		}
		if err := e.runStep(ctx, s, step); err != nil {
			return e.fail(ctx, s.name, err)
		}
	}
	j.State = StateMoved
	j.LastError = ""
	return j.Save()
}

func (e *Engine) runStep(ctx context.Context, s namedStep, step *Step) error {
	if err := e.Journal.Save(); err != nil {
		return err
	}
	if e.Hooks.BeforeStep != nil {
		if err := e.Hooks.BeforeStep(s.name); err != nil {
			return err
		}
	}
	e.logf("step %s", s.name)
	if err := s.run(ctx, step); err != nil {
		return err
	}
	e.Journal.step(s.name).Done = true
	if err := e.Journal.Save(); err != nil {
		return err
	}
	if e.Hooks.AfterStep != nil {
		return e.Hooks.AfterStep(s.name)
	}
	return nil
}

func (e *Engine) fail(ctx context.Context, name string, cause error) error {
	if errors.Is(cause, ErrCrash) {
		return cause
	}
	e.Journal.LastError = fmt.Sprintf("%s: %v", name, cause)
	e.logf("step %s failed, undoing the move: %v", name, cause)
	undoCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	if err := e.abort(undoCtx); err != nil {
		return errors.Join(
			fmt.Errorf("step %s: %w", name, cause),
			fmt.Errorf("undo was incomplete, run abort again: %w", err),
		)
	}
	return fmt.Errorf("step %s failed and the move was undone: %w", name, cause)
}

func (e *Engine) cut(name string) int64 {
	if e.Hooks.CutStream == nil {
		return 0
	}
	return e.Hooks.CutStream(name)
}

func (e *Engine) preflight(ctx context.Context, _ *Step) error {
	j := e.Journal
	srcArch, err := j.Source.Run(ctx, "info", "--format", "{{.OSType}}/{{.Architecture}}")
	if err != nil {
		return err
	}
	dstArch, err := j.Target.Run(ctx, "info", "--format", "{{.OSType}}/{{.Architecture}}")
	if err != nil {
		return err
	}
	if err := samePlatform(j.Source.Name, srcArch, j.Target.Name, dstArch); err != nil {
		return err
	}
	if err := e.differentDaemons(ctx); err != nil {
		return err
	}
	var taken []string
	for _, c := range j.Containers {
		if j.Target.Exists(ctx, "container", c.Name) {
			taken = append(taken, "container "+c.Name)
		}
	}
	for _, v := range j.Volumes {
		if j.Target.Exists(ctx, "volume", v.Name) {
			taken = append(taken, "volume "+v.Name)
		}
	}
	for _, n := range j.Networks {
		if j.Target.Exists(ctx, "network", n.Name) {
			taken = append(taken, "network "+n.Name)
		}
	}
	if len(taken) > 0 {
		return fmt.Errorf("%s already has %s", j.Target.Name, strings.Join(taken, ", "))
	}
	if !j.Target.Exists(ctx, "image", j.HelperImage) {
		if _, err := Stream(ctx, j.Source, []string{"save", j.HelperImage}, j.Target, []string{"load"}, 0); err != nil {
			return fmt.Errorf("send helper image: %w", err)
		}
	}
	for _, b := range j.Binds {
		_, err := j.Target.Run(ctx, "run", "--rm", "--network", "none",
			"-v", path.Dir(b.Target)+":/p", j.HelperImage,
			"sh", "-c", `[ ! -e "/p/$0" ] || [ -z "$(ls -A "/p/$0")" ]`, path.Base(b.Target))
		if err != nil {
			return fmt.Errorf("%s already has files in %s", j.Target.Name, b.Target)
		}
	}
	return e.checkSpace(ctx)
}

func (e *Engine) checkSpace(ctx context.Context) error {
	j := e.Journal
	args := []string{"run", "--rm", "--network", "none"}
	script := "du -sk --apparent-size"
	for i, v := range j.Volumes {
		args = append(args, "-v", fmt.Sprintf("%s:/m/v%d:ro", v.Name, i))
	}
	for i, b := range j.Binds {
		args = append(args, "-v", fmt.Sprintf("%s:/m/b%d:ro", b.Source, i))
	}
	if len(j.Volumes)+len(j.Binds) == 0 {
		return nil
	}
	args = append(args, j.HelperImage, "sh", "-c", script+" /m | cut -f1")
	needRaw, err := j.Source.Run(ctx, args...)
	if err != nil {
		return err
	}
	availRaw, err := j.Target.Run(ctx, "run", "--rm", "--network", "none", j.HelperImage,
		"sh", "-c", "df -k / | tail -1 | awk '{print $4}'")
	if err != nil {
		return err
	}
	var need, avail int64
	_, _ = fmt.Sscan(needRaw, &need)
	_, _ = fmt.Sscan(availRaw, &avail)
	if avail > 0 && need*2 > avail {
		return fmt.Errorf(
			"%s has %d MB free and the data is %d MB; the move keeps twice that free",
			j.Target.Name, avail/1024, need/1024,
		)
	}
	return nil
}

func (e *Engine) stopSource(ctx context.Context, _ *Step) error {
	j := e.Journal
	for _, c := range j.Containers {
		if !c.WasRunning {
			continue
		}
		if _, err := j.Source.Run(ctx, "stop", c.ID); err != nil {
			return err
		}
	}
	now, err := Fingerprint(ctx, j.Source, j.Selector)
	if err != nil {
		return err
	}
	if now != j.Fingerprint {
		return fmt.Errorf("the workspace's containers or mounts changed after the move was planned; start the move again")
	}
	return nil
}

func (e *Engine) commit(ctx context.Context, c *ContainerPlan, step *Step) error {
	if _, err := e.Journal.Source.Run(ctx, "commit", c.ID, c.MoveImage); err != nil {
		return err
	}
	layers, err := imageLayers(ctx, e.Journal.Source, c.MoveImage)
	step.Proof = layers
	return err
}

func imageLayers(ctx context.Context, host Host, image string) (string, error) {
	return host.Run(ctx, "image", "inspect", "--format", "{{json .RootFS.Layers}}", image)
}

func (e *Engine) copyImages(ctx context.Context, step *Step) error {
	j := e.Journal
	args := []string{"save"}
	sent := map[string]bool{}
	for _, c := range j.Containers {
		if !sent[c.MoveImage] {
			args = append(args, c.MoveImage)
		}
		sent[c.MoveImage] = true
	}
	result, err := Stream(ctx, j.Source, args, j.Target, []string{"load"}, e.cut("copy-images"))
	if err != nil {
		return err
	}
	step.Bytes, step.SHA256 = result.Bytes, result.SHA256
	for _, c := range j.Containers {
		want, err := imageLayers(ctx, j.Source, c.MoveImage)
		if err != nil {
			return err
		}
		got, err := imageLayers(ctx, j.Target, c.MoveImage)
		if err != nil {
			return err
		}
		if want == "" || got != want {
			return fmt.Errorf("image for %s arrived with different layers", c.Name)
		}
	}
	return nil
}

var tarCreate = []string{
	"tar", "--create", "--file=-", "--directory=/v", "--format=posix",
	"--pax-option=delete=atime,delete=ctime", "--sort=name", "--numeric-owner",
	"--xattrs", "--xattrs-include=*", "--acls", ".",
}

var tarExtract = []string{
	"tar", "--extract", "--file=-", "--directory=/v", "--numeric-owner",
	"--xattrs", "--xattrs-include=*", "--acls", "--same-owner", "--same-permissions",
	"--delay-directory-restore",
}

func (e *Engine) helper() []string {
	return []string{"run", "--rm", "--network", "none", "--label", LabelMoveHelper + "=" + e.Journal.ID}
}

func (e *Engine) removeHelpers(ctx context.Context, host Host) error {
	filter := "label=" + LabelMoveHelper + "=" + e.Journal.ID
	var last error
	for range 20 {
		ids, err := host.Run(ctx, "ps", "-a", "-q", "--filter", filter)
		if err != nil {
			return err
		}
		if ids == "" {
			return nil
		}
		_, last = host.Run(ctx, append([]string{"rm", "-f"}, strings.Fields(ids)...)...)
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
	return fmt.Errorf("helper containers are still present on %s: %w", host.Name, last)
}

func (e *Engine) treeDigest(ctx context.Context, host Host, source string) (string, error) {
	quoted := make([]string, 0, len(tarCreate))
	for _, arg := range tarCreate {
		quoted = append(quoted, "'"+arg+"'")
	}
	args := append(e.helper(), "-v", source+":/v:ro", e.Journal.HelperImage,
		"sh", "-c", strings.Join(quoted, " ")+" | sha256sum | cut -d' ' -f1")
	return host.Run(ctx, args...)
}

func (e *Engine) copyTree(ctx context.Context, name, source, target string, step *Step) error {
	j := e.Journal
	read := append(append(e.helper(), "-v", source+":/v:ro", j.HelperImage), tarCreate...)
	write := append(append(e.helper(), "-i", "-v", target+":/v", j.HelperImage), tarExtract...)
	result, err := Stream(ctx, j.Source, read, j.Target, write, e.cut(name))
	if err != nil {
		return err
	}
	step.Bytes, step.SHA256 = result.Bytes, result.SHA256
	got, err := e.treeDigest(ctx, j.Target, target)
	if err != nil {
		return err
	}
	if got != result.SHA256 {
		return fmt.Errorf("%s differs after the copy (sent %s, arrived %s)", source, result.SHA256, got)
	}
	step.Proof = got
	return nil
}

func (e *Engine) copyVolume(ctx context.Context, v VolumePlan, step *Step) error {
	j := e.Journal
	if err := e.removeOwned(ctx, "volume", v.Name); err != nil {
		return err
	}
	args := []string{"volume", "create", "--label", LabelMoveID + "=" + j.ID}
	for _, key := range carriedLabels(v.Labels) {
		args = append(args, "--label", key+"="+v.Labels[key])
	}
	if _, err := j.Target.Run(ctx, append(args, v.Name)...); err != nil {
		return err
	}
	return e.copyTree(ctx, "copy-volume:"+v.Name, v.Name, v.Name, step)
}

func (e *Engine) copyBind(ctx context.Context, b BindPlan, step *Step) error {
	if err := e.removeBind(ctx, b); err != nil {
		return err
	}
	return e.copyTree(ctx, "copy-bind:"+b.Source, b.Source, b.Target, step)
}

func (e *Engine) removeBind(ctx context.Context, b BindPlan) error {
	j := e.Journal
	_, err := j.Target.Run(ctx, "run", "--rm", "--network", "none",
		"-v", path.Dir(b.Target)+":/p", j.HelperImage,
		"sh", "-c", `rm -rf -- "/p/$0"`, path.Base(b.Target))
	return err
}

func (e *Engine) removeOwned(ctx context.Context, kind, name string) error {
	j := e.Journal
	if !j.Target.Exists(ctx, kind, name) {
		return nil
	}
	owner, err := j.Target.Run(ctx, kind, "inspect", "--format",
		`{{with .Labels}}{{index . "`+LabelMoveID+`"}}{{end}}`, name)
	if kind == "container" {
		owner, err = j.Target.Run(ctx, kind, "inspect", "--format",
			`{{index .Config.Labels "`+LabelMoveID+`"}}`, name)
	}
	if err != nil {
		return err
	}
	if owner != j.ID {
		return fmt.Errorf("%s %s on %s does not belong to this move", kind, name, j.Target.Name)
	}
	args := []string{kind, "rm", name}
	if kind == "container" {
		args = []string{"rm", "-f", name}
	}
	for range 10 {
		if _, err = j.Target.Run(ctx, args...); err == nil || !j.Target.Exists(ctx, kind, name) {
			return nil
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Second):
		}
	}
	return err
}

func (e *Engine) createNetworks(ctx context.Context, _ *Step) error {
	j := e.Journal
	for _, n := range j.Networks {
		if err := e.removeOwned(ctx, "network", n.Name); err != nil {
			return err
		}
		args := []string{"network", "create", "--driver", n.Driver, "--label", LabelMoveID + "=" + j.ID}
		for _, key := range carriedLabels(n.Labels) {
			args = append(args, "--label", key+"="+n.Labels[key])
		}
		if _, err := j.Target.Run(ctx, append(args, n.Name)...); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) createContainers(ctx context.Context, _ *Step) error {
	j := e.Journal
	for _, c := range j.Containers {
		if err := e.removeOwned(ctx, "container", c.Name); err != nil {
			return err
		}
		if j.KeepImages {
			if err := e.createExact(ctx, c); err != nil {
				return err
			}
			continue
		}
		if _, err := j.Target.Run(ctx, c.CreateArgs...); err != nil {
			return err
		}
		for _, attachment := range c.Networks[min(1, len(c.Networks)):] {
			args := []string{"network", "connect"}
			for _, alias := range attachment.Aliases {
				args = append(args, "--alias", alias)
			}
			if _, err := j.Target.Run(ctx, append(args, attachment.Name, c.Name)...); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *Engine) startOrder() []ContainerPlan {
	var order []ContainerPlan
	for _, c := range e.Journal.Containers {
		if c.WasRunning {
			order = append(order, c)
		}
	}
	sort.SliceStable(order, func(a, b int) bool { return order[a].HasHealth && !order[b].HasHealth })
	return order
}

func (e *Engine) startTarget(ctx context.Context, _ *Step) error {
	for _, c := range e.startOrder() {
		if _, err := e.Journal.Target.Run(ctx, "start", c.Name); err != nil {
			return err
		}
		if e.Journal.KeepImages {
			if err := e.applyDeletes(ctx, c); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *Engine) checkTarget(ctx context.Context, _ *Step) error {
	timeout := e.HealthTimeout
	if timeout == 0 {
		timeout = 90 * time.Second
	}
	if err := waitHealthy(ctx, e.Journal.Target, e.startOrder(), timeout); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(2 * time.Second):
	}
	if err := waitHealthy(ctx, e.Journal.Target, e.startOrder(), time.Second); err != nil {
		return fmt.Errorf("did not stay up: %w", err)
	}
	for _, name := range sortedKeys(e.VerifyCommands) {
		if _, err := e.Journal.Target.Run(ctx, "exec", name, "sh", "-c", e.VerifyCommands[name]); err != nil {
			return fmt.Errorf("check in %s failed: %w", name, err)
		}
	}
	return nil
}

func waitHealthy(ctx context.Context, host Host, containers []ContainerPlan, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		pending := ""
		for _, c := range containers {
			status, err := host.Run(ctx, "inspect", "--format",
				"{{.State.Running}} {{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}} {{.RestartCount}}", c.Name)
			if err != nil {
				return err
			}
			if status != "true healthy 0" && status != "true none 0" {
				pending = fmt.Sprintf("%s on %s is %q", c.Name, host.Name, status)
			}
		}
		if pending == "" {
			return nil
		}
		if time.Now().After(deadline) {
			return errors.New(pending)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func samePlatform(source, sourcePlatform, target, targetPlatform string) error {
	if sourcePlatform == targetPlatform {
		return nil
	}
	return fmt.Errorf(
		"%s is %s and %s is %s: the container cannot move as it is and has to be rebuilt there",
		source, sourcePlatform, target, targetPlatform,
	)
}

func (e *Engine) differentDaemons(ctx context.Context) error {
	j := e.Journal
	source, err := j.Source.Run(ctx, "info", "--format", "{{.ID}}")
	if err != nil {
		return err
	}
	target, err := j.Target.Run(ctx, "info", "--format", "{{.ID}}")
	if err != nil {
		return err
	}
	return sameDaemon(j.Source.Name, source, j.Target.Name, target)
}

func sameDaemon(source, sourceID, target, targetID string) error {
	if sourceID == "" || sourceID != targetID {
		return nil
	}
	return fmt.Errorf("%s and %s are the same Docker host: there is nowhere to move to", source, target)
}
