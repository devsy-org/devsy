package devpodimport

import (
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/git"
	"github.com/devsy-org/devsy/internal/ide/ideparse"
	"github.com/devsy-org/devsy/pkg/provider"
)

type Workspace struct {
	ID      string   `json:"id"`
	Command string   `json:"command,omitempty"`
	Notes   []string `json:"notes,omitempty"`
}

func planWorkspaces(source *installation, planned *Context) error {
	read, err := readRecords[devpodWorkspace](
		source.home, planned.Name, "workspaces", "workspace.json",
	)
	if err != nil {
		return err
	}
	for _, problem := range read.unreadable {
		planned.Warnings = append(planned.Warnings, fmt.Sprintf("unreadable workspace %s", problem))
	}
	for _, id := range slices.Sorted(maps.Keys(read.found)) {
		planned.Workspaces = append(planned.Workspaces, planWorkspace(planned, id, read.found[id]))
	}
	return nil
}

func planWorkspace(planned *Context, id string, record *devpodWorkspace) *Workspace {
	workspace := &Workspace{ID: id}
	if record.Pro != nil {
		workspace.Notes = append(workspace.Notes, "managed by DevPod Pro, so there is no command")
		return workspace
	}
	source, note := sourceArgument(record.Source)
	if source == "" {
		workspace.Notes = append(workspace.Notes, note)
		return workspace
	}
	args := []string{
		"devsy", "workspace", "up", "--context", planned.Name, "--id", id, "--source", source,
	}
	args = append(args, workspaceFlags(planned, record, workspace)...)
	for i := range args {
		args[i] = shellQuote(args[i])
	}
	workspace.Command = strings.Join(args, " ")
	if record.Machine.ID != "" {
		workspace.Notes = append(workspace.Notes, fmt.Sprintf(
			"DevPod's machine %s is left alone and keeps any unpushed work; Devsy creates a new one",
			record.Machine.ID,
		))
	}
	return workspace
}

func workspaceFlags(planned *Context, record *devpodWorkspace, workspace *Workspace) []string {
	var args []string
	name := record.Provider.Name
	switch {
	case planned.has(name):
		args = append(args, "--provider", name)
	case name != "":
		workspace.Notes = append(workspace.Notes, fmt.Sprintf(
			"provider %s is not carried over; add --provider with a Devsy provider", name,
		))
	}
	if slices.ContainsFunc(ideparse.AllowedIDEs, func(allowed ideparse.AllowedIDE) bool {
		return string(allowed.Name) == record.IDE.Name
	}) {
		args = append(args, "--ide", record.IDE.Name)
	}
	if record.DevContainerPath != "" {
		args = append(args, "--devcontainer", record.DevContainerPath)
	}
	if record.DevImage != "" {
		args = append(args, "--devcontainer-image", record.DevImage)
	}
	return args
}

func (c *Context) has(providerName string) bool {
	return slices.ContainsFunc(c.Providers, func(p *Provider) bool {
		return p.Name == providerName && p.Action != ActionSkip
	})
}

func sourceArgument(source provider.WorkspaceSource) (argument, problem string) {
	if source.Container != "" {
		return "", "attached to an existing container that DevPod still manages"
	}
	source.GitRepository = withoutPassword(source.GitRepository)
	if value := source.String(); value != "" {
		if source.GitRepository != "" && source.GitSubPath != "" {
			value += git.SubPathDelimiter + source.GitSubPath
		}
		return value, ""
	}
	return "", "DevPod recorded no source for it"
}

func withoutPassword(repository string) string {
	parsed, err := url.Parse(repository)
	if err != nil || parsed.User == nil || parsed.Host == "" {
		return repository
	}
	if _, ok := parsed.User.Password(); ok || strings.HasPrefix(parsed.Scheme, "http") {
		parsed.User = nil
	}
	return parsed.String()
}

func shellQuote(value string) string {
	if value != "" && !strings.ContainsFunc(value, needsQuoting) {
		return value
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'"
}

func needsQuoting(r rune) bool {
	plain := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9'
	return !plain && !strings.ContainsRune("-_./:@=", r)
}
