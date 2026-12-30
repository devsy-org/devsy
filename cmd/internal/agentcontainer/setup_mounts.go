//go:build !windows

package agentcontainer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/internal/agent"
	agentsnapshot "github.com/devsy-org/devsy/internal/agent/snapshot"
	"github.com/devsy-org/devsy/internal/agent/tunnel"
	"github.com/devsy-org/devsy/internal/agent/tunnelserver"
	"github.com/devsy-org/devsy/internal/devcontainer/setup"
	"github.com/devsy-org/devsy/internal/extract"
	config2 "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
)

func (cmd *SetupContainerCmd) syncMounts(ctx context.Context, state *containerState) error {
	mounts := config.GetMounts(state.setupInfo)
	if state.workspaceInfo.Source.Snapshot != "" {
		return restoreSnapshotMounts(ctx, state, mounts)
	}

	if !cmd.StreamMounts {
		return nil
	}

	log.Debugf("syncing mounts: %v", mounts)
	for _, m := range mounts {
		if !state.workspaceInfo.CLIOptions.Reset {
			files, err := os.ReadDir(m.Target)
			if err == nil && len(files) > 0 {
				log.Debugf("skip stream mount %s because it is not empty", m.Target)
				if err := refreshDockerlessBuildFiles(ctx, m, state.tunnelClient); err != nil {
					return err
				}
				continue
			}
		}

		if err := streamMount(
			ctx,
			state.workspaceInfo,
			m,
			state.tunnelClient,
		); err != nil {
			return err
		}
	}

	return nil
}

// refreshDockerlessBuildFiles fetches the generated build files for a pending
// build, so that a recreate doesn't build from the ones saved by an earlier build.
func refreshDockerlessBuildFiles(
	ctx context.Context,
	m *config.Mount,
	tunnelClient tunnel.TunnelClient,
) error {
	buildContext := agent.GetDockerlessBuildContext()
	if !agent.IsDockerlessEnabled() || buildContext == "" ||
		agent.DockerlessImageBuilt(agent.DefaultImageConfigPath) {
		return nil
	}
	return replaceGeneratedBuildFiles(ctx, replaceGeneratedBuildFilesParams{
		mount:        m,
		buildContext: buildContext,
		tunnelClient: tunnelClient,
	})
}

type replaceGeneratedBuildFilesParams struct {
	mount        *config.Mount
	buildContext string
	tunnelClient tunnel.TunnelClient
}

// replaceGeneratedBuildFiles keeps the existing files if nothing was generated.
func replaceGeneratedBuildFiles(
	ctx context.Context,
	params replaceGeneratedBuildFilesParams,
) error {
	relative, err := filepath.Rel(params.mount.Target, params.buildContext)
	if err != nil || !filepath.IsLocal(relative) {
		return nil
	}
	// The build context may have changed to a folder the workspace doesn't have.
	// #nosec G301 -- workspace folder, same permissions as an extracted one.
	if err := os.MkdirAll(params.buildContext, 0o755); err != nil {
		return fmt.Errorf("create build context: %w", err)
	}
	// Staged so that the transfer can't touch the user's files, and in the build
	// context so that a rename can't leave a partial copy.
	staging, err := os.MkdirTemp(params.buildContext, ".devsy-generated-*")
	if err != nil {
		return fmt.Errorf("create build files staging: %w", err)
	}
	defer func() { _ = os.RemoveAll(staging) }()

	request := &tunnel.StreamMountRequest{Mount: params.mount.String(), GeneratedOnly: true}
	if err := extractMountStream(ctx, request, staging, params.tunnelClient); err != nil {
		return err
	}
	return moveGeneratedBuildFiles(
		filepath.Join(staging, relative, config.DevsyContextFeatureFolder),
		filepath.Join(params.buildContext, config.DevsyContextFeatureFolder),
	)
}

func moveGeneratedBuildFiles(generated, target string) error {
	if _, err := os.Stat(generated); os.IsNotExist(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("find generated build files: %w", err)
	}
	if err := os.RemoveAll(target); err != nil {
		return fmt.Errorf("remove old build files: %w", err)
	}
	if err := os.Rename(generated, target); err != nil {
		return fmt.Errorf("replace build files: %w", err)
	}
	return nil
}

// restoreSnapshotMounts restores a snapshot-sourced workspace's volumes,
// skipping the restore if the sole mount target already has real content.
func restoreSnapshotMounts(
	ctx context.Context,
	state *containerState,
	mounts []*config.Mount,
) error {
	if !state.workspaceInfo.CLIOptions.Reset && len(mounts) == 1 &&
		skipSnapshotRestore(mounts[0].Target) {
		return nil
	}
	log.Infof("restoring snapshot volumes from %s", state.workspaceInfo.Source.Snapshot)
	if err := agentsnapshot.RestoreVolumes(
		ctx,
		state.workspaceInfo.Source.Snapshot,
		mounts,
		state.workspaceInfo.CLIOptions.Reset,
	); err != nil {
		return fmt.Errorf("restore snapshot volumes: %w", err)
	}
	for _, mount := range mounts {
		if err := config.ExcludeFromGit(mount.Target, synthesizedDevContainerName); err != nil {
			log.Debugf("could not add synthesized devcontainer to git exclude: %v", err)
		}
	}
	return setup.ForgetWorkspaceOwnership()
}

// synthesizedDevContainerName is the devcontainer.json devsy synthesizes for
// image/none-sourced workspaces (internal/devcontainer's saveSynthesizedConfig). A
// snapshot-sourced restore gets one too, written into the mount target before
// syncMounts ever runs, so it must not count as "already has content" below.
var synthesizedDevContainerName = ".devcontainer." + config2.BinaryName + ".json"

// skipSnapshotRestore reports whether target already has real content, in
// which case a snapshot restore into it would be destructive and is skipped.
func skipSnapshotRestore(target string) bool {
	files, err := os.ReadDir(target)
	if err != nil {
		return false
	}
	if agentsnapshot.Unfinished(target) {
		return false
	}
	var names []string
	for _, f := range files {
		if f.Name() == synthesizedDevContainerName {
			continue
		}
		names = append(names, f.Name())
	}
	if len(names) == 0 {
		return false
	}
	log.Debugf("skip snapshot restore because %s is not empty: entries=%v", target, names)
	return true
}

func streamMount(
	ctx context.Context,
	workspaceInfo *provider2.ContainerWorkspaceInfo,
	m *config.Mount,
	tunnelClient tunnel.TunnelClient,
) error {
	return streamMountFromTunnel(ctx, m, tunnelClient)
}

func streamMountFromTunnel(
	ctx context.Context,
	m *config.Mount,
	tunnelClient tunnel.TunnelClient,
) error {
	log.Infof("Copy %s into DevContainer %s", m.Source, m.Target)
	request := &tunnel.StreamMountRequest{Mount: m.String()}
	return extractMountStream(ctx, request, m.Target, tunnelClient)
}

func extractMountStream(
	ctx context.Context,
	request *tunnel.StreamMountRequest,
	target string,
	tunnelClient tunnel.TunnelClient,
) error {
	stream, err := tunnelClient.StreamMount(ctx, request)
	if err != nil {
		return fmt.Errorf("init stream mount %s: %w", request.Mount, err)
	}

	if err := extract.Extract(tunnelserver.NewStreamReader(stream), target); err != nil {
		return fmt.Errorf("stream mount %s: %w", request.Mount, err)
	}

	return nil
}
