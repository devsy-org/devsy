package homebrew

import (
	"crypto/sha256"
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"strings"
	"text/template"
)

// CLIConfig describes the flags and renderer for a Homebrew manifest generator CLI.
type CLIConfig struct {
	DirFlag    string
	DirUsage   string
	OutputDesc string
	Usage      string
	Render     func(dir, repo, tag string) (string, error)
}

// RunCLI parses standard generator flags, renders the Homebrew manifest, and writes it to disk.
func RunCLI(cfg CLIConfig) {
	dir := flag.String(cfg.DirFlag, "", cfg.DirUsage)
	repo := flag.String("repo", "", "owner/repo the release assets are published under")
	tag := flag.String("tag", "", "release tag (e.g. v1.2.3)")
	out := flag.String("out", "", "path to write the generated "+cfg.OutputDesc)
	flag.Parse()

	if *dir == "" || *repo == "" || *tag == "" || *out == "" {
		fmt.Fprintln(os.Stderr, cfg.Usage)
		os.Exit(2)
	}

	content, err := cfg.Render(*dir, *repo, *tag)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	if err := WritePublicFile(*out, content); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("wrote %s\n", *out)
}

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
