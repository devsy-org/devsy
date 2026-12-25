package specbuild

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/devcontainer/jsoncdepth"
	"github.com/devsy-org/devsy/internal/pool/spawnpolicy"
	"github.com/tailscale/hujson"
)

const (
	fieldDevcontainerPath = "devcontainerPath"
	fieldExtends          = "extends"
)

type document = map[string]any

type loader struct {
	root       *os.Root
	readConfig func(string, int64) ([]byte, error)
	active     map[string]bool
	budget     int
}

// load refuses empty overrides of inherited runArgs, capAdd, securityOpt and mounts.
// Unlike the shared parser, load refuses duplicate keys in every object.
// Diamond inheritance is allowed within the document budget.
func load(workspace, name string) (document, error) {
	root, err := os.OpenRoot(workspace)
	if err != nil {
		return nil, refused(fieldDevcontainerPath)
	}
	defer func() { _ = root.Close() }()
	return (&loader{root: root}).load(name)
}

func (l *loader) load(name string) (document, error) {
	if name == "" {
		name = ".devcontainer/devcontainer.json"
	}
	l.active, l.budget = make(map[string]bool), 32
	loaded, err := l.read(".", name, fieldDevcontainerPath)
	if err != nil {
		return nil, err
	}
	return loaded.document()
}

func (l *loader) read(dir, name, field string) (loadedConfig, error) {
	rel, ok := l.localPath(dir, name)
	if !ok || l.active[rel] || len(l.active) >= 8 || l.budget == 0 {
		return loadedConfig{}, refused(field)
	}
	l.budget--
	l.active[rel] = true
	defer delete(l.active, rel)
	data, err := l.decode(rel, field)
	if err != nil {
		return loadedConfig{}, err
	}
	child, err := decodeLoaded(data)
	if err != nil {
		return loadedConfig{}, err
	}
	return l.inherit(child, filepath.Dir(filepath.Join(dir, name)))
}

func (l *loader) inherit(child loadedConfig, dir string) (loadedConfig, error) {
	if child.conf.Extends.IsEmpty() {
		return child, nil
	}
	var merged loadedConfig
	for _, ref := range child.conf.Extends {
		parent, err := l.read(dir, ref, fieldExtends)
		if err != nil {
			return loadedConfig{}, err
		}
		merged, err = mergeLoaded(merged, parent)
		if err != nil {
			return loadedConfig{}, err
		}
	}
	return mergeLoaded(merged, child)
}

func (l *loader) localPath(dir, name string) (string, bool) {
	if filepath.IsAbs(name) || strings.ContainsAny(name, ":\\$\x00") ||
		!slices.Contains([]string{".json", ".jsonc"}, filepath.Ext(name)) {
		return "", false
	}
	rel := filepath.Join(dir, name)
	if l.root == nil {
		return rel, filepath.IsLocal(rel)
	}
	abs, err := filepath.EvalSymlinks(filepath.Join(l.root.Name(), rel))
	if err != nil {
		return "", false
	}
	rel, err = filepath.Rel(l.root.Name(), abs)
	return rel, err == nil && filepath.IsLocal(rel)
}

func (l *loader) decode(rel, field string) ([]byte, error) {
	const limit = 1 << 20
	read := l.readConfig
	if read == nil {
		read = l.readRoot
	}
	data, err := read(rel, limit)
	if err != nil || len(data) > limit {
		return nil, refused(field)
	}
	return decodeDocument(data, field)
}

func (l *loader) readRoot(rel string, limit int64) ([]byte, error) {
	file, err := l.root.OpenFile(rel, documentOpenFlags, 0)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, os.ErrInvalid
	}
	return io.ReadAll(io.LimitReader(file, limit+1))
}

func decodeDocument(data []byte, field string) ([]byte, error) {
	if jsoncdepth.Check(data, jsoncdepth.DefaultMaxDepth) != nil {
		return nil, &spawnpolicy.Refusal{Reason: spawnpolicy.ReasonConfigDepth, Field: field}
	}
	normalized, err := hujson.Standardize(data)
	if err != nil {
		return nil, refused(field)
	}
	if err := checkUniqueKeys(normalized, field); err != nil {
		return nil, err
	}
	var doc document
	if json.Unmarshal(normalized, &doc) != nil || doc == nil {
		return nil, refused(field)
	}
	if err := spawnpolicy.CheckRaw(doc); err != nil {
		return nil, err
	}
	return normalized, nil
}

func refused(field string) error {
	return &spawnpolicy.Refusal{Reason: spawnpolicy.ReasonConfig, Field: field}
}

func decode(value, out any, field string) error {
	data, err := json.Marshal(value)
	if err != nil || json.Unmarshal(data, out) != nil {
		return refused(field)
	}
	return nil
}
