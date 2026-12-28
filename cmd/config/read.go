package config

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/devcontainer/metadata"
	"github.com/devsy-org/devsy/internal/docker"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	pkgworkspace "github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

// ReadCmd holds the 'config read' command flags.
type ReadCmd struct {
	*flags.GlobalFlags

	WorkspaceFolder              string
	Config                       string
	ContainerID                  string
	IDLabels                     []string
	DockerPath                   string
	IncludeFeaturesConfiguration bool
	IncludeMergedConfiguration   bool
}

// NewReadCmd creates a new 'config read' command.
func NewReadCmd(f *flags.GlobalFlags) *cobra.Command {
	cmd := &ReadCmd{GlobalFlags: f}
	readConfigCmd := &cobra.Command{
		Use:   "read",
		Short: "Read the merged devcontainer configuration as JSON",
		RunE:  cmd.Run,
	}

	cliflags.Add(readConfigCmd,
		cliflags.String(&cmd.WorkspaceFolder, names.WorkspaceFolder, "",
			"Path to the workspace folder"),
		cliflags.String(&cmd.ContainerID, names.ContainerID, "",
			"Read configuration from a running container with the given ID"),
		cliflags.String(&cmd.DockerPath, names.DockerPath, "",
			"Path to the docker/podman executable (defaults to 'docker')"),
		cliflags.String(&cmd.Config, names.Config, "", "Path to a specific devcontainer.json"),
		cliflags.StringArray(
			&cmd.IDLabels,
			names.IDLabel,
			nil,
			"Override the default container identification labels (format: key=value, can be specified multiple times)",
		),
		cliflags.Bool(&cmd.IncludeFeaturesConfiguration, names.IncludeFeaturesConfiguration, false,
			"Include features in the output"),
		cliflags.Bool(&cmd.IncludeMergedConfiguration, names.IncludeMergedConfiguration, false,
			"Include the merged configuration in the output"),
	)

	readConfigCmd.MarkFlagsOneRequired(names.WorkspaceFolder, names.ContainerID, names.IDLabel)

	return readConfigCmd
}

type readConfigurationOutput struct {
	Configuration *devcconfig.DevContainerConfig       `json:"configuration"`
	Workspace     readConfigurationWorkspace           `json:"workspace"`
	Features      map[string]any                       `json:"features,omitempty"`
	Merged        *devcconfig.MergedDevContainerConfig `json:"mergedConfiguration,omitempty"`
}

type readConfigurationWorkspace struct {
	Folder string `json:"workspaceFolder"`
}

type readConfigurationSource struct {
	config          *devcconfig.DevContainerConfig
	workspaceFolder string
	imageMetadata   []*devcconfig.ImageMetadata
}

// Run executes the 'config read' command.
func (cmd *ReadCmd) Run(
	c *cobra.Command,
	_ []string,
) error {
	if err := devcconfig.ValidateIDLabels(cmd.IDLabels); err != nil {
		return err
	}

	source, err := cmd.resolve(c.Context())
	if err != nil {
		return err
	}

	output := readConfigurationOutput{
		Configuration: source.config,
		Workspace: readConfigurationWorkspace{
			Folder: source.workspaceFolder,
		},
	}

	if cmd.IncludeFeaturesConfiguration {
		output.Features = source.config.Features
	}

	if cmd.IncludeMergedConfiguration {
		merged, mergeErr := buildMergedConfig(source)
		if mergeErr != nil {
			return mergeErr
		}
		output.Merged = merged
	}

	out, err := json.MarshalIndent(output, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal output: %w", err)
	}

	_, _ = os.Stdout.Write(out)
	_, _ = os.Stdout.WriteString("\n")

	return nil
}

func (cmd *ReadCmd) resolve(ctx context.Context) (readConfigurationSource, error) {
	if cmd.ContainerID != "" {
		return cmd.resolveConfigFromContainer(ctx)
	}
	if len(cmd.IDLabels) > 0 {
		return cmd.resolveConfigFromIDLabels(ctx)
	}
	return cmd.resolveConfig(ctx)
}

