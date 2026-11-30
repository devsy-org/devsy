package dependencies

import (
	"context"
	"errors"
	"io/fs"
	"slices"
	"strings"
	"unicode/utf16"
)

// windowsLookupMetadata is the native boundary of the Windows walk. Each open
// is either a validated native disk root or a single child of a pinned handle.
// Implementations must open the reparse point itself and never follow it, and
// stat must read the handle it is given, not the path the handle was opened by.
type windowsLookupMetadata interface {
	driveTarget(drive string) (string, error)
	open(request windowsLookupOpen) (uintptr, error)
	stat(handle uintptr) (info fs.FileInfo, reparse bool, err error)
	// finalPath names the object behind a handle in the DOS drive form, as the
	// volume spells it. It reads the handle, never a path.
	finalPath(handle uintptr) (string, error)
	close(handle uintptr)
}

// windowsWalk is the path to inspect. A path that contains an 8.3 short name
// also asks for the long spelling of the file that the last handle names.
type windowsWalk struct {
	drive     string
	parts     []string
	finalPath bool
}

// windowsLookupOpen asks for one child of a pinned parent. A zero parent means
// the volume root. The walk checks that each parent is a directory on the
// opened handle, so the request does not carry a directory flag.
type windowsLookupOpen struct {
	parent uintptr
	name   string
}

