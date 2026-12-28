package clientimplementation

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/options"
	"github.com/devsy-org/devsy/internal/secretmask"
	"github.com/devsy-org/devsy/internal/telemetry"
	"github.com/devsy-org/devsy/internal/transport"
	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/logging/redact"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
)

func NewMachineClient(
	devsyConfig *config.Config,
	provider *provider.ProviderConfig,
	machine *provider.Machine,
) (client.MachineClient, error) {
	if !provider.IsMachineProvider() {
		log.Error("provider is not a machine provider")
		return nil, fmt.Errorf("Provider is not a machine provider. Use another provider")
	} else if machine == nil {
		return nil, fmt.Errorf(
			"Machine does not exist. Perhaps it was deleted without the workspace being deleted",
		)
	}

	mc := &machineClient{
		devsyConfig: devsyConfig,
		config:      provider,
		machine:     machine,
	}
	mc.executor = &machineExecutor{client: mc}

	return mc, nil
}

type machineClient struct {
	devsyConfig *config.Config
	config      *provider.ProviderConfig
	machine     *provider.Machine
	executor    *machineExecutor
}

// machineExecutor handles command execution with common patterns.
type machineExecutor struct {
	client *machineClient
}

// execConfig defines how to execute a machine command.
type execConfig struct {
	name             string
	command          types.StrArray
	stdout           io.Writer
	stderr           io.Writer
	extraEnv         map[string]string
	stdin            io.Reader
	closeInputOnExit io.Closer
	rawStdout        bool
	withProgress     bool
	startMsg         string
	doneMsg          string
}

func (e *machineExecutor) execute(ctx context.Context, cfg execConfig) error {
	var done chan struct{}
	if cfg.withProgress {
		done = scheduleLogMessage("Devsy " + cfg.name + " operation is in progress")
		defer close(done)
	}

	if cfg.startMsg != "" {
		log.Infof(cfg.startMsg)
	}

	started := time.Now()
	defer func() {
		telemetry.RecordProviderOperation(
			telemetry.ProviderKindMachine,
			cfg.name,
			time.Since(started),
		)
	}()

	err := RunCommandWithBinaries(ctx, WorkspaceCommandConfig{
		Command:              cfg.command,
		WorkspaceContextName: e.client.machine.Context,
		Machine:              e.client.machine,
		Options:              e.client.devsyConfig.ProviderOptions(e.client.config.Name),
		Config:               e.client.config,
		Stdout:               cfg.stdout,
		Stderr:               cfg.stderr,
		ExtraEnv:             cfg.extraEnv,
		Stdin:                cfg.stdin,
		closeInputOnExit:     cfg.closeInputOnExit,
		RawStdout:            cfg.rawStdout,
	})
	if err != nil {
		return err
	}

	if cfg.doneMsg != "" {
		log.Infof(cfg.doneMsg)
	}

	return nil
}

// lifecycleCommand executes a standard lifecycle operation (create/start/stop).
// lifecycleStep is one lifecycle command of a machine and its progress wording.
type lifecycleStep struct {
	name     string
	command  types.StrArray
	verb     string
	pastVerb string
}

func (e *machineExecutor) lifecycleCommand(ctx context.Context, step lifecycleStep) error {
	name, command := step.name, step.command
	verb, pastVerb := step.verb, step.pastVerb
	return e.executeReportingOutput(ctx, execConfig{
		name:         name,
		command:      command,
		withProgress: true,
		startMsg:     verb + " machine",
		doneMsg:      pastVerb + " machine",
	})
}

const (
	failureOutputLines = 5
	failureOutputBytes = 2048
)

