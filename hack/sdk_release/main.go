package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

var versionPattern = regexp.MustCompile(`^[01]\.(0|[1-9]\d*)\.(0|[1-9]\d*)$`)

type manifest struct {
	path    string
	pattern *regexp.Regexp
}

var manifests = []manifest{
	{
		path:    "sdk/typescript/package.json",
		pattern: regexp.MustCompile(`(?m)^( {2}"version": ")[^"]*(")`),
	},
	{
		path:    "sdk/python/pyproject.toml",
		pattern: regexp.MustCompile(`(?m)^(version = ")[^"]*(")`),
	},
}

func stamp(root, version string) error {
	if !versionPattern.MatchString(version) {
		return fmt.Errorf(
			"version %q: use MAJOR.MINOR.PATCH with a major version of 0 or 1", version,
		)
	}
	for _, m := range manifests {
		if err := m.stamp(root, version); err != nil {
			return err
		}
	}
	return nil
}

func (m manifest) stamp(root, version string) error {
	path := filepath.Join(root, m.path)
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return err
	}
	if len(m.pattern.FindAll(data, -1)) != 1 {
		return fmt.Errorf("%s: expected one version line", m.path)
	}
	stamped := m.pattern.ReplaceAll(data, []byte("${1}"+version+"${2}"))
	return os.WriteFile(path, stamped, 0o600)
}

func resolve(root, version string) (string, error) {
	if version != "" {
		return version, nil
	}
	data, err := os.ReadFile(filepath.Join(filepath.Clean(root), "sdk", "VERSION"))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(data)), nil
}

func run(args []string, out io.Writer) error {
	flags := flag.NewFlagSet("sdk_release", flag.ContinueOnError)
	version := flags.String("version", "", "SDK version to write, default sdk/VERSION")
	root := flags.String("root", ".", "repository root")
	if err := flags.Parse(args); err != nil {
		return err
	}
	resolved, err := resolve(*root, *version)
	if err != nil {
		return err
	}
	if err := stamp(*root, resolved); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, resolved)
	return err
}

func main() {
	if err := run(os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
