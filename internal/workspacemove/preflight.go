package workspacemove

import (
	"context"
	"fmt"
	"path"
	"strings"
)

const (
	kindContainer = "container"
	kindVolume    = "volume"
	kindNetwork   = "network"
	kindImage     = "image"

	argRun     = "run"
	argRemove  = "--rm"
	argNetwork = "--network"
	argNone    = "none"
	argLabel   = "--label"
	argCreate  = "create"
)

func (e *Engine) preflight(ctx context.Context, _ *Step) error {
	checks := []func(context.Context) error{
		e.checkPlatform,
		e.differentDaemons,
		e.checkNames,
		e.checkTags,
		e.sendHelperImage,
		e.checkFolders,
		e.checkSpace,
	}
	for _, check := range checks {
		if err := check(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) checkPlatform(ctx context.Context) error {
	j := e.Journal
	const format = "{{.OSType}}/{{.Architecture}}"
	source, err := j.Source.Run(ctx, "info", "--format", format)
	if err != nil {
		return err
	}
	target, err := j.Target.Run(ctx, "info", "--format", format)
	if err != nil {
		return err
	}
	return samePlatform(j.Source.Name, source, j.Target.Name, target)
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
	return fmt.Errorf(
		"%s and %s are the same Docker host: there is nowhere to move to",
		source,
		target,
	)
}

func (e *Engine) checkNames(ctx context.Context) error {
	j := e.Journal
	var taken []string
	add := func(kind, name string) {
		if j.Target.Exists(ctx, kind, name) {
			taken = append(taken, kind+" "+name)
		}
	}
	for _, c := range j.Containers {
		add(kindContainer, c.Name)
	}
	for _, v := range j.Volumes {
		add(kindVolume, v.Name)
	}
	for _, n := range j.Networks {
		add(kindNetwork, n.Name)
	}
	if len(taken) > 0 {
		return fmt.Errorf("%s already has %s", j.Target.Name, strings.Join(taken, ", "))
	}
	return nil
}

func (e *Engine) checkTags(ctx context.Context) error {
	j := e.Journal
	if !j.KeepImages {
		return nil
	}
	for _, c := range j.Containers {
		if c.MoveImage == c.Image || !j.Target.Exists(ctx, kindImage, c.MoveImage) {
			continue
		}
		want, err := imageLayers(ctx, j.Source, c.MoveImage)
		if err != nil {
			return err
		}
		got, err := imageLayers(ctx, j.Target, c.MoveImage)
		if err != nil {
			return err
		}
		if want != got {
			return fmt.Errorf(
				"%s has a different image called %s; remove that name there (`docker rmi %s`) "+
					"and move again", j.Target.Name, c.MoveImage, c.MoveImage,
			)
		}
	}
	return nil
}

func (e *Engine) sendHelperImage(ctx context.Context) error {
	j := e.Journal
	if j.Target.Exists(ctx, kindImage, j.HelperImage) {
		return nil
	}
	_, err := stream(ctx,
		streamEnd{j.Source, []string{"save", j.HelperImage}},
		streamEnd{j.Target, []string{"load"}},
		0,
	)
	if err != nil {
		return fmt.Errorf("send helper image: %w", err)
	}
	return nil
}

func (e *Engine) checkFolders(ctx context.Context) error {
	j := e.Journal
	for _, b := range j.Binds {
		e.makeParent(ctx, b.Target)
		if err := e.checkNotShared(ctx, b); err != nil {
			return err
		}
		if j.SetAside {
			continue
		}
		_, err := j.Target.Run(ctx, e.onParent(b.Target,
			`[ ! -e "/p/$0" ] || [ -z "$(ls -A "/p/$0")" ]`)...)
		if err != nil {
			return fmt.Errorf("%s already has files in %s", j.Target.Name, b.Target)
		}
	}
	return nil
}

func (e *Engine) checkNotShared(ctx context.Context, b BindPlan) error {
	j := e.Journal
	marker := ".devsy-move-" + j.ID
	place := func(host Host, folder, script string) error {
		_, err := host.Run(ctx, e.onParent(folder, script, marker)...)
		return err
	}
	if err := place(j.Source, b.Source, `: > "/p/$0/$1"`); err != nil {
		return err
	}
	seen := place(j.Target, b.Target, `[ ! -e "/p/$0/$1" ]`)
	if err := place(j.Source, b.Source, `rm -f -- "/p/$0/$1"`); err != nil {
		return err
	}
	if seen != nil {
		return fmt.Errorf(
			"%s and %s see the same folder at %s, so it cannot be copied between them",
			j.Source.Name,
			j.Target.Name,
			b.Target,
		)
	}
	return nil
}

func (e *Engine) makeParent(ctx context.Context, target string) {
	host := e.Journal.Target
	if !host.Remote {
		return
	}
	if _, err := host.Shell(ctx, "mkdir -p "+quote(path.Dir(target))); err != nil {
		e.logf("could not create the parent of %s, Docker will: %v", target, err)
	}
}

func (e *Engine) onParent(folder, script string, args ...string) []string {
	command := []string{
		argRun, argRemove, argNetwork, argNone,
		"-v", path.Dir(folder) + ":/p", e.Journal.HelperImage,
		"sh", "-c", script, path.Base(folder),
	}
	return append(command, args...)
}

func (e *Engine) checkSpace(ctx context.Context) error {
	j := e.Journal
	if len(j.Volumes)+len(j.Binds) == 0 {
		return nil
	}
	args := []string{argRun, argRemove, argNetwork, argNone}
	for i, v := range j.Volumes {
		args = append(args, "-v", fmt.Sprintf("%s:/m/v%d:ro", v.Name, i))
	}
	for i, b := range j.Binds {
		args = append(args, "-v", fmt.Sprintf("%s:/m/b%d:ro", b.Source, i))
	}
	args = append(args, j.HelperImage, "sh", "-c", "du -sk --apparent-size /m | cut -f1")
	needRaw, err := j.Source.Run(ctx, args...)
	if err != nil {
		return err
	}
	availRaw, err := j.Target.Run(ctx, argRun, argRemove, argNetwork, argNone, j.HelperImage,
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