func (e *machineExecutor) executeReportingOutput(ctx context.Context, cfg execConfig) error {
	passwords, options := e.providerSecrets()
	output := log.NewJSONLogStreamer(log.StreamerOptions{
		FallbackLevel: log.LevelInfo,
		CaptureLines:  failureOutputLines,
		CaptureBytes:  failureOutputBytes,
		Redactor: secretmask.Combine(
			secretmask.NewRedactor(passwords),
			secretmask.NewEnvironmentRedactor(options),
		),
	})
	cfg.stdout = output
	cfg.stderr = output

	err := e.execute(ctx, cfg)
	_ = output.Close()
	if err == nil {
		return nil
	}
	return withProviderOutput(err, output.ErrorOutput(), failureMasker(passwords, options))
}

func (e *machineExecutor) providerSecrets() (passwords, options []string) {
	values := provider.CombineOptions(
		nil,
		e.client.machine,
		e.client.devsyConfig.ProviderOptions(e.client.config.Name),
	)
	for name, value := range values {
		entry := name + "=" + value.Value
		options = append(options, entry)
		if option := e.client.config.Options[name]; option != nil && option.Password {
			passwords = append(passwords, entry)
		}
	}
	return passwords, options
}

func failureMasker(passwords, options []string) *redact.Redactor {
	values := make([]string, 0, len(passwords))
	for _, entry := range passwords {
		_, value, _ := strings.Cut(entry, "=")
		values = append(values, value)
	}
	return redact.New(redact.Options{
		Values:             values,
		Environment:        append(os.Environ(), options...),
		SplitExplicitLines: true,
	})
}

func withProviderOutput(err error, output string, masker *redact.Redactor) error {
	var lines []string
	for line := range strings.SplitSeq(masker.RedactDiagnostic(output), "\n") {
		if text := strings.TrimSpace(log.PlainText(line)); text != "" {
			lines = append(lines, text)
		}
	}
	if len(lines) == 0 {
		return err
	}
	return fmt.Errorf(
		"%w\nprovider output:\n%s",
		err,
		masker.RedactDiagnostic(strings.Join(lines, "\n")),
	)
}

func (s *machineClient) Provider() string {
	return s.config.Name
}

func (s *machineClient) Machine() string {
	return s.machine.ID
}

func (s *machineClient) MachineConfig() *provider.Machine {
	return provider.CloneMachine(s.machine)
}

func (s *machineClient) RefreshOptions(
	ctx context.Context,
	userOptionsRaw []string,
	reconfigure bool,
) error {
	userOptions, err := parseProviderOptions(s.config, userOptionsRaw)
	if err != nil {
		return err
	}

	machine, err := options.ResolveAndSaveOptionsMachine(ctx, options.ResolveMachineRequest{
		DevConfig:       s.devsyConfig,
		ProviderConfig:  s.config,
		OriginalMachine: s.machine,
		UserOptions:     userOptions,
	})
	if err != nil {
		return err
	}

	s.machine = machine
	return nil
}

func (s *machineClient) AgentPath() string {
	return options.ResolveAgentConfig(s.devsyConfig, s.config, nil, s.machine).Path
}

func (s *machineClient) AgentLocal() bool {
	return options.ResolveAgentConfig(
		s.devsyConfig,
		s.config,
		nil,
		s.machine,
	).Local == config.BoolTrue
}

func (s *machineClient) AgentURL() string {
	return options.ResolveAgentConfig(s.devsyConfig, s.config, nil, s.machine).DownloadURL
}

func (s *machineClient) Context() string {
	return s.machine.Context
}

func (s *machineClient) Create(ctx context.Context) error {
	return s.executor.lifecycleCommand(
		ctx,
		lifecycleStep{
			name:     "create",
			command:  s.config.Exec.Create,
			verb:     "creating",
			pastVerb: "created",
		},
	)
}

func (s *machineClient) Start(ctx context.Context) error {
	return s.executor.lifecycleCommand(
		ctx,
		lifecycleStep{
			name:     "start",
			command:  s.config.Exec.Start,
			verb:     "starting",
			pastVerb: "started",
		},
	)
}

