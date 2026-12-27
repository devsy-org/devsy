package migrate

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"

	"github.com/devsy-org/devsy/internal/devpodimport"
	"github.com/devsy-org/devsy/internal/output"
)

func writePlan(w io.Writer, mode string, plan *devpodimport.Plan) error {
	if mode == output.ModeJSON {
		return json.NewEncoder(w).Encode(plan)
	}
	var text strings.Builder
	heading := "Plan, nothing has been changed"
	if plan.Applied {
		heading = "Imported"
	}
	fmt.Fprintf(&text, "%s. DevPod's files in %s are only read.\n", heading, plan.DevPodHome)
	for _, planned := range plan.Contexts {
		writeContext(&text, planned)
	}
	text.WriteString(nextStep(plan))
	_, err := io.WriteString(w, text.String())
	return err
}

func writeContext(text *strings.Builder, planned *devpodimport.Context) {
	fmt.Fprintf(
		text,
		"\nContext %s (%s)%s\n",
		planned.Name,
		planned.Action,
		because(planned.Reason),
	)
	for _, option := range planned.Options {
		fmt.Fprintf(text, "  setting %s=%s\n", option.Name, option.Value)
	}
	for _, item := range planned.Providers {
		writeProvider(text, item)
	}
	if planned.DefaultProvider != "" {
		fmt.Fprintf(text, "  default provider: %s\n", planned.DefaultProvider)
	}
	writeWorkspaces(text, planned.Workspaces)
	for _, warning := range planned.Warnings {
		fmt.Fprintf(text, "  warning: %s\n", warning)
	}
}

func writeWorkspaces(text *strings.Builder, workspaces []*devpodimport.Workspace) {
	if len(workspaces) > 0 {
		text.WriteString("  Workspaces, to recreate when you are ready:\n")
	}
	for _, workspace := range workspaces {
		fmt.Fprintf(text, "    %s\n", workspace.ID)
		if workspace.Command != "" {
			fmt.Fprintf(text, "      %s\n", workspace.Command)
		}
		for _, note := range workspace.Notes {
			fmt.Fprintf(text, "      note: %s\n", note)
		}
	}
}

func writeProvider(text *strings.Builder, item *devpodimport.Provider) {
	fmt.Fprintf(text, "  provider %s: %s%s\n", item.Name, item.Action, because(item.Reason))
	if item.Action == devpodimport.ActionAdd && item.Source != item.Name {
		fmt.Fprintf(text, "    from %s\n", item.Source)
	}
	for _, option := range item.Options {
		fmt.Fprintf(text, "    %s=%s\n", option.Name, option.Value)
	}
	for _, option := range item.NotCarried {
		fmt.Fprintf(text, "    not copied: %s, %s\n", option.Name, option.Reason)
	}
}

func because(reason string) string {
	if reason == "" {
		return ""
	}
	return ": " + reason
}

func nextStep(plan *devpodimport.Plan) string {
	if !plan.Applied {
		return "\nRun 'devsy migrate devpod --apply' to make these changes.\n"
	}
	return "\nProviders are added but not initialized. Run 'devsy provider init <name>' " +
		"(add --context for other contexts) before using one.\n"
}
