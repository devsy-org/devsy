package dockerfile

import (
	"slices"
	"strings"

	"github.com/moby/buildkit/frontend/dockerfile/instructions"
	"github.com/moby/buildkit/frontend/dockerfile/parser"
	"github.com/moby/buildkit/frontend/dockerfile/shell"
)

func (d *Dockerfile) contextSources(cmd any) []string {
	switch cmd := cmd.(type) {
	case *instructions.AddCommand:
		return slices.DeleteFunc(d.sourceWords(cmd.SourcePaths), remoteSource)
	case *instructions.CopyCommand:
		if cmd.From != "" {
			return nil
		}
		return d.sourceWords(cmd.SourcePaths)
	case *instructions.RunCommand:
		return bindMountSources(cmd)
	default:
		return nil
	}
}

func remoteSource(source string) bool {
	return strings.Contains(source, "://") || strings.HasPrefix(source, "git@")
}

func (d *Dockerfile) sourceWords(sources []string) []string {
	var lex *shell.Lex
	for i, source := range sources {
		if !strings.ContainsAny(source, "'\"\\`") || strings.Contains(source, "$") {
			continue
		}
		if lex == nil {
			lex = shell.NewLex(d.escapeToken())
		}
		word, _, err := lex.ProcessWord(source, shell.EnvsFromSlice(nil))
		if err != nil {
			word = "."
		}
		sources[i] = word
	}
	return sources
}

func (d *Dockerfile) escapeToken() rune {
	for _, directive := range d.Directives {
		if strings.EqualFold(directive.Name, "escape") && directive.Value == "`" {
			return '`'
		}
	}
	return parser.DefaultEscapeToken
}
