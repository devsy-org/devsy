package dependencies

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
)

// withLauncherRoots returns a copy of the environment that also knows the long
// spelling of every launcher root written with an 8.3 short name. The root is
// read through the same Windows walk as a candidate, so a path under the long
// spelling matches a root that the variable spells short. A root that is not
// there has nothing under it. A root that cannot be read, or that does not
// expand, makes every candidate defer, because its directories could hide a
// launcher.
func (e LookupEnvironment) withLauncherRoots(ctx context.Context) (LookupEnvironment, error) {
	if !e.windows {
		return e, nil
	}
	e.rootAliases, e.rootsDeferred = nil, false
	for _, key := range launcherRootKeys() {
		root := e.launcherRoot(key)
		if root == "" || !e.hasShortComponent(root) {
			continue
		}
		long, err := e.expandLauncherRoot(ctx, root)
		if lookupCanceled(err) {
			return e, err
		}
		e.recordLauncherRoot(key, long, err)
	}
	return e, nil
}

func (e *LookupEnvironment) recordLauncherRoot(key, long string, err error) {
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		e.rootsDeferred = true
	default:
		if e.rootAliases == nil {
			e.rootAliases = make(map[string]string)
		}
		e.rootAliases[key] = long
	}
}

func (e LookupEnvironment) expandLauncherRoot(ctx context.Context, root string) (string, error) {
	observed, err := e.inspectFile(ctx, root)
	if err != nil {
		return "", err
	}
	if observed.resolved == "" {
		return "", errLookupDeferred
	}
	return observed.resolved, nil
}

// launcherRoot is the trimmed value of a launcher variable, or "" when it is
// not a local absolute path.
func (e LookupEnvironment) launcherRoot(key string) string {
	value, _ := e.Value(key)
	root := strings.TrimRight(value, e.separators())
	if !e.localAbsolute(root) {
		return ""
	}
	return root
}

func (e LookupEnvironment) hasShortComponent(path string) bool {
	return slices.ContainsFunc(
		slices.Collect(strings.FieldsFuncSeq(path, e.separatorRune)), shortNameComponent,
	)
}

func launcherRootKeys() []string {
	var keys []string
	for _, launcher := range launcherRoots {
		if !slices.Contains(keys, launcher.key) {
			keys = append(keys, launcher.key)
		}
	}
	return keys
}
