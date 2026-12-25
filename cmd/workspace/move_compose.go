package workspace

import (
	"context"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/devcontainer"
	"github.com/devsy-org/devsy/internal/workspacemove"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
)

const (
	composeOverrideDir  = ".docker-compose"
	composeService      = "com.docker.compose.service"
	composeWorkingDir   = "com.docker.compose.project.working_dir"
	composeConfigFiles  = "com.docker.compose.project.config_files"
	composeEnvFiles     = "com.docker.compose.project.environment_file"
	composeHashLabel    = "com.docker.compose.config-hash"
	composeFileBoundary = "/\\\"',: \t\r\n"
	composeFileLead     = "\\\"'=:,[{( \t\r\n>"
)

type composeMove struct {
	Project  string        `json:"project"`
	Files    []movedFile   `json:"files,omitempty"`
	Replace  []replacement `json:"replace"`
	HashArgs []string      `json:"hashArgs"`
}

type movedFile struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Existed  bool   `json:"existed,omitempty"`
	Original []byte `json:"original,omitempty"`
}

type replacement struct {
	Old    string `json:"old"`
	New    string `json:"new"`
	Prefix bool   `json:"prefix,omitempty"`
}

func replacePrefix(text, old, replacement string) string {
	var out strings.Builder
	before := byte(0)
	for {
		at := strings.Index(text, old)
		if at < 0 {
			out.WriteString(text)
			return out.String()
		}
		end := at + len(old)
		out.WriteString(text[:at])
		if at > 0 {
			before = text[at-1]
		}
		starts := before == 0 || strings.IndexByte(composeFileLead, before) >= 0
		before = text[end-1]
		if starts && (end == len(text) || strings.IndexByte(composeFileBoundary, text[end]) >= 0) {
			out.WriteString(replacement)
		} else {
			out.WriteString(old)
		}
		text = text[end:]
	}
}

type composeFolders struct {
	content, overrides string
}

func (m *composeMove) Prepare(ctx context.Context, journal *workspacemove.Journal) error {
	for _, file := range m.Files {
		data, err := journal.Source.ReadFile(ctx, file.From)
		if err != nil {
			return fmt.Errorf("read the Compose file %s: %w", file.From, err)
		}
		moved := []byte(m.rewrite(string(data)))
		if err := journal.Target.WriteFile(ctx, file.To, moved); err != nil {
			return fmt.Errorf("write the Compose file %s: %w", file.To, err)
		}
	}
	return m.hashServices(ctx, journal)
}

func (m *composeMove) Remove(ctx context.Context, journal *workspacemove.Journal) error {
	var errs []error
	for _, file := range m.Files {
		if file.Existed {
			errs = append(errs, journal.Target.WriteFile(ctx, file.To, file.Original))
		} else {
			errs = append(errs, journal.Target.RemoveFile(ctx, file.To))
		}
	}
	return errors.Join(errs...)
}

func (m *composeMove) rewrite(text string) string {
	for _, r := range m.Replace {
		if r.Prefix {
			text = replacePrefix(text, r.Old, r.New)
			continue
		}
		text = strings.ReplaceAll(text, r.Old, r.New)
	}
	return text
}

func (m *composeMove) hashServices(ctx context.Context, journal *workspacemove.Journal) error {
	args := append([]string{"compose"}, m.HashArgs...)
	out, err := journal.Target.Run(ctx, append(args, "config", "--hash", "*")...)
	if err != nil {
		return fmt.Errorf("read the Compose project on %s: %w", journal.Target.Name, err)
	}
	hashes := map[string]string{}
	for line := range strings.SplitSeq(out, "\n") {
		if fields := strings.Fields(line); len(fields) == 2 {
			hashes[fields[0]] = fields[1]
		}
	}
	for i := range journal.Containers {
		c := &journal.Containers[i]
		if c.Labels[composeHashLabel] == "" {
			continue
		}
		hash := hashes[c.Labels[composeService]]
		if hash == "" {
			return fmt.Errorf("the Compose project on %s has no service %q",
				journal.Target.Name, c.Labels[composeService])
		}
		c.Relabel[composeHashLabel] = hash
	}
	return nil
}

func (m *composeMove) relabel(journal *workspacemove.Journal) {
	keys := []string{
		composeWorkingDir, composeConfigFiles, composeEnvFiles,
		config.ComposeInvocationLabel, config.OverlayStructureLabel,
	}
	for i := range journal.Containers {
		c := &journal.Containers[i]
		c.Relabel = map[string]string{}
		for _, key := range keys {
			if value := c.Labels[key]; value != "" {
				c.Relabel[key] = m.rewrite(value)
			}
		}
	}
}

func composeLabelValue(journal *workspacemove.Journal, key string) string {
	for _, c := range journal.Containers {
		if value := c.Labels[key]; value != "" {
			return value
		}
	}
	return ""
}

func composeFilesOf(journal *workspacemove.Journal) []string {
	var files []string
	add := func(list ...string) {
		for _, file := range list {
			if file != "" && !slices.Contains(files, file) {
				files = append(files, file)
			}
		}
	}
	for _, c := range journal.Containers {
		add(strings.Split(c.Labels[composeConfigFiles], ",")...)
		add(strings.Split(c.Labels[composeEnvFiles], ",")...)
	}
	return files
}

