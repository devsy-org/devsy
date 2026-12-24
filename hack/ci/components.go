package main

import (
	_ "embed"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"
)

//go:embed components.yaml
var embeddedComponents []byte

var errInvalidComponents = errors.New("invalid components manifest")

type Component struct {
	Jobs     []string `yaml:"jobs"`
	Paths    []string `yaml:"paths"`
	Packages []string `yaml:"packages"`
}

type Components struct {
	FullRun    []string             `yaml:"full_run"`
	Components map[string]Component `yaml:"components"`
}

func LoadComponents() (*Components, error) {
	return parseComponents(embeddedComponents)
}

func parseComponents(data []byte) (*Components, error) {
	var c Components
	dec := yaml.NewDecoder(strings.NewReader(string(data)))
	dec.KnownFields(true)
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("parse components manifest: %w", err)
	}
	if err := c.validate(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Components) names() []string {
	return slices.Sorted(maps.Keys(c.Components))
}

func (c *Components) outputForJob(job string) (string, bool) {
	for name, component := range c.Components {
		if slices.Contains(component.Jobs, job) {
			return name, true
		}
	}
	return "", false
}

func (c *Components) validate() error {
	if _, ok := c.Components[goOutput]; !ok {
		return fmt.Errorf("%w: the %q component is required", errInvalidComponents, goOutput)
	}
	if err := validateGlobs(c.FullRun); err != nil {
		return err
	}
	jobs := map[string]bool{}
	for _, name := range c.names() {
		if err := c.Components[name].validate(name, jobs); err != nil {
			return err
		}
	}
	return nil
}

func (c Component) validate(name string, seen map[string]bool) error {
	if len(c.Jobs) == 0 || len(c.Paths)+len(c.Packages) == 0 {
		return fmt.Errorf("%w: %q needs jobs and paths or packages", errInvalidComponents, name)
	}
	for _, job := range c.Jobs {
		if seen[job] {
			return fmt.Errorf("%w: job %q is listed twice", errInvalidComponents, job)
		}
		seen[job] = true
	}
	return validateGlobs(c.Paths)
}
