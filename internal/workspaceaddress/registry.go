package workspaceaddress

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/gofrs/flock"
)

const (
	recordsDirName   = "workspaces"
	registryLockName = "registry.lock"
	maxLabelLength   = 63
)

var dnsLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

type Record struct {
	Name         string `json:"name"`
	Context      string `json:"context"`
	Workspace    string `json:"workspace"`
	FallbackPort int    `json:"fallbackPort"`
}

func (r Record) belongsTo(contextName, workspaceID string) bool {
	return r.Context == contextName && r.Workspace == workspaceID
}

type Registry struct {
	dir string
}

func Open() (Registry, error) {
	state, err := config.DefaultPathManager().StateDir()
	if err != nil {
		return Registry{}, fmt.Errorf("locate state directory: %w", err)
	}
	return Registry{dir: filepath.Join(state, "addresses")}, nil
}

func (r Registry) Register(
	ctx context.Context,
	contextName, workspaceID string,
) (Record, error) {
	var record Record
	err := r.locked(func() error {
		records, err := r.List()
		if err != nil {
			return err
		}
		record, err = claim(ctx, records, contextName, workspaceID)
		if err != nil {
			return err
		}
		return r.save(record)
	})
	return record, err
}

func claim(
	ctx context.Context,
	records []Record,
	contextName, workspaceID string,
) (Record, error) {
	taken := make(map[string]bool, len(records))
	for _, record := range records {
		if record.belongsTo(contextName, workspaceID) {
			return record, nil
		}
		taken[record.Name] = true
	}
	name, ok := hostName(taken, contextName, workspaceID)
	if !ok {
		return Record{}, fmt.Errorf("workspace %q has no usable host name", workspaceID)
	}
	port, err := freeLoopbackPort(ctx)
	if err != nil {
		return Record{}, err
	}
	return Record{Name: name, Context: contextName, Workspace: workspaceID, FallbackPort: port}, nil
}

func hostName(taken map[string]bool, contextName, workspaceID string) (string, bool) {
	base := strings.ToLower(workspaceID)
	digest := sha256.Sum256([]byte(contextName + "/" + workspaceID))
	suffix := "-" + hex.EncodeToString(digest[:4])
	short := strings.TrimRight(base[:min(len(base), maxLabelLength-len(suffix))], "-")
	for _, name := range []string{base, base + "-" + strings.ToLower(contextName), short + suffix} {
		if !taken[name] && dnsLabel.MatchString(name) {
			return name, true
		}
	}
	return "", false
}

func freeLoopbackPort(ctx context.Context) (int, error) {
	listener, err := listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		return 0, fmt.Errorf("reserve a loopback port: %w", err)
	}
	defer func() { _ = listener.Close() }()
	address, ok := listener.Addr().(*net.TCPAddr)
	if !ok {
		return 0, fmt.Errorf("unexpected listener address %s", listener.Addr())
	}
	return address.Port, nil
}

func listen(ctx context.Context, network, address string) (net.Listener, error) {
	return (&net.ListenConfig{}).Listen(ctx, network, address)
}

func (r Registry) Remove(contextName, workspaceID string) error {
	if _, err := os.Stat(r.recordsDir()); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return r.locked(func() error {
		records, err := r.List()
		if err != nil {
			return err
		}
		for _, record := range records {
			if !record.belongsTo(contextName, workspaceID) {
				continue
			}
			if err := os.Remove(r.recordPath(record.Name)); err != nil {
				return fmt.Errorf("remove workspace address: %w", err)
			}
		}
		return nil
	})
}

func (r Registry) Lookup(name string) (Record, bool) {
	if !dnsLabel.MatchString(name) {
		return Record{}, false
	}
	var record Record
	if err := readJSON(r.recordPath(name), &record); err != nil {
		return Record{}, false
	}
	return record, record.Name == name
}

func (r Registry) List() ([]Record, error) {
	entries, err := os.ReadDir(r.recordsDir())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("list workspace addresses: %w", err)
	}
	records := make([]Record, 0, len(entries))
	for _, entry := range entries {
		name, isRecord := strings.CutSuffix(entry.Name(), ".json")
		if record, ok := r.Lookup(name); isRecord && ok {
			records = append(records, record)
		}
	}
	slices.SortFunc(records, func(a, b Record) int { return strings.Compare(a.Name, b.Name) })
	return records, nil
}

func (r Registry) save(record Record) error {
	return writeJSON(r.recordPath(record.Name), record)
}

func (r Registry) locked(run func() error) error {
	if err := os.MkdirAll(r.recordsDir(), 0o700); err != nil {
		return fmt.Errorf("create address directory: %w", err)
	}
	if err := os.Chmod(r.dir, 0o700); err != nil { // #nosec G302 -- a directory needs the x bit
		return fmt.Errorf("protect address directory: %w", err)
	}
	lock := flock.New(filepath.Join(r.dir, registryLockName))
	if err := lock.Lock(); err != nil {
		return fmt.Errorf("lock workspace addresses: %w", err)
	}
	defer func() { _ = lock.Unlock() }()
	return run()
}

func (r Registry) recordsDir() string { return filepath.Join(r.dir, recordsDirName) }

func (r Registry) recordPath(name string) string {
	return filepath.Join(r.recordsDir(), name+".json")
}

func readJSON(path string, target any) error {
	data, err := os.ReadFile(path) // #nosec G304 -- path under the devsy state directory
	if err != nil {
		return err
	}
	return json.Unmarshal(data, target)
}

func writeJSON(path string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return fmt.Errorf("encode %s: %w", filepath.Base(path), err)
	}
	temporary, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return fmt.Errorf("create %s: %w", filepath.Base(path), err)
	}
	defer func() { _ = os.Remove(temporary.Name()) }()
	_, writeErr := temporary.Write(data)
	if err := errors.Join(writeErr, temporary.Close()); err != nil {
		return fmt.Errorf("write %s: %w", filepath.Base(path), err)
	}
	return os.Rename(temporary.Name(), path)
}
