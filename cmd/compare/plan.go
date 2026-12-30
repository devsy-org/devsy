package compare

import (
	"fmt"
	"io"

	"github.com/devsy-org/devsy/internal/compare"
	"github.com/spf13/cobra"
)

type comparisonPlan struct {
	Name       string             `json:"name"`
	Source     string             `json:"source"`
	Tries      int                `json:"tries"`
	HasTests   bool               `json:"hasTests"`
	Parallel   int                `json:"parallel"`
	Candidates []plannedCandidate `json:"candidates"`
}

type plannedCandidate struct {
	ID        string `json:"id"`
	Provider  string `json:"provider"`
	Agent     string `json:"agent"`
	Workspace string `json:"workspace"`
	Try       int    `json:"try"`
}

func (cmd *runCmd) plan(c *cobra.Command, s *session, name string) error {
	isJSON, err := s.jsonMode()
	if err != nil {
		return err
	}
	comparison, err := cmd.load(c, s, name, nil)
	if err != nil {
		return err
	}
	plan := projectPlan(comparison)
	if isJSON {
		return printJSON(c.OutOrStdout(), plan)
	}
	return plan.print(c.OutOrStdout())
}

func projectPlan(c *compare.Comparison) comparisonPlan {
	plan := comparisonPlan{
		Name: c.Name, Source: c.Options.Source, Tries: c.Options.Tries,
		HasTests: c.Options.TestCommand != "", Parallel: c.Options.Parallel,
		Candidates: make([]plannedCandidate, 0, len(c.Candidates)),
	}
	for _, candidate := range c.Candidates {
		plan.Candidates = append(plan.Candidates, plannedCandidate{
			ID: candidate.ID, Provider: c.ProviderFor(candidate), Agent: candidate.Agent,
			Workspace: candidate.Workspace, Try: candidate.Try,
		})
	}
	return plan
}

func (p comparisonPlan) print(w io.Writer) error {
	if _, err := fmt.Fprintf(
		w,
		"Comparison: %s\nSource: %q\nTries: %d\nTests configured: %t\nParallel: %d\n",
		p.Name,
		p.Source,
		p.Tries,
		p.HasTests,
		p.Parallel,
	); err != nil {
		return err
	}
	for _, candidate := range p.Candidates {
		if _, err := fmt.Fprintf(
			w,
			"  %s: agent=%s try=%d provider=%q workspace=%s\n",
			candidate.ID,
			candidate.Agent,
			candidate.Try,
			candidate.Provider,
			candidate.Workspace,
		); err != nil {
			return err
		}
	}
	return nil
}
