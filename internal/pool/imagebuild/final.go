package imagebuild

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/internal/pool/spawnpolicy"
	"github.com/devsy-org/devsy/internal/pool/specbuild"
	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
)

const (
	scriptDir   = "/usr/local/share/devsy-pool"
	startScript = "start.sh"
	runScript   = "run.sh"
	setupScript = "create.sh"
)

var (
	envName      = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	volumeTarget = regexp.MustCompile(`^(/[A-Za-z0-9._-]+)+$`)
)

type finalImage struct {
	user, folder string
	env          map[string]string
	volumes      []string
	entrypoints  []string
	create       []types.LifecycleHook
	start        []types.LifecycleHook
	keepCommand  bool
}

func (b Builder) finish(ctx context.Context, p *buildPlan) (specbuild.ImageInfo, error) {
	none := specbuild.ImageInfo{}
	merged, err := config.MergeConfiguration(&p.conf, p.metadata.Config)
	if err != nil {
		return none, fmt.Errorf("merge devcontainer metadata: %w", err)
	}
	if err := b.check(merged); err != nil {
		return none, err
	}
	details, err := b.inspect(ctx, p.base)
	if err != nil {
		return none, err
	}
	image, err := finalSettings(p, merged, details)
	if err != nil {
		return none, err
	}
	return b.buildFinal(ctx, p, image)
}

func (b Builder) check(merged *config.MergedDevContainerConfig) error {
	remote := make(map[string]string, len(merged.RemoteEnv))
	for key := range merged.RemoteEnv {
		remote[key] = ""
	}
	if err := spawnpolicy.Check(spawnpolicy.Settings{
		Privileged:   merged.Privileged != nil && *merged.Privileged,
		ContainerEnv: merged.ContainerEnv,
		RemoteEnv:    remote,
	}); err != nil {
		return fmt.Errorf("devcontainer image or feature settings: %w", err)
	}
	if slices.ContainsFunc(merged.Mounts, func(m *config.Mount) bool { return m.Type == "tmpfs" }) {
		b.warn("tmpfs mounts are kept on disk for the length of the job, not in memory")
	}
	if len(merged.CapAdd) != 0 || len(merged.SecurityOpt) != 0 {
		b.warn("capAdd and securityOpt from the image or features are not granted, " +
			"so debuggers that need them will not work")
	}
	return nil
}

func finalSettings(
	p *buildPlan,
	merged *config.MergedDevContainerConfig,
	details *config.ImageDetails,
) (finalImage, error) {
	image := finalImage{
		folder:      p.req.WorkspaceFolder,
		entrypoints: merged.Entrypoints,
		keepCommand: merged.OverrideCommand != nil && !*merged.OverrideCommand,
	}
	image.user = cmp.Or(merged.RemoteUser, merged.ContainerUser, details.Config.User, "root")
	if !imageUser.MatchString(image.user) {
		return image, errors.New("devcontainer user has an unsupported name")
	}
	volumes, err := volumeTargets(merged.Mounts)
	if err != nil {
		return image, err
	}
	image.volumes = volumes
	env, err := environment(merged, config.ListToObject(details.Config.Env))
	if err != nil {
		return image, err
	}
	image.env = env
	image.create = slices.Concat(
		merged.OnCreateCommands, merged.UpdateContentCommands, merged.PostCreateCommands)
	image.start = slices.Concat(merged.PostStartCommands, merged.PostAttachCommands)
	return image, nil
}

func volumeTargets(mounts []*config.Mount) ([]string, error) {
	var targets []string
	for _, mount := range mounts {
		if mount.Type == "bind" || !volumeTarget.MatchString(mount.Target) ||
			path.Clean(mount.Target) != mount.Target {
			return nil, &spawnpolicy.Refusal{Reason: spawnpolicy.ReasonMount, Field: "mounts"}
		}
		targets = append(targets, mount.Target)
	}
	return targets, nil
}

func environment(
	merged *config.MergedDevContainerConfig,
	imageEnv map[string]string,
) (map[string]string, error) {
	var container map[string]string
	if err := config.SubstituteContainerEnv(imageEnv, merged.ContainerEnv, &container); err != nil {
		return nil, fmt.Errorf("resolve containerEnv: %w", err)
	}
	known := maps.Clone(imageEnv)
	maps.Copy(known, container)
	declared := make(map[string]string)
	for key, value := range merged.RemoteEnv {
		if value != nil {
			declared[key] = *value
		}
	}
	var remote map[string]string
	if err := config.SubstituteContainerEnv(known, declared, &remote); err != nil {
		return nil, fmt.Errorf("resolve remoteEnv: %w", err)
	}
	env := make(map[string]string)
	maps.Copy(env, container)
	maps.Copy(env, remote)
	for key, value := range env {
		if !envName.MatchString(key) || strings.ContainsAny(value, "\r\n\x00") {
			return nil, &spawnpolicy.Refusal{Reason: spawnpolicy.ReasonEnv, Field: "containerEnv"}
		}
	}
	return env, nil
}

