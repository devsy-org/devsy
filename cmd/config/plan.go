package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/devcontainer/jsoncdepth"
	"github.com/devsy-org/devsy/internal/devcontainer/setup"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/output"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/spf13/cobra"
	"github.com/tailscale/hujson"
)

type startupPlan struct {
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
		Use:   "plan",
		Short: "Preview declared devcontainer startup behavior",
		Args:  cobra.NoArgs,
		RunE:  p.run,
	}
	cliflags.Add(c,
		cliflags.String(&p.folder, names.WorkspaceFolder, "", "Path to the workspace folder"),
		cliflags.String(&p.config, names.Config, "", "Path to a specific devcontainer.json"),
	)
	_ = c.MarkFlagRequired(names.WorkspaceFolder)
	return c
}

func (p *planCommand) run(c *cobra.Command, _ []string) error {
	plan, err := p.load()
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

func (p *planCommand) load() (startupPlan, error) {
	info, err := os.Stat(p.folder)
	if err != nil || !info.IsDir() {
		return startupPlan{}, errors.New("workspace folder is not a directory")
	}
	path, err := devcconfig.ResolveDevContainerPath(
		p.folder,
		p.config,
		devcconfig.ParseOptions{Selector: devcconfig.SelectSingle(p.folder)},
	)
	if err != nil {
		return startupPlan{}, errors.New("cannot select devcontainer configuration")
	}
	if path == "" {
		return startupPlan{}, errors.New("no devcontainer configuration found")
	}
	data, err := os.ReadFile(path) //nolint:gosec // the user selected this configuration
	if err != nil {
		return startupPlan{}, errors.New("cannot read devcontainer configuration")
	}
	return parseStartupPlan(data)
}

func writePlan(c *cobra.Command, plan startupPlan) error {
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

func parseStartupPlan(data []byte) (startupPlan, error) {
	p := startupPlan{
		Source:       "unspecified",
		WaitFor:      string(setup.DefaultWaitFor),
		Capabilities: []string{},
		MountKinds:   []string{},
	}
	normalized, err := normalizePlanJSON(data)
	if err != nil {
		return p, errors.New("invalid devcontainer configuration")
	}
	var cfg *devcconfig.DevContainerConfig
	if json.Unmarshal(normalized, &cfg) != nil || cfg == nil {
		return p, errors.New("invalid devcontainer configuration")
	}
	if !cfg.Extends.IsEmpty() {
		return p, errors.New("startup plans do not support extends")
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

func normalizePlanJSON(data []byte) ([]byte, error) {
	if err := jsoncdepth.Check(data, jsoncdepth.DefaultMaxDepth); err != nil {
		return nil, err
	}
	return hujson.Standardize(data)
}

func populateAccess(p *startupPlan, cfg *devcconfig.DevContainerConfig) {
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

func populateMounts(p *startupPlan, cfg *devcconfig.DevContainerConfig) {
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

func planHost(p *startupPlan, h *devcconfig.HostRequirements) error {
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

func planLifecycle(p *startupPlan, cfg *devcconfig.DevContainerConfig) error {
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
