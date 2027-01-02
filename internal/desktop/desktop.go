package desktop

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
)

const (
	FeatureID    = "devsy:desktop"
	Port         = 14500
	AddressName  = "desktop"
	PasswordFile = "$HOME/.devsy-desktop/password" // #nosec G101 -- a path, not a secret.
	Command      = "/usr/local/bin/devsy-desktop"

	root = "feature"
)

//go:embed feature
var files embed.FS

func WithFeature(raw string) (string, error) {
	features := map[string]any{}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &features); err != nil {
			return "", fmt.Errorf("parse features: %w", err)
		}
	}
	if features == nil {
		features = map[string]any{}
	}
	if _, ok := features[FeatureID]; !ok {
		features[FeatureID] = map[string]any{}
	}
	out, err := json.Marshal(features)
	if err != nil {
		return "", err
	}
	return string(out), nil
}

func Extract(parent string) (string, error) {
	contents, err := readFeature()
	if err != nil {
		return "", err
	}
	names := slices.Sorted(maps.Keys(contents))
	folder := filepath.Join(parent, "devsy-desktop-"+digest(contents))
	// #nosec G301 -- the feature holds no secrets and is read by the image build.
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return "", err
	}
	for _, name := range names {
		// #nosec G306 -- install scripts must be executable.
		if err := os.WriteFile(filepath.Join(folder, name), contents[name], 0o755); err != nil {
			return "", err
		}
	}
	return folder, nil
}

func Digest() (string, error) {
	contents, err := readFeature()
	if err != nil {
		return "", err
	}
	return digest(contents), nil
}

func digest(contents map[string][]byte) string {
	sum := sha256.New()
	for _, name := range slices.Sorted(maps.Keys(contents)) {
		_, _ = fmt.Fprintf(sum, "%s\x00%d\x00", name, len(contents[name]))
		_, _ = sum.Write(contents[name])
	}
	return hex.EncodeToString(sum.Sum(nil))[:16]
}

func readFeature() (map[string][]byte, error) {
	entries, err := fs.ReadDir(files, root)
	if err != nil {
		return nil, err
	}
	contents := map[string][]byte{}
	for _, entry := range entries {
		data, err := files.ReadFile(path.Join(root, entry.Name()))
		if err != nil {
			return nil, err
		}
		contents[entry.Name()] = data
	}
	return contents, nil
}
