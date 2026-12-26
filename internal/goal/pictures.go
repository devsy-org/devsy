package goal

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
)

func (t *try) expected(page string) bool {
	return slices.Contains(t.l.task.Pages, page)
}

func (t *try) pictures(ctx context.Context) error {
	l := t.l
	pages := slices.Clone(l.contract.Pages)
	for _, page := range l.task.Pages {
		if !slices.Contains(pages, page) {
			pages = append(pages, page)
		}
	}
	slices.Sort(pages)
	for _, page := range pages {
		if err := t.page(ctx, page); err != nil {
			return err
		}
	}
	return nil
}

type pageSizes struct {
	changed  bool
	compared bool
	shots    []string
}

func (t *try) page(ctx context.Context, page string) error {
	l := t.l
	var seen pageSizes
	for _, viewport := range l.viewports() {
		differs, had, err := t.picture(ctx, page, viewport)
		if err != nil {
			return err
		}
		seen.changed = seen.changed || differs
		seen.compared = seen.compared || had
		if had {
			after := l.shotPath(t.number, page, viewport)
			seen.shots = append(seen.shots,
				l.shotPath(0, page, viewport), after, strings.TrimSuffix(after, ".png")+".diff.png")
		}
	}
	t.changedAsAsked(page, seen)
	return t.sameText(ctx, page)
}

func (t *try) changedAsAsked(page string, seen pageSizes) {
	if !t.expected(page) || !seen.compared {
		return
	}
	name := "page changed as the goal says: " + page
	detail := "compared at " + strings.Join(t.l.viewports(), ", ")
	if !t.l.gate(t.host(name, seen.changed, detail), seen.shots...) {
		t.fail("picture of "+page, "the goal says "+page+
			" should look different, but its pictures are identical to before at every size")
	}
}

func (t *try) sameText(ctx context.Context, page string) error {
	before, known := t.l.baseText[page]
	if t.expected(page) || !known {
		return nil
	}
	status, body, err := fetch(ctx, t.address+page)
	if err != nil {
		return err
	}
	after := pageText(body)
	same := status == http.StatusOK && after == before
	detail := "title and text are the same as before"
	if !same {
		detail = "differs: " + firstDifference(before, after)
	}
	if !t.l.gate(t.host("page reads the same as before: "+page, same, detail)) {
		t.fail("text of "+page, fmt.Sprintf(
			"the page %s was not part of the goal but its title or text changed (%s); only %s may change",
			page,
			detail,
			strings.Join(t.l.task.Pages, ", "),
		))
	}
	return nil
}

func (t *try) newPage(label, page, after string) error {
	blank, err := isBlank(after)
	if err != nil {
		return err
	}
	if !t.l.gate(
		t.host("new page renders: "+label, !blank, "no before picture: the page is new"),
		after,
	) {
		t.fail("picture of "+label, "the new page "+page+" renders blank")
	}
	return nil
}

func (t *try) picture(
	ctx context.Context,
	page, viewport string,
) (differs, compared bool, err error) {
	l := t.l
	label := page + " at " + viewport
	before := l.shotPath(0, page, viewport)
	after := l.shotPath(t.number, page, viewport)
	diffPath := strings.TrimSuffix(after, ".png") + ".diff.png"
	if err := l.photograph(ctx, t.address+page, after, viewport); err != nil {
		return false, false, err
	}
	if _, err := os.Stat(before); err != nil {
		return false, false, t.newPage(label, page, after)
	}
	diff, err := comparePictures(before, after, diffPath)
	if err != nil {
		return false, false, err
	}
	allowed := l.noise[page+"@"+viewport] * 2
	detail := fmt.Sprintf("%.2f%% of the picture differs", diff.Changed*percent)
	if allowed > 0 {
		detail += fmt.Sprintf(" (up to %.2f%% is this page's own noise)", allowed*percent)
	}
	files := []string{before, after, diffPath}
	switch {
	case diff.Blank:
		l.gate(t.host("page renders: "+label, false, "the page is blank"), files...)
		t.fail("picture of "+label, "the page "+page+" renders blank in the running version")
	case t.expected(page):
	case !l.gate(t.host("page looks the same as before: "+label, diff.Changed <= allowed, detail), files...):
		t.fail("picture of "+label, fmt.Sprintf(
			"the page %s was not part of the goal but %s; only %s may change",
			page, detail, strings.Join(l.task.Pages, ", ")))
	}
	return diff.Changed > allowed, true, nil
}

func isBlank(path string) (bool, error) {
	img, err := loadPNG(path)
	if err != nil {
		return false, err
	}
	bounds := img.Bounds()
	first := img.At(bounds.Min.X, bounds.Min.Y)
	for y := bounds.Min.Y; y < bounds.Max.Y; y += sampleStep {
		for x := bounds.Min.X; x < bounds.Max.X; x += sampleStep {
			if !sameColor(img.At(x, y), first) {
				return false, nil
			}
		}
	}
	return true, nil
}
