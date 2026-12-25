// Command checkpublished checks the published error-code inventory against a Git base.
package main

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/devsy-org/devsy/signals/tools/internal/registry"
)

const (
	schemaDir     = "schema"
	inventoryPath = schemaDir + "/errors.published.yaml"
	registryPath  = schemaDir + "/errors.yaml"

	modeTree       = "040000"
	modeFile       = "100644"
	modeExecutable = "100755"
	modeSymlink    = "120000"
)

func main() {
	base := flag.String("base", "", "Git base ref to compare with")
	require := flag.Bool("require-base", false, "fail instead of skipping when the base is empty")
	flag.Parse()
	skip, err := decideBase(*base, *require)
	if err == nil && !skip {
		err = run(context.Background(), "..", *base)
	}
	if skip {
		fmt.Fprintln(os.Stderr, "checkpublished: no previous commit to compare with")
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "checkpublished:", err)
		os.Exit(1)
	}
}

const zeroSHA = "0000000000000000000000000000000000000000"

// decideBase reports whether the check has nothing to compare with. A push
// to a new branch has an empty or all-zero before sha. A pull request always
// has a base, so with requireBase an empty one is an error, not a skip.
func decideBase(base string, requireBase bool) (bool, error) {
	if base == "" && requireBase {
		return false, errors.New("-require-base is set but the base sha is empty")
	}
	return base == "" || base == zeroSHA, nil
}

func run(ctx context.Context, root, base string) error {
	if base == "" || strings.HasPrefix(base, "-") {
		return errors.New("-base must name a Git ref or commit")
	}
	path, err := baselinePath(ctx, root, base)
	if err != nil || path == "" {
		return err
	}
	previous, err := baseBlob(ctx, root, base, path)
	if err != nil {
		return err
	}
	baseline, err := loadBaseline(path, previous)
	if err != nil {
		return fmt.Errorf("base %s: %w", path, err)
	}
	if !baseline.HasClassExits() {
		fmt.Fprintln(
			os.Stderr,
			"checkpublished: base inventory has no class exits; not comparing them",
		)
	}
	return checkCurrent(root, baseline)
}

// baseBlob reads the base file. An oversized one cannot be fixed by the change
// under check, so the error says what a maintainer has to do.
func baseBlob(ctx context.Context, root, base, path string) ([]byte, error) {
	data, err := gitBlob(ctx, root, base+":./"+path)
	if errors.Is(err, registry.ErrTooLarge) {
		return nil, fmt.Errorf(
			"%w: a maintainer commit must also shrink the file below %d bytes",
			err, registry.MaxFileBytes,
		)
	}
	return data, err
}

func baselinePath(ctx context.Context, root, base string) (string, error) {
	dir, err := treeModes(ctx, root, base, schemaDir)
	if err != nil || len(dir) == 0 {
		return "", err
	}
	if err := checkMode(schemaDir, dir[schemaDir], modeTree); err != nil {
		return "", err
	}
	files, err := treeModes(ctx, root, base, inventoryPath, registryPath)
	if err != nil {
		return "", err
	}
	return firstBaselineFile(files)
}

// firstBaselineFile validates every schema file at base, not only the one
// used, so a link cannot hide behind a valid sibling.
func firstBaselineFile(files map[string]string) (string, error) {
	found := ""
	for _, path := range []string{inventoryPath, registryPath} {
		mode, ok := files[path]
		if !ok {
			continue
		}
		if err := checkMode(path, mode, modeFile, modeExecutable); err != nil {
			return "", err
		}
		found = cmp.Or(found, path)
	}
	return found, nil
}

// treeModes maps each listed path that exists at base to its Git mode. Git
// lists a path itself and never follows a symlink, so a link is reported
// instead of being traversed.
func treeModes(ctx context.Context, root, base string, paths ...string) (map[string]string, error) {
	args := append([]string{"ls-tree", "--full-tree", base, "--"}, paths...)
	out, err := git(ctx, root, args...)
	if err != nil {
		return nil, err
	}
	modes := map[string]string{}
	for line := range strings.SplitSeq(strings.TrimSpace(out), "\n") {
		meta, path, ok := strings.Cut(line, "\t")
		if fields := strings.Fields(meta); ok && len(fields) > 0 {
			modes[path] = fields[0]
		}
	}
	return modes, nil
}

