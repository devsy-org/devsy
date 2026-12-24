package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"slices"
)

type DesktopBuild struct {
	OS          string `yaml:"os"           json:"os"`
	GoOS        string `yaml:"go-os"        json:"go-os"`
	GoArch      string `yaml:"go-arch"      json:"go-arch"`
	BuilderArgs string `yaml:"builder-args" json:"builder-args"`
}

type desktopMatrix struct {
	Include []DesktopBuild `json:"include"`
}

func desktopBuilds(m *Manifest, event string) desktopMatrix {
	skipped := skippedRunners(m, event)
	return desktopMatrix{Include: slices.DeleteFunc(
		slices.Clone(m.Desktop),
		func(b DesktopBuild) bool { return slices.Contains(skipped, b.OS) },
	)}
}

func desktopMatrixCLI(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("desktop-matrix", flag.ContinueOnError)
	fs.SetOutput(stderr)
	event := fs.String("event", "", "GitHub event that started the run")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	m, err := LoadManifest()
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	out, err := json.Marshal(desktopBuilds(m, *event))
	if err != nil {
		_, _ = fmt.Fprintln(stderr, err)
		return 1
	}
	_, _ = fmt.Fprintf(stdout, "builds=%s\n", out)
	return 0
}