func within(folder, file string) bool {
	rel, err := filepath.Rel(folder, file)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func overrideFolder(end *moveEndpoint, ws *provider.Workspace) (string, error) {
	if data := end.agent.DataPath; data != "" {
		return path.Join(data, "contexts", ws.Context, "workspaces", ws.ID, composeOverrideDir), nil
	}
	if end.host.Remote {
		home := path.Dir(path.Dir(end.content))
		return path.Join(home, "workspaces", ws.ID, "agent", composeOverrideDir), nil
	}
	dir, err := provider.GetWorkspaceAgentDir(ws.Context, ws.ID)
	return filepath.Join(dir, composeOverrideDir), err
}

type composeSides struct {
	source, target *moveEndpoint
	journal        *workspacemove.Journal
	from, to       composeFolders
}

func (job *moveJob) relocateCompose(
	ctx context.Context,
	sides *composeSides,
) (*composeMove, error) {
	if runtime.GOOS == "windows" {
		return nil, fmt.Errorf(
			"moving a Compose workspace to or from another machine is not supported on Windows yet",
		)
	}
	target := sides.target.host
	if _, err := target.Run(ctx, "compose", "version"); err != nil {
		return nil, fmt.Errorf("%s has no `docker compose`; install it there first: %w",
			target.Name, err)
	}
	var err error
	sides.from.content, sides.to.content = sides.source.content, sides.target.content
	if sides.to.overrides, err = overrideFolder(sides.target, job.workspace); err != nil {
		return nil, err
	}
	move := &composeMove{Project: composeProject(sides.journal)}
	if err := sides.addFiles(ctx, move); err != nil {
		return nil, err
	}
	move.Replace = append(move.Replace, replacement{
		Old: sides.from.content, New: sides.to.content, Prefix: true,
	})
	if err := job.relocateOverlay(move, sides); err != nil {
		return nil, err
	}
	move.HashArgs = hashArgs(move, sides.journal)
	move.relabel(sides.journal)
	return move, nil
}

func (s *composeSides) addFiles(ctx context.Context, move *composeMove) error {
	envFiles := strings.Split(composeLabelValue(s.journal, composeEnvFiles), ",")
	for _, file := range composeFilesOf(s.journal) {
		override := filepath.Base(filepath.Dir(file)) == composeOverrideDir
		if !override && !within(s.from.content, file) {
			return fmt.Errorf(
				"the Compose file %s is outside the project folder %s, so it would be missing on %s",
				file,
				s.from.content,
				s.target.host.Name,
			)
		}
		if err := s.checkReadable(ctx, file, envFiles); err != nil {
			return err
		}
		if override {
			if err := s.addOverride(ctx, move, file); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *composeSides) checkReadable(ctx context.Context, file string, mayBeEmpty []string) error {
	data, err := s.source.host.ReadFile(ctx, file)
	if err == nil && (len(data) > 0 || slices.Contains(mayBeEmpty, file)) {
		return nil
	}
	return errors.Join(fmt.Errorf(
		"the Compose file %s cannot be read; run `devsy workspace up` once before moving",
		file,
	), err)
}

func (s *composeSides) addOverride(ctx context.Context, move *composeMove, file string) error {
	from := filepath.Dir(file)
	if s.from.overrides == "" {
		s.from.overrides = from
		move.Replace = append(
			move.Replace,
			replacement{Old: from, New: s.to.overrides, Prefix: true},
		)
	}
	to := path.Join(s.to.overrides, filepath.Base(file))
	moved := movedFile{From: file, To: to}
	existed, err := s.target.host.FileExists(ctx, to)
	if err != nil {
		return err
	}
	if existed {
		if moved.Original, err = s.target.host.ReadFile(ctx, to); err != nil {
			return err
		}
		moved.Existed = true
	}
	move.Files = append(move.Files, moved)
	return nil
}

func (job *moveJob) relocateOverlay(move *composeMove, sides *composeSides) error {
	recorded := composeLabelValue(sides.journal, config.OverlayStructureLabel)
	if recorded == "" {
		return nil
	}
	result, err := provider.LoadWorkspaceResult(job.workspace.Context, job.workspace.ID)
	if err != nil || result == nil {
		return errors.Join(fmt.Errorf("read what the workspace started with"), err)
	}
	moved, err := devcontainer.RelocateOverlayStructure(devcontainer.RelocateOverlayOptions{
		Last:         result.DevContainerConfigWithPath,
		Substitution: result.SubstitutionContext,
		Recorded:     recorded,
		From:         sides.from.content,
		To:           sides.to.content,
		Rewrite:      move.rewrite,
	})
	if err != nil {
		return fmt.Errorf(
			"this Compose workspace cannot be moved to another folder (%w); "+
				"run `devsy workspace up` once and try again", err,
		)
	}
	move.Replace = append(move.Replace, replacement{Old: recorded, New: moved})
	return nil
}

func hashArgs(move *composeMove, journal *workspacemove.Journal) []string {
	args := []string{"--project-name", move.Project}
	if dir := composeLabelValue(journal, composeWorkingDir); dir != "" {
		args = append(args, "--project-directory", move.rewrite(dir))
	}
	for file := range strings.SplitSeq(composeLabelValue(journal, composeEnvFiles), ",") {
		if file != "" {
			args = append(args, "--env-file", move.rewrite(file))
		}
	}
	files := ""
	for _, c := range journal.Containers {
		if c.Labels[config.DevcontainerIDLabel] != "" {
			files = c.Labels[composeConfigFiles]
		}
	}
	for file := range strings.SplitSeq(files, ",") {
		if file != "" {
			args = append(args, "-f", move.rewrite(file))
		}
	}
	return args
}
