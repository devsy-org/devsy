package dependencies

import (
	"context"
	"errors"
	"maps"
	"runtime"
	"strings"
)

// LookupEnvironment is an immutable, already-effective invocation snapshot.
// Its zero value is invalid. It never fills absent values from the process.
type LookupEnvironment struct {
	values  map[string]string
	cwd     string
	windows bool
	inspect func(context.Context, string) (lookupFile, error)
	// rootAliases and rootsDeferred are set per lookup by withLauncherRoots.
	rootAliases   map[string]string
	rootsDeferred bool
}

func NewLookupEnvironment(values map[string]string, cwd string) (LookupEnvironment, error) {
	return newLookupEnvironment(values, cwd, runtime.GOOS == lookupWindows)
}

func newLookupEnvironment(
	values map[string]string,
	cwd string,
	windows bool,
) (LookupEnvironment, error) {
	environment := LookupEnvironment{values: maps.Clone(values), cwd: cwd, windows: windows}
	if !environment.localAbsolute(cwd) {
		return LookupEnvironment{}, errors.New(
			"lookup working directory must be a local absolute path",
		)
	}
	if !windows {
		return environment, nil
	}
	environment.values = make(map[string]string, len(values))
	for key, value := range values {
		key = strings.ToUpper(key)
		if _, exists := environment.values[key]; exists {
			return LookupEnvironment{}, errors.New("ambiguous Windows environment key")
		}
		environment.values[key] = value
	}
	return environment, nil
}

func (e LookupEnvironment) Value(key string) (string, bool) {
	if e.windows {
		key = strings.ToUpper(key)
	}
	value, present := e.values[key]
	return value, present
}

func (e LookupEnvironment) WorkingDirectory() string { return e.cwd }

// absolute preserves symlink and .. traversal semantics rather than cleaning
// them away. It refuses an empty path, a zero-value environment, and every form
// whose meaning depends on ambient drive state or names a remote or device path.
func (e LookupEnvironment) absolute(path string) (string, bool) {
	if e.cwd == "" || path == "" || strings.ContainsRune(path, 0) {
		return "", false
	}
	if e.localAbsolute(path) {
		return path, true
	}
	if e.rootedOrQualified(path) {
		return "", false
	}
	separator := e.separator()
	joined := strings.TrimRight(e.cwd, separator) + separator + e.withoutCurrentDirectory(path)
	if e.windows && !e.localAbsolute(joined) {
		return "", false
	}
	return joined, true
}

// withoutCurrentDirectory drops "." components from a relative path so that
// ./tools/docker and tools/docker name the same file. ".." stays, because
// removing it would change which symlink is followed. Separators repeated right
// after a dropped "." go with it, so .//tools/docker reads as ./tools/docker.
// A verbatim Windows directory takes every component literally, so nothing is
// dropped there.
func (e LookupEnvironment) withoutCurrentDirectory(path string) string {
	if e.windows && strings.HasPrefix(e.cwd, `\\?\`) {
		return path
	}
	var kept []string
	dropped := false
	for rest, done := path, false; !done; {
		part, separator := rest, ""
		if cut := strings.IndexFunc(rest, e.separatorRune); cut >= 0 {
			part, separator, rest = rest[:cut], rest[cut:cut+1], rest[cut+1:]
		} else {
			done = true
		}
		keep, nextDropped := keepPathComponent(part, dropped)
		dropped = nextDropped
		if keep {
			kept = append(kept, part, separator)
		}
	}
	return strings.Join(kept, "")
}

func keepPathComponent(part string, dropped bool) (bool, bool) {
	if part == "." || (part == "" && dropped) {
		return false, true
	}
	return true, false
}

func (e LookupEnvironment) inspectFile(ctx context.Context, path string) (lookupFile, error) {
	if err := ctx.Err(); err != nil {
		return lookupFile{}, err
	}
	inspect := e.inspect
	if inspect == nil {
		inspect = inspectLookupFile
	}
	observed, err := inspect(ctx, path)
	if canceled := ctx.Err(); canceled != nil {
		return lookupFile{}, canceled
	}
	return observed, err
}