var envEscaper = strings.NewReplacer(`\`, `\\`, `"`, `\"`, `$`, `\$`)

func (f finalImage) dockerfile(base string) (string, error) {
	var b strings.Builder
	user := shellescape.Quote(f.user)
	fmt.Fprintf(&b, "FROM %s\nUSER root\n", base)
	fmt.Fprintf(&b, "COPY scripts/ %s/\n", scriptDir)
	fmt.Fprintf(&b, "COPY workspace/ %s/\n", f.folder)
	owned := append([]string{f.folder}, f.volumes...)
	for i := range owned {
		owned[i] = shellescape.Quote(owned[i])
	}
	name, group, grouped := strings.Cut(f.user, ":")
	owner := fmt.Sprintf(`"$(id -u %[1]s):$(id -g %[1]s)"`, shellescape.Quote(name))
	if grouped {
		owner = shellescape.Quote(name + ":" + group)
	}
	paths := strings.Join(owned, " ")
	fmt.Fprintf(&b, "RUN mkdir -p %s && chown -R %s %s\n", paths, owner, paths)
	for _, key := range slices.Sorted(maps.Keys(f.env)) {
		fmt.Fprintf(&b, "ENV %s=\"%s\"\n", key, envEscaper.Replace(f.env[key]))
	}
	fmt.Fprintf(&b, "USER %s\nWORKDIR %s\n", user, f.folder)
	fmt.Fprintf(&b, "RUN [\"/bin/sh\", \"%s/%s\"]\n", scriptDir, setupScript)
	if len(f.volumes) != 0 {
		volumes, err := json.Marshal(f.volumes)
		if err != nil {
			return "", err
		}
		fmt.Fprintf(&b, "VOLUME %s\n", volumes)
	}
	if !f.keepCommand {
		fmt.Fprintf(&b, "ENTRYPOINT [\"/bin/sh\", \"%s/%s\"]\n", scriptDir, startScript)
	}
	return b.String(), nil
}

func (f finalImage) scripts() map[string]string {
	header := "#!/bin/sh\nset -e\ncd " + shellescape.Quote(f.folder) + "\n"
	var start strings.Builder
	start.WriteString("#!/bin/sh\n")
	for _, entry := range f.entrypoints {
		fmt.Fprintf(&start, "%s &\n", shellescape.Quote(entry))
	}
	start.WriteString("trap 'exit 0' TERM INT\nwhile :; do sleep 86400 & wait $!; done\n")
	return map[string]string{
		setupScript: header + commands(f.create, ""),
		runScript:   header + commands(f.start, " >&2") + "exec \"$@\"\n",
		startScript: start.String(),
	}
}

func commands(hooks []types.LifecycleHook, redirect string) string {
	var b strings.Builder
	for _, hook := range hooks {
		for _, name := range slices.Sorted(maps.Keys(hook)) {
			command := hook[name]
			switch {
			case len(command) == 0:
				continue
			case len(command) == 1:
				fmt.Fprintf(&b, "/bin/sh -c %s%s\n", shellescape.Quote(command[0]), redirect)
			default:
				fmt.Fprintf(&b, "%s%s\n", shellescape.QuoteCommand(command), redirect)
			}
		}
	}
	return b.String()
}

func RunPrefix() []string {
	return []string{"/bin/sh", scriptDir + "/" + runScript}
}

func (b Builder) buildFinal(
	ctx context.Context,
	p *buildPlan,
	image finalImage,
) (specbuild.ImageInfo, error) {
	none := specbuild.ImageInfo{}
	contextDir := filepath.Join(b.Dir, "final")
	dockerfile, err := stageContext(contextDir, p.base, image)
	if err != nil {
		return none, err
	}
	workspace := filepath.Join(contextDir, "workspace")
	if err := os.Rename(p.req.SourceDir, workspace); err != nil {
		return none, fmt.Errorf("stage workspace checkout: %w", err)
	}
	tag := b.ownTag(p, workspaceStage)
	err = b.Docker.Stream(ctx, "build", "--tag", tag, "--file", dockerfile, contextDir)
	if err != nil {
		return none, fmt.Errorf("build workspace image (lifecycle commands run here): %w", err)
	}
	details, err := b.inspect(ctx, tag)
	if err != nil {
		return none, err
	}
	return specbuild.ImageInfo{
		ID:         details.ID,
		ExecPrefix: RunPrefix(),
	}, nil
}

func stageContext(contextDir, base string, image finalImage) (string, error) {
	scripts := filepath.Join(contextDir, "scripts")
	if err := os.MkdirAll(scripts, 0o750); err != nil {
		return "", err
	}
	if err := os.Chmod(scripts, 0o755); err != nil { // #nosec G302 -- the workspace user reads it.
		return "", err
	}
	for name, content := range image.scripts() {
		if err := writeScript(filepath.Join(scripts, name), content); err != nil {
			return "", err
		}
	}
	content, err := image.dockerfile(base)
	if err != nil {
		return "", err
	}
	dockerfile := filepath.Join(contextDir, "Dockerfile")
	return dockerfile, os.WriteFile(dockerfile, []byte(content), 0o600)
}

func writeScript(name, content string) error {
	if err := os.WriteFile(name, []byte(content), 0o600); err != nil {
		return err
	}
	return os.Chmod(name, 0o755) // #nosec G302 -- the workspace user runs these scripts.
}
