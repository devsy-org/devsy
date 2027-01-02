package pool

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"time"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

const (
	maxRunLine     = 64 << 10
	runConnect     = 5 * time.Second
	interruptCode  = 130
	poolExitFrame  = "exit"
	poolErrorFrame = "error"
)

type runOptions struct {
	file, agent, key, ref, prompt, patch string
	detach                               bool
	format                               string
}

func newRunCmd(resultFormat *string) *cobra.Command {
	var opts runOptions
	cmd := &cobra.Command{
		Use:          "run <pool>",
		Short:        "Run an agent through the local pool socket",
		Args:         cobra.ExactArgs(1),
		SilenceUsage: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt)
			defer stop()
			opts.format = *resultFormat
			if opts.prompt == stdinPrompt {
				path, remove, err := spoolPrompt(ctx, cmd.InOrStdin())
				if errors.Is(err, context.Canceled) {
					return &workspace.CommandExitError{Code: interruptCode}
				}
				if err != nil {
					return err
				}
				defer remove()
				opts.prompt = path
			}
			return opts.run(ctx, args[0], newRunOutput(cmd))
		},
	}
	cmd.Flags().StringVarP(&opts.file, names.File, "f", "pool.yaml", "Path to the pool file")
	cmd.Flags().StringVar(&opts.agent, "agent", "", "Agent name from the pool file")
	cmd.Flags().StringVar(&opts.key, requestIDFlag, "", "Request ID for replay and status lookup")
	cmd.Flags().StringVar(&opts.ref, "ref", "", "Pinned commit of the local checkout")
	cmd.Flags().
		StringVar(&opts.prompt, "prompt-file", "", "Read agent stdin from this file, or - for stdin")
	cmd.Flags().StringVar(&opts.patch, "patch", "",
		"Write the agent's file changes to this file, for use with git apply")
	cmd.Flags().BoolVar(&opts.detach, detachFlag, false,
		"Start the job and leave it running; read it later with pool logs")
	cmd.MarkFlagsMutuallyExclusive(detachFlag, "patch")
	return cmd
}

func (o runOptions) run(ctx context.Context, name string, out runOutput) error {
	root, err := poolRoot()
	if err != nil {
		return err
	}
	layout, err := session.NewLayout(root, name)
	if err != nil {
		return err
	}
	req, err := o.request(name)
	if err != nil {
		return err
	}
	if o.detach {
		err = startDetached(ctx, layout.SocketPath(), req, detachedOutput{o.format, out.stdout})
		if err != nil && ctx.Err() != nil {
			return &workspace.CommandExitError{Code: interruptCode}
		}
		return err
	}
	out.patch = &patchFile{path: o.patch}
	err = submitRun(ctx, layout.SocketPath(), req, out)
	if ctx.Err() != nil {
		return &workspace.CommandExitError{Code: interruptCode}
	}
	return out.patch.save(err)
}

type patchFile struct {
	path     string
	data     []byte
	received bool
	failure  string
}

func (p *patchFile) save(runErr error) error {
	var exit *workspace.CommandExitError
	if p.path == "" || runErr != nil && !errors.As(runErr, &exit) {
		return runErr
	}
	switch {
	case p.failure != "":
		return withFailure(runErr, fmt.Errorf("export workspace changes: %s", p.failure))
	case !p.received:
		return withFailure(runErr, errors.New("the pool returned no patch for this run"))
	}
	if err := writePatch(p.path, p.data); err != nil {
		return withFailure(runErr, err)
	}
	return runErr
}

func withFailure(runErr, failure error) error {
	if exit, ok := errors.AsType[*workspace.CommandExitError](runErr); ok {
		return &workspace.CommandExitError{
			Code: exit.Code, Cause: errors.Join(exit.Cause, failure),
		}
	}
	return failure
}

func writePatch(path string, data []byte) (err error) {
	if info, statErr := os.Stat(path); statErr == nil && !info.Mode().IsRegular() {
		return os.WriteFile(path, data, 0o600)
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".patch-*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(file.Name()))
		}
	}()
	_, writeErr := file.Write(data)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

type runRequest struct {
	Version   int      `json:"v"`
	Op        string   `json:"op"`
	RequestID string   `json:"request_id,omitempty"`
	Ref       string   `json:"ref,omitempty"`
	Prompt    string   `json:"prompt_file,omitempty"`
	Patch     bool     `json:"patch,omitempty"`
	Detach    bool     `json:"detach,omitempty"`
	AgentName string   `json:"agent_name,omitempty"`
	Agent     runAgent `json:"agent"`
}

