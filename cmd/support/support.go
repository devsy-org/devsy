// Package support provides the commands that help file a bug report.
package support

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/supportbundle"
	"github.com/devsy-org/devsy/internal/survey"
	"github.com/devsy-org/devsy/internal/table"
	"github.com/devsy-org/devsy/internal/version"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

const (
	answerYes     = "yes"
	answerNo      = "no"
	dockerTimeout = 5 * time.Second
)

type BundleCmd struct {
	*flags.GlobalFlags

	Output string
	Yes    bool
	DryRun bool
}

func NewSupportCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	supportCmd := &cobra.Command{
		Use:   "support",
		Short: "Collect information for a bug report",
	}
	supportCmd.AddCommand(newBundleCmd(globalFlags))
	return supportCmd
}

func newBundleCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &BundleCmd{GlobalFlags: globalFlags}
	bundleCmd := &cobra.Command{
		Use:   "bundle",
		Short: "Write logs and settings, with secrets removed, to a zip file",
		Long: "Write logs and settings to a zip file to attach to a bug report.\n" +
			"The files are listed before anything is written. Known secrets are removed,\n" +
			"but read the files before you share them. Nothing is sent anywhere.",
		Args: cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			return cmd.Run(cobraCmd.Context(), cobraCmd.OutOrStdout())
		},
	}
	cliflags.Add(
		bundleCmd,
		cliflags.String(&cmd.Output, "output", "", "Path of the zip file to write"),
		cliflags.Bool(&cmd.Yes, "yes", false, "Write the file without asking"),
		cliflags.Bool(&cmd.DryRun, names.Dry, false, "List the files without writing them"),
	)
	return bundleCmd
}

type result struct {
	Path  string     `json:"path,omitempty"`
	Files []fileInfo `json:"files"`
}

type fileInfo struct {
	Name  string `json:"name"`
	Bytes int    `json:"bytes"`
}

func (cmd *BundleCmd) Run(ctx context.Context, out io.Writer) error {
	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return err
	}
	files, err := collect(ctx)
	if err != nil {
		return fmt.Errorf("collect support files: %w", err)
	}

	listing := describe(files)
	if mode != output.ModeJSON {
		printListing(listing)
	}
	if !cmd.DryRun {
		if listing.Path, err = cmd.write(files); err != nil {
			return err
		}
	}
	if mode == output.ModeJSON {
		return json.NewEncoder(out).Encode(listing)
	}
	if listing.Path != "" {
		log.Infof("wrote %s", listing.Path)
		_, err = fmt.Fprintf(out, "Wrote %s. Read it before you share it.\n", listing.Path)
	}
	return err
}

func describe(files []supportbundle.File) result {
	listing := result{Files: make([]fileInfo, 0, len(files))}
	for _, file := range files {
		listing.Files = append(listing.Files, fileInfo{Name: file.Name, Bytes: len(file.Data)})
	}
	return listing
}

func (cmd *BundleCmd) write(files []supportbundle.File) (string, error) {
	if err := cmd.confirm(); err != nil {
		return "", err
	}
	target := cmd.Output
	if target == "" {
		target = "devsy-support-" + time.Now().UTC().Format("20060102-150405") + ".zip"
	}
	target, err := filepath.Abs(target)
	if err != nil {
		return "", err
	}
	if err := supportbundle.Write(target, files); err != nil {
		return "", err
	}
	return target, nil
}

func (cmd *BundleCmd) confirm() error {
	if cmd.Yes {
		return nil
	}
	if !term.IsTerminal(int(os.Stdin.Fd())) { // #nosec G115 -- valid file descriptor.
		return errors.New("pass --yes to write the file without a prompt")
	}
	answer, err := log.QuestionDefault(&survey.QuestionOptions{
		Question:     "Write these files to a zip file?",
		DefaultValue: answerYes,
		Options:      []string{answerYes, answerNo},
	})
	if err != nil {
		return err
	}
	if answer != answerYes {
		return errors.New("nothing was written")
	}
	return nil
}

func printListing(listing result) {
	rows := make([][]string, 0, len(listing.Files))
	for _, file := range listing.Files {
		rows = append(rows, []string{file.Name, strconv.Itoa(file.Bytes)})
	}
	table.Print([]string{"File", "Bytes"}, rows)
}

func collect(ctx context.Context) ([]supportbundle.File, error) {
	dataDir, err := config.GetConfigDir()
	if err != nil {
		return nil, err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	return supportbundle.Collect(supportbundle.Options{
		DataDir:        dataDir,
		Home:           home,
		DesktopLogDirs: desktopLogDirs(home),
		Environment:    os.Environ(),
		About:          about(ctx),
	})
}

func desktopLogDirs(home string) []string {
	if runtime.GOOS == "darwin" {
		return []string{filepath.Join(home, "Library", "Logs", "Devsy")}
	}
	configDir, err := os.UserConfigDir()
	if err != nil {
		return nil
	}
	return []string{filepath.Join(configDir, "Devsy", "logs")}
}

func about(ctx context.Context) string {
	ctx, cancel := context.WithTimeout(ctx, dockerTimeout)
	defer cancel()
	docker, err := exec.CommandContext(
		ctx, "docker", "version", "--format",
		"client {{.Client.Version}}, server {{.Server.Version}}",
	).Output()
	dockerLine := strings.TrimSpace(string(docker))
	if err != nil {
		dockerLine = "not available: " + err.Error()
	}
	return fmt.Sprintf(
		"devsy %s\nos %s\narch %s\ndocker %s\n",
		version.GetVersion(), runtime.GOOS, runtime.GOARCH, dockerLine,
	)
}
