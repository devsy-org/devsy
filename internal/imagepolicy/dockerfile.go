package imagepolicy

import (
	"strconv"
	"strings"

	"github.com/moby/buildkit/frontend/dockerfile/instructions"
	"github.com/moby/buildkit/frontend/dockerfile/linter"
	"github.com/moby/buildkit/frontend/dockerfile/parser"
	"github.com/moby/buildkit/frontend/dockerfile/shell"
)

const scratch = "scratch"

// Dockerfile checks every image a Dockerfile takes files from: the base of each
// stage, COPY --from, RUN --mount and the syntax frontend.
func (p Policy) Dockerfile(content []byte, buildArgs map[string]string) error {
	if len(p) == 0 {
		return nil
	}
	if _, ok := buildArgs["BUILDKIT_SYNTAX"]; ok {
		return Refuse("the BUILDKIT_SYNTAX build argument replaces the builder")
	}
	if err := p.frontend(content); err != nil {
		return err
	}
	parsed, err := parser.Parse(strings.NewReader(string(content)))
	if err != nil {
		return Refuse("the Dockerfile cannot be read: %v", err)
	}
	stages, metaArgs, err := instructions.Parse(
		parsed.AST, linter.New(&linter.Config{SkipAll: true}))
	if err != nil {
		return Refuse("the Dockerfile cannot be read: %v", err)
	}
	walk := walker{
		policy: p, lexer: shell.NewLex(parsed.EscapeToken),
		names: map[string]bool{},
	}
	walk.declare(metaArgs, buildArgs)
	return walk.stages(stages)
}

type walker struct {
	policy Policy
	lexer  *shell.Lex
	args   []string
	names  map[string]bool
}

func (w *walker) stages(stages []instructions.Stage) error {
	for index, stage := range stages {
		if err := w.stage(stage); err != nil {
			return err
		}
		if stage.Name != "" {
			w.names[strings.ToLower(stage.Name)] = true
		}
		w.names[strconv.Itoa(index)] = true
	}
	return nil
}

// frontend checks a syntax directive. Docker's own frontends are always
// allowed, because Devsy adds one itself when it installs features.
func (p Policy) frontend(content []byte) error {
	syntax, _, _, ok := parser.DetectSyntax(content)
	if !ok {
		return nil
	}
	name, _, _ := strings.Cut(syntax, "@")
	name, _, _ = strings.Cut(name, ":")
	if normalize(name) == "docker.io/docker/dockerfile" {
		return nil
	}
	return p.Check(syntax)
}

func (w *walker) declare(metaArgs []instructions.ArgCommand, buildArgs map[string]string) {
	for _, command := range metaArgs {
		for _, arg := range command.Args {
			value, given := buildArgs[arg.Key]
			if !given && arg.Value != nil {
				value, given = w.expand(*arg.Value), true
			}
			if given {
				w.args = append(w.args, arg.Key+"="+value)
			}
		}
	}
}

// expand leaves a value it cannot resolve empty or with its variables, which
// Check then refuses.
func (w *walker) expand(value string) string {
	result, _, err := w.lexer.ProcessWord(value, shell.EnvsFromSlice(w.args))
	if err != nil {
		return ""
	}
	return result
}

func (w *walker) stage(stage instructions.Stage) error {
	if err := w.source(w.expand(stage.BaseName)); err != nil {
		return err
	}
	for _, command := range stage.Commands {
		if err := w.command(command); err != nil {
			return err
		}
	}
	return nil
}

func (w *walker) command(command instructions.Command) error {
	switch typed := command.(type) {
	case *instructions.CopyCommand:
		if typed.From == "" {
			return nil
		}
		return w.source(typed.From)
	case *instructions.RunCommand:
		return w.mounts(typed)
	case *instructions.OnbuildCommand:
		if strings.Contains(typed.Expression, "from=") {
			return Refuse("ONBUILD with another image cannot be checked")
		}
	}
	return nil
}

func (w *walker) mounts(command *instructions.RunCommand) error {
	keep := func(word string) (string, error) { return word, nil }
	if err := command.Expand(keep); err != nil {
		return Refuse("a RUN mount cannot be read: %v", err)
	}
	for _, mount := range instructions.GetMounts(command) {
		if mount.From == "" {
			continue
		}
		if err := w.source(mount.From); err != nil {
			return err
		}
	}
	return nil
}

// source checks a name that is an earlier stage or an image.
func (w *walker) source(name string) error {
	if name == scratch || w.names[strings.ToLower(name)] {
		return nil
	}
	return w.policy.Check(name)
}
