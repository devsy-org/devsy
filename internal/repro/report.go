package repro

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"sigs.k8s.io/yaml"
)

func (r Record) JSON() ([]byte, error) {
	data, err := json.MarshalIndent(r, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("encode record: %w", err)
	}
	return append(data, '\n'), nil
}

func (r Record) Markdown() (string, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "# Reproduction: %s\n\n", r.Verdict)
	if r.Reason != "" {
		fmt.Fprintf(&b, "%s\n\n", r.Reason)
	}
	if r.Recipe.Issue != "" {
		fmt.Fprintf(&b, "- Issue: %s\n", r.Recipe.Issue)
	}
	fmt.Fprintf(&b, "- Repository: %s\n- Commit: %s\n", r.Recipe.Repository, r.Commit)
	fmt.Fprintf(&b, "- Run at: %s\n\n", r.StartedAt.UTC().Format(time.RFC3339))
	r.writeEnvironment(&b)
	b.WriteString("## Steps\n\n")
	for i, step := range r.Steps {
		writeStep(&b, i, step)
	}
	recipe := r.Recipe
	if r.Commit != "" {
		recipe.Ref = r.Commit
	}
	data, err := yaml.Marshal(recipe)
	if err != nil {
		return "", fmt.Errorf("encode recipe: %w", err)
	}
	b.WriteString("## Run it again\n\n")
	b.WriteString("Save this as `repro.yaml` and run `devsy reproduce repro.yaml`.\n\n")
	writeFenced(&b, "yaml", string(data))
	return b.String(), nil
}

func (r Record) writeEnvironment(b *strings.Builder) {
	env := r.Environment
	b.WriteString("## Environment\n\n")
	fmt.Fprintf(b, "- Devsy: %s\n- Provider: %s\n", env.DevsyVersion, env.Provider)
	if env.Image != "" {
		fmt.Fprintf(b, "- Image: %s\n", env.Image)
	}
	if env.ImageDigest != "" {
		fmt.Fprintf(b, "- Image digest: %s\n", env.ImageDigest)
	}
	for _, name := range slices.Sorted(maps.Keys(env.Details)) {
		fmt.Fprintf(b, "- %s: %s\n", name, env.Details[name])
	}
	b.WriteString("\n")
}

func writeStep(b *strings.Builder, index int, step StepResult) {
	fmt.Fprintf(b, "### %s\n\n", stepLabel(index, strings.ReplaceAll(step.Name, "\n", " ")))
	writeFenced(b, "sh", step.Command)
	switch {
	case step.Skipped:
		b.WriteString("Skipped.\n\n")
		return
	case step.TimedOut:
		b.WriteString("Timed out")
	default:
		fmt.Fprintf(b, "Exit code %d", step.ExitCode)
	}
	fmt.Fprintf(b, " after %.1fs.", float64(step.DurationMS)/1000)
	if step.Check {
		if step.Passed {
			b.WriteString(" Matched what the recipe expects.")
		} else {
			b.WriteString(" Did not match what the recipe expects.")
		}
	}
	b.WriteString("\n\n")
	if step.Output != "" {
		writeFenced(b, "text", step.Output)
	}
}

func writeFenced(b *strings.Builder, language, content string) {
	fence := "```"
	for strings.Contains(content, fence) {
		fence += "`"
	}
	fmt.Fprintf(b, "%s%s\n%s\n%s\n\n", fence, language, strings.TrimRight(content, "\n"), fence)
}
