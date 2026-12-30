package devsy

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"time"
)

const cmdWorkspace = "workspace"

type State string

const (
	StateRunning      State = "Running"
	StateStopped      State = "Stopped"
	StateBusy         State = "Busy"
	StateNotFound     State = "NotFound"
	StateProvisioning State = "Provisioning"
	StateFailed       State = "Failed"
)

type CreateOptions struct {
	Name           string
	Source         string
	Provider       string
	Devcontainer   string
	MachineProfile string
	Env            map[string]string
	ExpiresAfter   time.Duration
	DeleteOnExpiry bool
	TrustSource    bool
	Log            io.Writer
}

type StartOptions struct {
	TrustSource bool
	Log         io.Writer
}

type Workspace struct {
	Name        string
	ContainerID string
	User        string
	Folder      string
	RunID       string
}

type Summary struct {
	Name     string
	Provider string
	Created  time.Time
	LastUsed time.Time
}

type providerRef struct {
	Name string `json:"name"`
}

type listEntry struct {
	ID       string      `json:"id"`
	Provider providerRef `json:"provider"`
	Created  time.Time   `json:"creationTimestamp"`
	LastUsed time.Time   `json:"lastUsed"`
}

type DeleteOptions struct {
	Force bool
}

var trustFlags = map[bool]string{true: "--trust", false: "--require-trust"}

func (c *Client) Create(ctx context.Context, opts CreateOptions) (*Workspace, error) {
	if err := c.checkCreate(ctx, opts); err != nil {
		return nil, err
	}
	workspace, err := c.up(ctx, upRequest{
		name:     opts.Name,
		provider: opts.Provider,
		args: append(
			append(opts.flags(), trustFlags[opts.TrustSource]),
			opts.sourceArgs()...),
		log: opts.Log,
	})
	if errors.Is(err, ErrUntrusted) {
		_ = c.Delete(ctx, opts.Name, DeleteOptions{Force: true})
	}
	return workspace, err
}

func (c *Client) checkCreate(ctx context.Context, opts CreateOptions) error {
	if err := checkName(opts.Name); err != nil {
		return err
	}
	if opts.Source == "" {
		return errors.New("a source is required: a repository URL, a folder or image:<ref>")
	}
	_, err := c.Status(ctx, opts.Name)
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	return &Error{
		Code:    CodeWorkspaceNameTaken,
		Message: fmt.Sprintf("workspace %q already exists", opts.Name),
		Hint:    "use Start, or Delete it first",
	}
}

var typedSource = regexp.MustCompile(`^(git|image|local|container|snapshot):`)

func (opts CreateOptions) sourceArgs() []string {
	if typedSource.MatchString(opts.Source) {
		return []string{"--source=" + opts.Source}
	}
	return []string{"--", opts.Source}
}

func (opts CreateOptions) flags() []string {
	args := []string{"--id=" + opts.Name}
	if opts.Devcontainer != "" {
		args = append(args, "--devcontainer="+opts.Devcontainer)
	}
	if opts.MachineProfile != "" {
		args = append(args, "--machine-profile="+opts.MachineProfile)
	}
	for _, key := range slices.Sorted(maps.Keys(opts.Env)) {
		args = append(args, "--workspace-env="+key+"="+opts.Env[key])
	}
	if opts.ExpiresAfter > 0 {
		args = append(args, "--expires-after="+opts.ExpiresAfter.String())
	}
	if opts.DeleteOnExpiry {
		args = append(args, "--on-expiry=delete")
	}
	return args
}

func (c *Client) Start(ctx context.Context, name string, opts StartOptions) (*Workspace, error) {
	if _, err := c.Status(ctx, name); err != nil {
		return nil, err
	}
	return c.up(ctx, upRequest{
		name: name,
		args: []string{trustFlags[opts.TrustSource], "--", name},
		log:  opts.Log,
	})
}

type upRequest struct {
	name     string
	provider string
	args     []string
	log      io.Writer
}

func (c *Client) up(ctx context.Context, req upRequest) (*Workspace, error) {
	upArgs := []string{cmdWorkspace, "up", "--ide=none", "--ssh-configure=false"}
	out, err := c.run(ctx, invocation{
		provider: req.provider,
		args:     append(upArgs, req.args...),
		stderr:   req.log,
	})
	if err != nil {
		return nil, err
	}
	result := lastEnvelope(out, "result")
	if result == nil {
		return nil, errors.New("devsy: workspace up returned no result")
	}
	return &Workspace{
		Name:        req.name,
		ContainerID: result.ContainerID,
		User:        result.RemoteUser,
		Folder:      result.RemoteWorkspaceFolder,
		RunID:       result.RunID,
	}, nil
}

func (c *Client) Status(ctx context.Context, name string) (State, error) {
	if err := checkName(name); err != nil {
		return "", err
	}
	out, err := c.run(ctx, invocation{args: []string{cmdWorkspace, cmdStatus, name}})
	if err != nil {
		return "", err
	}
	var status struct {
		State State `json:"state"`
	}
	if err := json.Unmarshal(out, &status); err != nil {
		return "", fmt.Errorf("devsy: read workspace status: %w", err)
	}
	return status.State, nil
}

func (c *Client) List(ctx context.Context) ([]Summary, error) {
	out, err := c.run(ctx, invocation{args: []string{cmdWorkspace, "list", "--skip-platform"}})
	if err != nil {
		return nil, err
	}
	var entries []listEntry
	if err := json.Unmarshal(out, &entries); err != nil {
		return nil, fmt.Errorf("devsy: read workspace list: %w", err)
	}
	workspaces := make([]Summary, 0, len(entries))
	for _, e := range entries {
		workspaces = append(workspaces, Summary{
			Name:     e.ID,
			Provider: e.Provider.Name,
			Created:  e.Created,
			LastUsed: e.LastUsed,
		})
	}
	return workspaces, nil
}

func (c *Client) Stop(ctx context.Context, name string) error {
	if err := checkName(name); err != nil {
		return err
	}
	_, err := c.run(ctx, invocation{args: []string{cmdWorkspace, "stop", name}})
	return err
}

func (c *Client) Delete(ctx context.Context, name string, opts DeleteOptions) error {
	if err := checkName(name); err != nil {
		return err
	}
	args := []string{cmdWorkspace, "delete", name}
	if opts.Force {
		args = append(args, "--force")
	}
	_, err := c.run(ctx, invocation{args: args})
	return err
}
