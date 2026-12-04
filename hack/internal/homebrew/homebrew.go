package homebrew

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"text/template"
)

// FileSHA256 computes the lowercase hex SHA-256 digest of the file at path.
func FileSHA256(path string) (string, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- release tooling reads local build artifacts.
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// RenderTemplate parses and executes tmplSrc with data, returning the rendered text.
func RenderTemplate(name, tmplSrc string, data any) (string, error) {
	tmpl, err := template.New(name).Parse(tmplSrc)
	if err != nil {
		return "", fmt.Errorf("parse template: %w", err)
	}
	var sb strings.Builder
	if err := tmpl.Execute(&sb, data); err != nil {
		return "", fmt.Errorf("render template: %w", err)
	}
	return sb.String(), nil
}

// WritePublicFile writes rendered public release metadata (formula or cask) to outPath.
func WritePublicFile(outPath, content string) error {
	// #nosec G306 -- generated Homebrew formula/cask is public.
	return os.WriteFile(outPath, []byte(content), 0o644)
}
