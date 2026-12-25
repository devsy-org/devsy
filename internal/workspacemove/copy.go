package workspacemove

import (
	"context"
	"fmt"
	"path"
	"strings"
	"time"
)

const helperRemovalTries = 20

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

func (e *Engine) commit(ctx context.Context, c *ContainerPlan, step *Step) error {
	if _, err := e.Journal.Source.Run(ctx, "commit", c.ID, c.MoveImage); err != nil {
		return err
	}
	layers, err := imageLayers(ctx, e.Journal.Source, c.MoveImage)
	step.Proof = layers
	return err
}

func imageLayers(ctx context.Context, host Host, image string) (string, error) {
	return host.Run(ctx, kindImage, "inspect", "--format", "{{json .RootFS.Layers}}", image)
}

func (e *Engine) copyImages(ctx context.Context, step *Step) error {
	j := e.Journal
	if err := e.checkReferences(ctx); err != nil {
		return err
	}
	args := []string{"save"}
	sent := map[string]bool{}
	for _, c := range j.Containers {
		if !sent[c.MoveImage] {
			args = append(args, c.MoveImage)
		}
		sent[c.MoveImage] = true
	}
	result, err := stream(ctx,
		streamEnd{j.Source, args},
		streamEnd{j.Target, []string{"load"}},
		e.cut("copy-images"),
	)
	if err != nil {
		return err
	}
	step.Bytes, step.SHA256 = result.Bytes, result.SHA256
	return e.checkImages(ctx)
}

func (j *Journal) recordedImage(c ContainerPlan) string {
	if j.KeepImages {
		return c.Image
	}
	return c.MoveImage
}

func (e *Engine) checkReferences(ctx context.Context) error {
	j := e.Journal
	if !j.KeepImages {
		return nil
	}
	for _, c := range j.Containers {
		if c.MoveImage == c.Image {
			continue
		}
		id, err := j.Source.Run(ctx, kindImage, "inspect", "--format", "{{.Id}}", c.MoveImage)
		if err != nil {
			return err
		}
		if id != c.Image {
			return fmt.Errorf(
				"%s now names another image on %s; start the move again",
				c.MoveImage,
				j.Source.Name,
			)
		}
	}
	return nil
}

func (e *Engine) checkImages(ctx context.Context) error {
	j := e.Journal
	for _, c := range j.Containers {
		want, err := imageLayers(ctx, j.Source, j.recordedImage(c))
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

func (e *Engine) helper() []string {
	return []string{
		argRun,
		argRemove,
		argNetwork,
		argNone,
		argLabel,
		LabelMoveHelper + "=" + e.Journal.ID,
	}
}

func (e *Engine) removeHelpers(ctx context.Context, host Host) error {
	filter := "label=" + LabelMoveHelper + "=" + e.Journal.ID
	var last error
	for range helperRemovalTries {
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

type tree struct {
	step, source, target string
}

func (e *Engine) copyTree(ctx context.Context, t tree, step *Step) error {
	j := e.Journal
	read := append(append(e.helper(), "-v", t.source+":/v:ro", j.HelperImage), tarCreate...)
	write := append(append(e.helper(), "-i", "-v", t.target+":/v", j.HelperImage), tarExtract...)
	result, err := stream(ctx, streamEnd{j.Source, read}, streamEnd{j.Target, write}, e.cut(t.step))
	if err != nil {
		return err
	}
	step.Bytes, step.SHA256 = result.Bytes, result.SHA256
	got, err := e.treeDigest(ctx, j.Target, t.target)
	if err != nil {
		return err
	}
	if got != result.SHA256 {
		return fmt.Errorf(
			"%s differs after the copy (sent %s, arrived %s)",
			t.source,
			result.SHA256,
			got,
		)
	}
	step.Proof = got
	return nil
}

func (e *Engine) copyVolume(ctx context.Context, v VolumePlan, step *Step) error {
	j := e.Journal
	if err := e.removeOwned(ctx, kindVolume, v.Name); err != nil {
		return err
	}
	args := []string{kindVolume, argCreate, argLabel, LabelMoveID + "=" + j.ID}
	for _, key := range carriedLabels(v.Labels) {
		args = append(args, argLabel, key+"="+v.Labels[key])
	}
	if _, err := j.Target.Run(ctx, append(args, v.Name)...); err != nil {
		return err
	}
	return e.copyTree(ctx, tree{"copy-volume:" + v.Name, v.Name, v.Name}, step)
}

func (e *Engine) copyBind(ctx context.Context, b BindPlan, step *Step) error {
	if err := e.removeBind(ctx, b); err != nil {
		return err
	}
	return e.copyTree(ctx, tree{stepCopyBind + b.Source, b.Source, b.Target}, step)
}

func (e *Engine) removeBind(ctx context.Context, b BindPlan) error {
	script, args := `rm -rf -- "/p/$0"`, []string{}
	if e.Journal.wasSetAside(b.Target) {
		script = `[ ! -e "/p/$1" ] || rm -rf -- "/p/$0"`
		args = append(args, path.Base(e.Journal.AsidePath(b.Target)))
	}
	_, err := e.Journal.Target.Run(ctx, e.onParent(b.Target, script, args...)...)
	return err
}