func checkMode(path, mode string, allowed ...string) error {
	switch {
	case slices.Contains(allowed, mode):
		return nil
	case mode == modeSymlink:
		return fmt.Errorf("base %s is a symlink; it must not be one", path)
	default:
		return fmt.Errorf("base %s has unsupported Git mode %s", path, mode)
	}
}

func loadBaseline(path string, data []byte) (registry.Inventory, error) {
	if path == inventoryPath {
		return registry.LoadInventory(bytes.NewReader(data))
	}
	f, err := registry.Parse(data)
	if err != nil {
		return registry.Inventory{}, err
	}
	return registry.InventoryFromRegistry(f), nil
}

func checkCurrent(root string, base registry.Inventory) error {
	if err := rejectSymlinks(root, schemaDir, inventoryPath, registryPath); err != nil {
		return err
	}
	data, err := readInRoot(root, inventoryPath)
	if err != nil {
		return err
	}
	current, err := registry.LoadInventory(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("current inventory: %w", err)
	}
	if !current.HasClassExits() {
		return errors.New("current inventory must record class exits")
	}
	if err := registry.CheckAppendOnly(base, current); err != nil {
		return err
	}
	data, err = readInRoot(root, registryPath)
	if err != nil {
		return err
	}
	f, err := registry.Parse(data)
	if err != nil {
		return fmt.Errorf("current registry: %w", err)
	}
	return registry.CheckInventory(f, current)
}

// readInRoot reads path without leaving root; os.OpenInRoot is the second
// guard behind rejectSymlinks.
func readInRoot(root, path string) ([]byte, error) {
	file, err := os.OpenInRoot(root, path)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", path, err)
	}
	data, err := registry.ReadLimited(file, path)
	if err := errors.Join(err, file.Close()); err != nil {
		return nil, err
	}
	return data, nil
}

func rejectSymlinks(root string, paths ...string) error {
	for _, path := range paths {
		info, err := os.Lstat(filepath.Join(root, path))
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("inspect %s: %w", path, err)
		}
		if info.Mode()&fs.ModeSymlink != 0 {
			return fmt.Errorf("%s is a symlink; it must not be one", path)
		}
	}
	return nil
}

func git(ctx context.Context, root string, args ...string) (string, error) {
	//nolint:gosec // Git gets fixed subcommands and a base argument that cannot be an option.
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Dir = root
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("git %s: %w", args[0], err)
	}
	return string(out), nil
}

// gitBlob returns one Git object, reading at most the registry file limit. It
// kills Git when the blob is larger, so a huge historical file is not buffered.
func gitBlob(ctx context.Context, root, object string) ([]byte, error) {
	//nolint:gosec // Git gets a fixed subcommand and an object name that cannot be an option.
	cmd := exec.CommandContext(ctx, "git", "show", object)
	cmd.Dir = root
	cmd.Stderr = os.Stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("git show: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("git show: %w", err)
	}
	data, readErr := registry.ReadLimited(stdout, object)
	if readErr != nil {
		_ = cmd.Process.Kill()
	}
	if err := cmd.Wait(); err != nil && readErr == nil {
		return nil, fmt.Errorf("git show: %w", waitError(ctx, err))
	}
	return data, readErr
}

// waitError replaces a SIGKILL death with the context error once the context
// is done: exec kills Git on cancellation, and "signal: killed" hides the
// cause. Any other Git failure keeps its own error. syscall.WaitStatus and
// SIGKILL exist on every platform this module builds for.
func waitError(ctx context.Context, err error) error {
	var exit *exec.ExitError
	if ctxErr := ctx.Err(); ctxErr != nil && errors.As(err, &exit) {
		status, ok := exit.Sys().(syscall.WaitStatus)
		if ok && status.Signaled() && status.Signal() == syscall.SIGKILL {
			return fmt.Errorf("git was stopped: %w", ctxErr)
		}
	}
	return err
}