func (cmd *ReadCmd) resolveConfig(ctx context.Context) (readConfigurationSource, error) {
	workspaceFolder, err := filepath.Abs(cmd.WorkspaceFolder)
	if err != nil {
		return readConfigurationSource{}, fmt.Errorf("resolve workspace folder: %w", err)
	}

	info, err := os.Stat(workspaceFolder)
	if err != nil {
		return readConfigurationSource{}, fmt.Errorf(
			"workspace folder %s: %w",
			workspaceFolder,
			err,
		)
	}
	if !info.IsDir() {
		return readConfigurationSource{}, fmt.Errorf(
			"workspace folder %s is not a directory",
			workspaceFolder,
		)
	}

	var parsedConfig *devcconfig.DevContainerConfig
	if cmd.Config != "" {
		parsedConfig, err = devcconfig.ParseDevContainerJSONFile(ctx, cmd.Config)
	} else {
		parsedConfig, err = devcconfig.ParseDevContainerJSON(ctx, workspaceFolder, "")
	}
	if err != nil {
		return readConfigurationSource{}, fmt.Errorf("parse devcontainer config: %w", err)
	}
	if parsedConfig == nil {
		return readConfigurationSource{}, fmt.Errorf(
			"no devcontainer configuration found in %s",
			workspaceFolder,
		)
	}

	return readConfigurationSource{config: parsedConfig, workspaceFolder: workspaceFolder}, nil
}

func (cmd *ReadCmd) resolveConfigFromContainer(
	ctx context.Context,
) (readConfigurationSource, error) {
	dockerCommand := pkgworkspace.DefaultDockerCommand
	if cmd.DockerPath != "" {
		dockerCommand = cmd.DockerPath
	}
	helper := &docker.DockerHelper{DockerCommand: dockerCommand}

	details, err := helper.InspectContainers(ctx, []string{cmd.ContainerID})
	if err != nil {
		return readConfigurationSource{}, fmt.Errorf(
			"inspect container %s: %w",
			cmd.ContainerID,
			err,
		)
	}
	if len(details) == 0 {
		return readConfigurationSource{}, fmt.Errorf("container %s not found", cmd.ContainerID)
	}

	return configFromContainerDetails(&details[0])
}

func (cmd *ReadCmd) resolveConfigFromIDLabels(
	ctx context.Context,
) (readConfigurationSource, error) {
	runtime := pkgworkspace.NewDockerRuntime(nil, cmd.DockerPath)
	containerDetails, err := runtime.FindRunning(ctx, "", cmd.IDLabels)
	if err != nil {
		return readConfigurationSource{}, err
	}

	return configFromContainerDetails(containerDetails)
}

func configFromContainerDetails(
	containerDetails *devcconfig.ContainerDetails,
) (readConfigurationSource, error) {
	subCtx := &devcconfig.SubstitutionContext{}

	imageMetadata, err := metadata.GetImageMetadataFromContainer(
		containerDetails,
		subCtx,
	)
	if err != nil {
		return readConfigurationSource{}, fmt.Errorf("get image metadata from container: %w", err)
	}

	parsedConfig := &devcconfig.DevContainerConfig{}
	if len(imageMetadata.Config) > 0 {
		last := imageMetadata.Config[len(imageMetadata.Config)-1]
		parsedConfig.DevContainerConfigBase = last.DevContainerConfigBase
		parsedConfig.DevContainerActions = last.DevContainerActions
		parsedConfig.NonComposeBase = last.NonComposeBase
	}

	workspaceFolder := containerDetails.Config.WorkingDir
	if workspaceFolder == "" {
		workspaceFolder = "/"
	}

	return readConfigurationSource{
		config:          parsedConfig,
		workspaceFolder: workspaceFolder,
		imageMetadata:   imageMetadata.Config,
	}, nil
}

func buildMergedConfig(
	source readConfigurationSource,
) (*devcconfig.MergedDevContainerConfig, error) {
	mergedConfig, err := devcconfig.MergeConfiguration(source.config, nil)
	if err != nil {
		return nil, fmt.Errorf("merge configuration: %w", err)
	}
	if len(source.imageMetadata) > 0 {
		mergedConfig.Mounts = devcconfig.MergeMounts(source.imageMetadata)
	}
	return mergedConfig, nil
}
