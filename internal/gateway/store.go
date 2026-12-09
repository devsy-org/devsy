package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/devsy-org/devsy/internal/atomicfile"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/gofrs/flock"
)

const (
	policyFileName  = "policy.json"
	lockFileName    = "policy.lock"
	workerLockName  = "worker-state.lock"
	hostKeyFileName = "host_ed25519"
	workerFileName  = "worker.json"
	controlFileName = "ctl.sock"

	lockPollInterval = 25 * time.Millisecond
	lockTimeout      = 10 * time.Second
	fileMode         = 0o600
)

// atomicWrite is replaced in tests to inject a failure after the rename.
var atomicWrite = atomicfile.Write

// ErrNoPolicy is returned by Load when nothing has been configured yet.
var ErrNoPolicy = errors.New("gateway is not configured")

// Store owns the private gateway directory: the policy file, the host key,
// the worker state and the control socket.
type Store struct {
	dir string
}

// Open prepares dir as an owner-only directory and returns a Store for it.
func Open(dir string) (*Store, error) {
	if err := prepareDir(dir); err != nil {
		return nil, fmt.Errorf("prepare gateway directory: %w", err)
	}

	return &Store{dir: dir}, nil
}

// OpenDefault opens the gateway directory of the selected Devsy home.
func OpenDefault() (*Store, error) {
	dir, err := config.GatewayDir(config.DefaultPathManager())
	if err != nil {
		return nil, fmt.Errorf("resolve gateway directory: %w", err)
	}

	return Open(dir)
}

// Dir is the private directory path.
func (s *Store) Dir() string { return s.dir }

// ControlPath is the owner-only control socket path inside the directory.
func (s *Store) ControlPath() string { return filepath.Join(s.dir, controlFileName) }

// Lock takes the cross-process policy lock. The returned function releases it.
func (s *Store) Lock(ctx context.Context) (func(), error) {
	return lockFile(ctx, s.path(lockFileName), "gateway policy")
}

func lockFile(ctx context.Context, path, what string) (func(), error) {
	ctx, cancel := context.WithTimeout(ctx, lockTimeout)
	defer cancel()
	fl := flock.New(path)
	ok, err := fl.TryLockContext(ctx, lockPollInterval)
	if err != nil {
		return nil, fmt.Errorf("lock %s: %w", what, err)
	}
	if !ok {
		return nil, fmt.Errorf("%s is locked by another process", what)
	}

	return func() { _ = fl.Unlock() }, nil
}

// Load reads and validates the policy. It returns ErrNoPolicy when no policy
// file exists yet.
func (s *Store) Load() (*Policy, error) {
	data, err := readPrivateFile(s.path(policyFileName), MaxPolicyBytes)
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrNoPolicy
	}
	if err != nil {
		return nil, fmt.Errorf("read gateway policy: %w", err)
	}

	return decodePolicy(data)
}

func decodePolicy(data []byte) (*Policy, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	var p Policy
	if err := dec.Decode(&p); err != nil {
		return nil, fmt.Errorf("decode gateway policy: %w", err)
	}
	// More reports false before a stray closing bracket, so require EOF.
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("decode gateway policy: trailing data")
	}
	if err := p.Validate(); err != nil {
		return nil, fmt.Errorf("invalid gateway policy: %w", err)
	}

	return &p, nil
}

// Update applies fn to the current policy under the cross-process lock and
// writes the result atomically. fn returns false when nothing changed, which
// skips the write. The result is either committed or not. A nil error means
// the returned policy is the one in the file, even when a step after the
// rename failed (that is logged). A non-nil error means the stored policy is
// unchanged.
func (s *Store) Update(ctx context.Context, fn func(*Policy) (bool, error)) (*Policy, error) {
	unlock, err := s.Lock(ctx)
	if err != nil {
		return nil, err
	}
	defer unlock()

	return s.updateLocked(fn)
}

// UpdateLocked is Update for callers that already hold the lock.
func (s *Store) UpdateLocked(fn func(*Policy) (bool, error)) (*Policy, error) {
	return s.updateLocked(fn)
}

func (s *Store) updateLocked(fn func(*Policy) (bool, error)) (*Policy, error) {
	current, err := s.loadOrInit()
	if err != nil {
		return nil, err
	}
	next := current.Clone()
	changed, err := fn(next)
	if err != nil {
		return nil, err
	}
	if !changed {
		return current, nil
	}
	if err := s.write(next); err != nil {
		return nil, err
	}

	return next, nil
}

func (s *Store) loadOrInit() (*Policy, error) {
	p, err := s.Load()
	if errors.Is(err, ErrNoPolicy) {
		return NewPolicy()
	}

	return p, err
}

func (s *Store) write(p *Policy) error {
	if err := p.Validate(); err != nil {
		return fmt.Errorf("refusing to write invalid gateway policy: %w", err)
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return fmt.Errorf("encode gateway policy: %w", err)
	}
	data = append(data, '\n')
	if len(data) > MaxPolicyBytes {
		return fmt.Errorf("gateway policy would exceed %d bytes", MaxPolicyBytes)
	}

	return s.commitPolicy(data)
}

// commitPolicy writes the policy file. Once the rename replaced it the policy
// is committed: a later directory sync or permission step that fails is logged
// and not returned, so the caller never rolls back state the file already
// holds. Load checks the file's permissions again on the next read.
func (s *Store) commitPolicy(data []byte) error {
	err := s.writePrivate(policyFileName, data)
	if pc, ok := errors.AsType[*atomicfile.PostCommitError](err); ok {
		log.Warnf("gateway policy was written but a follow-up step failed: %v", pc)

		return nil
	}

	return err
}

// writePrivate replaces name atomically and then checks it is private. A
// failure after the rename is a *atomicfile.PostCommitError: the new content
// is already on disk.
func (s *Store) writePrivate(name string, data []byte) error {
	path := s.path(name)
	if err := rejectSymlink(path); err != nil {
		return err
	}
	if err := atomicWrite(path, data, fileMode); err != nil {
		return fmt.Errorf("write %s: %w", name, err)
	}
	if err := secureFile(path); err != nil {
		return &atomicfile.PostCommitError{Err: fmt.Errorf("secure %s: %w", name, err)}
	}

	return nil
}

// readPrivateFile reads a regular file inside the private directory. It
// refuses symlinks and files over limit bytes.
func readPrivateFile(path string, limit int64) ([]byte, error) {
	if err := secureFile(path); err != nil {
		return nil, err
	}
	f, err := openNoFollow(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() > limit {
		return nil, fmt.Errorf("%s exceeds %d bytes", filepath.Base(path), limit)
	}

	return io.ReadAll(io.LimitReader(f, limit+1))
}

// lstatRegular returns the file info of path and refuses symlinks and any
// other file that is not a regular file.
func lstatRegular(path string) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("%s is a symbolic link", filepath.Base(path))
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", filepath.Base(path))
	}

	return info, nil
}

func rejectSymlink(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return fmt.Errorf("%s is a symbolic link", filepath.Base(path))
	}

	return nil
}

func (s *Store) path(name string) string { return filepath.Join(s.dir, name) }