func (s *machineClient) Stop(ctx context.Context, options client.StopOptions) error {
	return s.executor.lifecycleCommand(
		ctx,
		lifecycleStep{
			name:     "stop",
			command:  s.config.Exec.Stop,
			verb:     "stopping",
			pastVerb: "stopped",
		},
	)
}

func (s *machineClient) Command(ctx context.Context, commandOptions client.CommandOptions) error {
	return s.executor.execute(ctx, execConfig{
		name:      providerCommandAction,
		command:   s.config.Exec.Command,
		stdout:    commandOptions.Stdout,
		stderr:    commandOptions.Stderr,
		stdin:     commandOptions.Stdin,
		rawStdout: commandOptions.RawStdout,
		extraEnv: map[string]string{
			provider.CommandEnv: commandOptions.Command,
		},
	})
}

func (s *machineClient) OpenCommandTransport(
	ctx context.Context,
	opt client.CommandTransportOptions,
) (transport.ManagedConn, error) {
	return transport.OpenCallbackConn(
		ctx,
		func(ctx context.Context, stdin io.Reader, stdout io.Writer) error {
			return s.executor.execute(ctx, execConfig{
				name:             providerCommandAction,
				command:          s.config.Exec.Command,
				stdout:           stdout,
				stderr:           opt.Stderr,
				stdin:            stdin,
				closeInputOnExit: stdin.(io.Closer),
				rawStdout:        true,
				extraEnv: map[string]string{
					provider.CommandEnv: opt.Command,
				},
			})
		},
		transport.CallbackConnOptions{
			LocalAddr:  transport.NewAddr("machine"),
			RemoteAddr: transport.NewAddr("provider:" + s.Provider()),
		},
	)
}

func (s *machineClient) Status(
	ctx context.Context,
	options client.StatusOptions,
) (client.Status, error) {
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}

	err := s.executor.execute(ctx, execConfig{
		name:    "status",
		command: s.config.Exec.Status,
		stdout:  stdout,
		stderr:  io.MultiWriter(stderr, log.Writer(log.LevelInfo)),
	})
	if err != nil {
		return client.StatusNotFound, fmt.Errorf(
			"get status: %s%s",
			strings.TrimSpace(stdout.String()),
			strings.TrimSpace(stderr.String()),
		)
	}

	parsedStatus, err := client.ParseStatus(stdout.String())
	if err != nil {
		return client.StatusNotFound, err
	}

	return parsedStatus, nil
}

func (s *machineClient) Describe(ctx context.Context) (string, error) {
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}

	err := s.executor.execute(ctx, execConfig{
		name:    "describe",
		command: s.config.Exec.Describe,
		stdout:  stdout,
		stderr:  io.MultiWriter(stderr, log.Writer(log.LevelInfo)),
	})
	if err != nil {
		return client.DescriptionNotFound, fmt.Errorf(
			"describe: %s%s",
			strings.TrimSpace(stdout.String()),
			strings.TrimSpace(stderr.String()),
		)
	}

	return strings.TrimSpace(stdout.String()), nil
}

func (s *machineClient) Delete(ctx context.Context, options client.DeleteOptions) error {
	if options.GracePeriod != "" {
		if duration, err := time.ParseDuration(options.GracePeriod); err == nil {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, duration)
			defer cancel()
		}
	}

	err := s.executor.executeReportingOutput(ctx, execConfig{
		name:         "delete",
		command:      s.config.Exec.Delete,
		withProgress: true,
		startMsg:     "deleting machine",
		doneMsg:      "deleted machine",
	})

	if err != nil && !options.Force {
		return err
	}
	if err != nil {
		log.Errorf("failed to delete machine: machineId=%s, err=%v", s.machine.ID, err)
	}

	return DeleteMachineFolder(s.machine.Context, s.machine.ID)
}

func scheduleLogMessage(msg string) chan struct{} {
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-done:
				return
			case <-time.After(time.Second * 5):
				log.Info(msg)
			}
		}
	}()

	return done
}