func inspectWindowsLookup(
	ctx context.Context,
	path string,
	metadata windowsLookupMetadata,
) (lookupFile, error) {
	if err := ctx.Err(); err != nil {
		return lookupFile{}, err
	}
	drive, parts, valid := windowsLookupPath(path)
	if !valid {
		return lookupFile{}, errLookupDeferred
	}
	handle, err := openWindowsVolume(ctx, drive, metadata)
	if err != nil {
		return lookupFile{}, err
	}
	walk := windowsWalk{
		drive: drive, parts: parts, finalPath: slices.ContainsFunc(parts, shortNameComponent),
	}
	observed, err := walkWindowsLookup(ctx, handle, walk, metadata)
	if err == nil && observed.resolved == "" {
		observed.resolved = drive + `\` + strings.Join(parts, `\`)
	}
	return observed, err
}

// openWindowsVolume opens the root of the local volume behind a drive letter. A
// volume that is not a native local disk, or a root that does not exist,
// defers the lookup.
func openWindowsVolume(
	ctx context.Context,
	drive string,
	metadata windowsLookupMetadata,
) (uintptr, error) {
	target, err := metadata.driveTarget(drive)
	if canceled := ctx.Err(); canceled != nil {
		return 0, canceled
	}
	if err != nil || !localWindowsVolume(target) {
		return 0, errLookupDeferred
	}
	handle, err := openWindowsLookup(ctx, windowsLookupOpen{
		name: target + `\`,
	}, metadata)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, errLookupDeferred
	}
	return handle, err
}

func walkWindowsLookup(
	ctx context.Context,
	handle uintptr,
	walk windowsWalk,
	metadata windowsLookupMetadata,
) (lookupFile, error) {
	defer func() { metadata.close(handle) }()
	parts := walk.parts
	for {
		info, reparse, err := statWindowsLookup(ctx, handle, metadata)
		if err != nil {
			return lookupFile{}, err
		}
		if reparse {
			return lookupFile{symlink: true}, errLookupDeferred
		}
		if len(parts) == 0 {
			long, err := longWindowsPath(ctx, handle, walk, metadata)
			if err != nil {
				return lookupFile{}, err
			}
			return lookupFile{info: info, resolved: long}, nil
		}
		if !info.IsDir() {
			return lookupFile{}, fs.ErrNotExist
		}
		next, err := openWindowsLookup(ctx, windowsLookupOpen{
			parent: handle, name: parts[0],
		}, metadata)
		if err != nil {
			return lookupFile{}, err
		}
		metadata.close(handle)
		handle, parts = next, parts[1:]
	}
}

// longWindowsPath returns the long spelling of the file behind the last handle,
// or "" for a path without a short name. It reads the spelling from that
// same handle, so that the
// launcher rules run on the real directory names. The long path has to be a
// drive path of the same drive with as many components as the given path, and
// every component that was not written as a short name has to match. Anything
// else, such as a hard link under another name, defers.
func longWindowsPath(
	ctx context.Context,
	handle uintptr,
	walk windowsWalk,
	metadata windowsLookupMetadata,
) (string, error) {
	if !walk.finalPath {
		return "", nil
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	final, err := metadata.finalPath(handle)
	if canceled := ctx.Err(); canceled != nil {
		return "", canceled
	}
	if err != nil {
		return "", errLookupDeferred
	}
	long, ok := verifiedLongWindowsPath(final, walk)
	if !ok {
		return "", errLookupDeferred
	}
	return long, nil
}

func verifiedLongWindowsPath(final string, walk windowsWalk) (string, bool) {
	path, found := strings.CutPrefix(final, `\\?\`)
	if !found {
		return "", false
	}
	drive, parts, valid := windowsLookupPath(path)
	if !valid || !strings.EqualFold(drive, walk.drive) || len(parts) != len(walk.parts) {
		return "", false
	}
	if !longComponentsMatch(walk.parts, parts) {
		return "", false
	}
	return drive + `\` + strings.Join(parts, `\`), true
}

// longComponentsMatch needs each given name to keep its spelling, and each
// short name to be replaced. A volume that cannot expand short names returns
// them as given, which would leave the short spelling hiding the directory.
func longComponentsMatch(given, long []string) bool {
	for i, part := range given {
		if shortNameComponent(part) == strings.EqualFold(part, long[i]) {
			return false
		}
	}
	return true
}

func openWindowsLookup(
	ctx context.Context,
	request windowsLookupOpen,
	metadata windowsLookupMetadata,
) (uintptr, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	handle, err := metadata.open(request)
	if canceled := ctx.Err(); canceled != nil {
		if err == nil {
			metadata.close(handle)
		}
		return 0, canceled
	}
	return handle, err
}

func statWindowsLookup(
	ctx context.Context,
	handle uintptr,
	metadata windowsLookupMetadata,
) (fs.FileInfo, bool, error) {
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	info, reparse, err := metadata.stat(handle)
	if canceled := ctx.Err(); canceled != nil {
		return nil, false, canceled
	}
	return info, reparse, err
}

const (
	maxWindowsLookupPath      = 32767
	maxWindowsLookupComponent = 255
)

// windowsLookupPath splits a local drive path into its drive and components.
// A trailing separator names a directory, so it never yields an executable.
func windowsLookupPath(path string) (string, []string, bool) {
	path = strings.ReplaceAll(path, "/", `\`)
	if len(path) < 3 || len(path) > maxWindowsLookupPath || path[1:3] != `:\` ||
		!asciiLetter(path[0]) {
		return "", nil, false
	}
	parts, ok := windowsLookupComponents(path[3:])
	if !ok || (len(parts) > 0 && strings.HasSuffix(path, `\`)) {
		return "", nil, false
	}
	return path[:2], parts, true
}

func windowsLookupComponents(rest string) ([]string, bool) {
	var parts []string
	for part := range strings.SplitSeq(rest, `\`) {
		if part == "" {
			continue
		}
		if !windowsLookupComponent(part) {
			return nil, false
		}
		parts = append(parts, part)
	}
	return parts, true
}

// windowsLookupComponent applies the platform path rules to one component. A
// colon would name an alternate data stream, so it is refused as well. An 8.3
// short name is allowed: the walk opens it like any other name, and the long
// spelling is read back from the final handle.
func windowsLookupComponent(part string) bool {
	return len(utf16.Encode([]rune(part))) <= maxWindowsLookupComponent &&
		!dotComponent(part) && !strings.Contains(part, ":") && !unsafeWindowsComponent(part)
}

// shortNameComponent reports a tilde followed by a digit, the form of every
// generated 8.3 name. A long name that merely looks like one takes the same path.
func shortNameComponent(part string) bool {
	for i := 0; i+1 < len(part); i++ {
		if part[i] == '~' && part[i+1] >= '0' && part[i+1] <= '9' {
			return true
		}
	}
	return false
}

// localWindowsVolume accepts only a volume of a local disk. Mapped drives,
// network redirectors and optical or virtual devices are refused.
func localWindowsVolume(target string) bool {
	const prefix = `\Device\HarddiskVolume`
	number, found := strings.CutPrefix(target, prefix)
	if !found || number == "" {
		return false
	}
	for _, value := range number {
		if value < '0' || value > '9' {
			return false
		}
	}
	return true
}
