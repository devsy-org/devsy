package workspacemove

import (
	"context"
	"path"

	"al.essio.dev/pkg/shellescape"
)

const (
	stepSetAside = "set-aside:"
	stepCopyBind = "copy-bind:"

	asideSuffix = ".before-move-"
)

func quote(s string) string {
	return shellescape.Quote(s)
}

func (j *Journal) AsidePath(folder string) string {
	return folder + asideSuffix + j.ID
}

func (e *Engine) setAside(ctx context.Context, b BindPlan, step *Step) error {
	j := e.Journal
	aside := j.AsidePath(b.Target)
	out, err := j.Target.Run(ctx, e.onParent(
		b.Target,
		`if [ ! -e "/p/$1" ] && [ -n "$(ls -A "/p/$0" 2>/dev/null)" ]; then echo occupied; fi`,
		path.Base(aside),
	)...)
	if err != nil || out == "" {
		return err
	}
	step.Proof = aside
	if err := j.Save(); err != nil {
		return err
	}
	if _, err := j.Target.Run(ctx, e.onParent(
		b.Target, `mv "/p/$0" "/p/$1"`, path.Base(aside),
	)...); err != nil {
		return err
	}
	e.logf("kept the folder that was at %s as %s", b.Target, aside)
	return nil
}

func (j *Journal) wasSetAside(folder string) bool {
	for _, step := range j.Steps {
		if step.Name == stepSetAside+folder {
			return step.Proof != ""
		}
	}
	return false
}

func (e *Engine) putBack(ctx context.Context, b BindPlan) error {
	j := e.Journal
	_, err := j.Target.Run(ctx, e.onParent(
		b.Target,
		`if [ -e "/p/$1" ]; then rmdir "/p/$0" 2>/dev/null; [ -e "/p/$0" ] || mv "/p/$1" "/p/$0"; fi`,
		path.Base(j.AsidePath(b.Target)),
	)...)
	return err
}
