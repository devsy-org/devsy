package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/devcontainer/setup"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/spf13/cobra"
)

type StartupPlan struct {
	Source           string           `json:"source"`
	HostRequirements planRequirements `json:"hostRequirements"`
	Privileged       bool             `json:"privileged"`
	Capabilities     []string         `json:"capabilities"`
	MountKinds       []string         `json:"mountKinds"`
	Lifecycle        []planStep       `json:"lifecycle"`
	WaitFor          string           `json:"waitFor"`
	OtherAccess      bool             `json:"otherAccessDeclared"`
}

type planRequirements struct {
	CPUs    int    `json:"cpus,omitempty"`
	Memory  string `json:"memory,omitempty"`
	Storage string `json:"storage,omitempty"`
	GPU     string `json:"gpu,omitempty"`
}

type planStep struct {
	Name             string `json:"name"`
	Location         string `json:"location"`
	Declared         bool   `json:"declared"`
	BeforeConnection bool   `json:"beforeConnection"`
}

type planCommand struct {
	folder string
	config string
	flags  *flags.GlobalFlags
}

func newPlanCmd(f *flags.GlobalFlags) *cobra.Command {
	p := &planCommand{flags: f}
	c := &cobra.Command{
		Use:   "plan [folder]",
		Short: "Preview declared devcontainer startup behavior",
		Args:  p.validateFolder,
		RunE:  p.run,
		ValidArgsFunction: func(cmd *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
			if len(args) > 0 || cmd.Flags().Changed(names.WorkspaceFolder) {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			return nil, cobra.ShellCompDirectiveFilterDirs
		},
	}
	cliflags.Add(c,
		cliflags.String(&p.folder, names.WorkspaceFolder, "", "Path to the workspace folder"),
		cliflags.String(&p.config, names.Config, "", "Path to a specific devcontainer.json"),
	)
	_ = c.MarkFlagDirname(names.WorkspaceFolder)
	return c
}

func (p *planCommand) validateFolder(c *cobra.Command, args []string) error {
	if len(args) > 1 {
		return errors.New(
			"specify exactly one folder, either as an argument or with --workspace-folder",
		)
	}
	if len(args) > 0 && c.Flags().Changed(names.WorkspaceFolder) {
		return errors.New("specify either a folder argument or --workspace-folder, not both")
	}
	if strings.TrimSpace(p.source(args)) == "" {
		return errors.New("specify a nonempty folder argument or --workspace-folder")
	}
	return nil
}

func (p *planCommand) source(args []string) string {
	if len(args) == 1 {
		return args[0]
	}
	return p.folder
}

func (p *planCommand) run(c *cobra.Command, args []string) error {
	plan, err := PlanStartup(p.source(args), p.config)
	if err != nil {
		return err
	}
	mode, err := output.ResolveMode(p.flags.ResultFormat)
	if err != nil {
		return err
	}
	if mode == output.ModeJSON {
		return json.NewEncoder(c.OutOrStdout()).Encode(plan)
	}
	return writePlan(c, plan)
}

func PlanStartup(folder, configPath string) (StartupPlan, error) {
	cfg, err := devcconfig.ParseStaticDevContainerJSON(folder, configPath)
	if err != nil {
		return StartupPlan{}, err
	}
	return buildStartupPlan(cfg)
}

func writePlan(c *cobra.Command, plan StartupPlan) error {
	_, err := fmt.Fprintf(
		c.OutOrStdout(),
		"Source: %s\nHost requirements: CPUs %d, memory %s, storage %s, GPU %s\n"+
			"Privileged: %t\nCapabilities: %s\nMount kinds: %s\nOther access declared: %t\nWait for: %s\n",
		plan.Source,
		plan.HostRequirements.CPUs,
		plan.HostRequirements.Memory,
		plan.HostRequirements.Storage,
		plan.HostRequirements.GPU,
		plan.Privileged,
		strings.Join(plan.Capabilities, ", "),
		strings.Join(plan.MountKinds, ", "),
		plan.OtherAccess,
		plan.WaitFor,
	)
	if err != nil {
		return err
	}
	for _, step := range plan.Lifecycle {
		if _, err = fmt.Fprintf(
			c.OutOrStdout(),
			"%s: declared=%t location=%s beforeConnection=%t\n",
			step.Name,
			step.Declared,
			step.Location,
			step.BeforeConnection,
		); err != nil {
			return err
		}
	}
	return nil
}

func buildStartupPlan(cfg *devcconfig.DevContainerConfig) (StartupPlan, error) {
	p := StartupPlan{
		Source:       "unspecified",
		WaitFor:      string(setup.DefaultWaitFor),
		Capabilities: []string{},
		MountKinds:   []string{},
	}
	populateAccess(&p, cfg)
	if err := planHost(&p, cfg.HostRequirements); err != nil {
		return p, err
	}
	if err := planLifecycle(&p, cfg); err != nil {
		return p, err
	}
	return p, nil
}

func populateAccess(p *StartupPlan, cfg *devcconfig.DevContainerConfig) {
	switch {
	case len(cfg.DockerComposeFile) > 0:
		p.Source = "compose"
	case cfg.GetDockerfile() != "":
		p.Source = "dockerfile"
	case cfg.Image != "":
		p.Source = "image"
	}
	if cfg.Privileged != nil {
		p.Privileged = *cfg.Privileged
	}
	for _, capability := range cfg.CapAdd {
		p.Capabilities = append(p.Capabilities, safeCapability(capability))
	}
	populateMounts(p, cfg)
	p.OtherAccess = otherAccess(cfg) || p.Source == "compose"
}

func otherAccess(cfg *devcconfig.DevContainerConfig) bool {
	return len(cfg.RunArgs) > 0 || len(cfg.SecurityOpt) > 0 || len(cfg.Features) > 0
}

func populateMounts(p *StartupPlan, cfg *devcconfig.DevContainerConfig) {
	for _, mount := range cfg.Mounts {
		if mount != nil {
			p.MountKinds = append(p.MountKinds, safeMountKind(mount.Type))
		}
	}
	if cfg.WorkspaceMount != nil {
		p.MountKinds = append(
			p.MountKinds,
			safeMountKind(devcconfig.ParseMount(*cfg.WorkspaceMount).Type),
		)
	}
}

func safeMountKind(kind string) string {
	switch kind {
	case "bind", "volume", "tmpfs", "npipe", "cluster":
		return kind
	default:
		return "unknown"
	}
}

func safeCapability(capability string) string {
	name := strings.TrimPrefix(strings.ToUpper(capability), "CAP_")
	allowed := " ALL CHOWN DAC_OVERRIDE DAC_READ_SEARCH FOWNER FSETID KILL SETGID SETUID SETPCAP " +
		"LINUX_IMMUTABLE NET_BIND_SERVICE NET_BROADCAST NET_ADMIN NET_RAW IPC_LOCK IPC_OWNER " +
		"SYS_MODULE SYS_RAWIO SYS_CHROOT SYS_PTRACE SYS_PACCT SYS_ADMIN SYS_BOOT SYS_NICE " +
		"SYS_RESOURCE SYS_TIME SYS_TTY_CONFIG MKNOD LEASE AUDIT_WRITE AUDIT_CONTROL SETFCAP " +
		"MAC_OVERRIDE MAC_ADMIN SYSLOG WAKE_ALARM BLOCK_SUSPEND AUDIT_READ PERFMON BPF CHECKPOINT_RESTORE "
	if name != "" && !strings.Contains(name, " ") && strings.Contains(allowed, " "+name+" ") {
		return strings.ToUpper(capability)
	}
	return "unknown"
}

func planHost(p *StartupPlan, h *devcconfig.HostRequirements) error {
	if h == nil {
		return nil
	}
	p.HostRequirements.CPUs = h.CPUs
	for _, v := range []struct {
		source string
		target *string
	}{{h.Memory, &p.HostRequirements.Memory}, {h.Storage, &p.HostRequirements.Storage}} {
		if v.source != "" {
			if _, err := devcconfig.ParseSizeToBytes(v.source); err != nil {
				return errors.New("invalid host requirement")
			}
			*v.target = v.source
		}
	}
	if h.GPU != nil {
		switch h.GPU.Value {
		case "true", "false", "optional":
			p.HostRequirements.GPU = h.GPU.Value
		default:
			p.HostRequirements.GPU = "specified"
		}
	}
	return nil
}

func planLifecycle(p *StartupPlan, cfg *devcconfig.DevContainerConfig) error {
	if cfg.WaitFor != "" {
		p.WaitFor = cfg.WaitFor
	}
	phases := []setup.LifecyclePhase{
		setup.PhaseInitializeCommand, setup.PhaseOnCreate, setup.PhaseUpdateContent,
		setup.PhasePostCreate, setup.PhasePostStart, setup.PhasePostAttach,
	}
	boundary := slices.Index(phases, setup.LifecyclePhase(p.WaitFor))
	if boundary < 0 {
		return errors.New("invalid waitFor")
	}
	counts := []int{
		len(cfg.InitializeCommand), len(cfg.OnCreateCommand), len(cfg.UpdateContentCommand),
		len(cfg.PostCreateCommand), len(cfg.PostStartCommand), len(cfg.PostAttachCommand),
	}
	for i, phase := range phases {
		location := "container"
		if phase == setup.PhaseInitializeCommand {
			location = "host"
		}
		p.Lifecycle = append(p.Lifecycle, planStep{
			Name: string(
				phase,
			),
			Location:         location,
			Declared:         counts[i] > 0,
			BeforeConnection: i <= boundary,
		})
	}
	return nil
}