type runAgent struct {
	Argv []string          `json:"argv"`
	Env  map[string]string `json:"env,omitempty"`
}

func (o runOptions) request(name string) (runRequest, error) {
	conf, err := loadPool(o.file)
	if err != nil {
		return runRequest{}, err
	}
	if conf.Metadata.Name != name {
		return runRequest{}, errors.New("pool name does not match the pool file")
	}
	agent, ok := conf.Spec.Agents[o.agent]
	if !ok {
		return runRequest{}, errors.New("--agent must name an agent in the pool file")
	}
	prompt := o.prompt
	if prompt != "" {
		prompt, err = filepath.Abs(prompt)
		if err != nil {
			return runRequest{}, errors.New("could not resolve prompt file path")
		}
	}
	return runRequest{
		Version: 1, Op: "run", RequestID: o.key, Ref: o.ref, Prompt: prompt, Patch: o.patch != "",
		AgentName: o.agent, Detach: o.detach,
		Agent: runAgent{Argv: agent.Command, Env: agent.Env},
	}, nil
}

func newRunOutput(cmd *cobra.Command) runOutput {
	return runOutput{stdout: cmd.OutOrStdout(), stderr: cmd.ErrOrStderr()}
}

type runOutput struct {
	stdout, stderr io.Writer
	patch          *patchFile
}

func submitRun(ctx context.Context, socket string, req runRequest, out runOutput) error {
	line, err := json.Marshal(req)
	if err != nil {
		return err
	}
	if len(line) > maxRunLine {
		return errors.New("pool run request exceeds 64 KiB")
	}
	conn, closeConn, err := sendRequest(ctx, socket, line)
	if err != nil {
		return err
	}
	defer closeConn()
	return out.readFrames(conn)
}

func sendRequest(ctx context.Context, socket string, line []byte) (net.Conn, func(), error) {
	conn, err := (&net.Dialer{Timeout: runConnect}).DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, nil, fmt.Errorf("connect to local pool: %w", err)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	closeConn := func() {
		stop()
		_ = conn.Close()
	}
	err = conn.SetWriteDeadline(time.Now().Add(runConnect))
	if err == nil {
		_, err = conn.Write(append(line, '\n'))
	}
	if err != nil {
		closeConn()
		return nil, nil, err
	}
	return conn, closeConn, nil
}

type runFrame struct {
	Type    string          `json:"type"`
	Code    json.RawMessage `json:"code"`
	Message string          `json:"message"`
	Data    []byte          `json:"data"`
}

func (o runOutput) readFrames(r io.Reader) error {
	lines := bufio.NewScanner(r)
	lines.Buffer(make([]byte, 4096), maxRunLine)
	for lines.Scan() {
		var frame runFrame
		if err := json.Unmarshal(lines.Bytes(), &frame); err != nil {
			return errors.New("invalid pool run frame")
		}
		if frame.Type == poolExitFrame {
			if frame.Message != "" {
				_, _ = fmt.Fprintln(o.stderr, "pool run: "+frame.Message)
			}
			return frame.exit()
		}
		if err := o.writeFrame(frame); err != nil {
			return err
		}
	}
	return errors.Join(errors.New("pool closed without a run result"), lines.Err())
}

func (o runOutput) writeFrame(f runFrame) error {
	switch f.Type {
	case "accepted", "state", "patch", "patch_error":
		o.patch.add(f)
		return nil
	case "stdout":
		_, err := o.stdout.Write(f.Data)
		return err
	case "stderr":
		_, err := o.stderr.Write(f.Data)
		return err
	case poolErrorFrame:
		var code string
		if err := json.Unmarshal(f.Code, &code); err != nil || code == "" {
			return errors.New("invalid pool run error frame")
		}
		return &clierr.CLIError{
			Code:    clierr.Code(code),
			Message: fmt.Sprintf("pool run: %s: %s", code, f.Message),
		}
	default:
		return errors.New("unknown pool run frame")
	}
}

func (p *patchFile) add(f runFrame) {
	if p == nil {
		return
	}
	switch f.Type {
	case "patch_error":
		p.failure = f.Message
	case "patch":
		p.received = true
		p.data = append(p.data, f.Data...)
	}
}

func (f runFrame) exit() error {
	var code *int
	if err := json.Unmarshal(f.Code, &code); err != nil || code == nil || *code < 0 || *code > 255 {
		return errors.New("invalid pool run exit code")
	}
	if *code == 0 {
		return nil
	}
	return &workspace.CommandExitError{Code: *code}
}
