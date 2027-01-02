package driver

import (
	"context"
	"errors"
	"io"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
)

// Driver is the default interface for Devsy drivers.
type Driver interface {
	// FindDevContainer returns a running devcontainer details
	FindDevContainer(ctx context.Context, workspaceID string) (*config.ContainerDetails, error)

	// CommandDevContainer runs the given command inside the devcontainer
	CommandDevContainer(ctx context.Context, params *CommandParams) error

	// TargetArchitecture returns the architecture of the container runtime. e.g. amd64 or arm64
	TargetArchitecture(ctx context.Context, workspaceID string) (string, error)

	// DeleteDevContainer deletes the devcontainer
	DeleteDevContainer(ctx context.Context, workspaceID string) error

	// StartDevContainer starts the devcontainer
	StartDevContainer(ctx context.Context, workspaceID string) error

	// StopDevContainer stops the devcontainer
	StopDevContainer(ctx context.Context, workspaceID string) error

	// GetContainerLogs returns the logs of the devcontainer
	GetDevContainerLogs(
		ctx context.Context,
		workspaceID string,
		stdout io.Writer,
		stderr io.Writer,
	) error
}

// RunOptionsDriver is a capability interface for drivers that run a devcontainer
// directly from RunOptions. These drivers delegate container management to an
// external orchestrator (e.g. a Kubernetes pod or a custom command) rather than
// building and running a local OCI image; image runtimes use ImageRunner instead.
type RunOptionsDriver interface {
	Driver

	// RunDevContainer runs a devcontainer
	RunDevContainer(ctx context.Context, workspaceID string, options *RunOptions) error
}

// WorkspaceChowner is a capability interface for drivers whose workspace bind
// mount is root-owned in the guest, so the agent must chown it to the remote
// user during setup rather than relying on a UID remap.
type WorkspaceChowner interface {
	RequiresWorkspaceChown() bool
}

type ImageDetailsRequest struct {
	ImageName         string
	UnsupportedReason string
}

type ImageDetailsDriver interface {
	ImageDetails(request ImageDetailsRequest) (*config.ImageDetails, error)
}

// ManagedLifecycleDriver identifies drivers that can run the container's main
// process as the Devsy daemon. Actual ownership also depends on the run topology.
type ManagedLifecycleDriver interface {
	ManagedLifecycle() bool
	SetLifecycleShutdownAction(shutdownAction string)
}

type HostFileMountDriver interface {
	SupportsHostFileMounts() bool
}

type IdleStopDriver interface {
	StopsWithMainProcess() bool
}

// ReprovisioningDriver is a capability interface for drivers that can reprovision
// an existing devcontainer in place. Reprovisioning re-runs the container, so it
// embeds RunOptionsDriver.
type ReprovisioningDriver interface {
	RunOptionsDriver

	// CanReprovision returns true if the driver can reprovision the devcontainer
	CanReprovision() bool
}

type ArgvExecDriver interface {
	Driver
	CommandContainerArgv(
		ctx context.Context,
		workspaceID string,
		argv []string,
		streams Streams,
	) error
}

type MountDeliveryDriver interface {
	Driver
	RequiresMountStreaming() bool
}

// Drivers without an explicit mount policy retain streamed delivery.
func DriverRequiresMountStreaming(d Driver) bool {
	if policy, ok := d.(MountDeliveryDriver); ok {
		return policy.RequiresMountStreaming()
	}
	return true
}

type RecreateMode string

const (
	RecreateDelete RecreateMode = "delete"
	RecreateStop   RecreateMode = "stop"
	// RecreateOnRun lets the driver validate final run options before replacing the container.
	RecreateOnRun RecreateMode = "on-run"
)

type RecreatePolicyDriver interface {
	Driver
	RecreateMode() RecreateMode
}

func DriverRecreateMode(d Driver) RecreateMode {
	if policy, ok := d.(RecreatePolicyDriver); ok {
		return policy.RecreateMode()
	}
	return RecreateStop
}

type ComposeUserNamespacer interface {
	ComposeUserNamespace(ctx context.Context, user string) string
}

func ComposeUserNamespace(ctx context.Context, d Driver, user string) string {
	if namespacer, ok := d.(ComposeUserNamespacer); ok {
		return namespacer.ComposeUserNamespace(ctx, user)
	}
	return ""
}

// Drivers without an explicit ownership policy retain workspace chown.
func DriverRequiresWorkspaceChown(d Driver) bool {
	if policy, ok := d.(WorkspaceChowner); ok {
		return policy.RequiresWorkspaceChown()
	}
	return true
}

const (
	MountTypeBind   = "bind"
	MountTypeVolume = "volume"
	MountTypeTmpfs  = "tmpfs"
)

// MountCapableDriver is implemented by drivers that can report which mount
// types they support. Drivers that do not implement it are assumed to support
// the bind/volume/tmpfs types the docker driver has always handled.
type MountCapableDriver interface {
	Driver

	SupportsMountType(mountType string) bool
}

// DriverSupportsMountType reports whether the driver can honor mountType,
// defaulting to true for drivers that do not advertise the capability.
func DriverSupportsMountType(d Driver, mountType string) bool {
	if mc, ok := d.(MountCapableDriver); ok {
		return mc.SupportsMountType(mountType)
	}

	return true
}

// CommandParams holds the parameters for running a command inside a devcontainer.
type CommandParams struct {
	WorkspaceID string
	User        string
	Command     string
	Stdin       io.Reader
	Stdout      io.Writer
	Stderr      io.Writer
	// RawStdout preserves protocol bytes; text commands keep stdout redacted.
	// Protocol consumers must not log the unredacted stream.
	RawStdout bool
	// RequireRunning makes the call exec-only: it must not start, unpause or
	// restart anything, and returns ErrNotRunning when the workload is down.
	// Only drivers that implement RequireRunningDriver honor it.
	RequireRunning bool
}

// ErrNotRunning is returned by an exec-only call when the workload is not
// running.
var ErrNotRunning = errors.New("workspace is not running")

// RequireRunningDriver is implemented by drivers that enforce
// CommandParams.RequireRunning. Absence means the flag would be ignored, so
// callers must not use it.
type RequireRunningDriver interface {
	Driver

	SupportsRequireRunning() bool
}

// DriverSupportsRequireRunning reports whether d enforces exec-only calls.
func DriverSupportsRequireRunning(d Driver) bool {
	if rr, ok := d.(RequireRunningDriver); ok {
		return rr.SupportsRequireRunning()
	}

	return false
}

// Streams bundles the standard IO streams for an exec.
type Streams struct {
	Stdin  io.Reader
	Stdout io.Writer
	Stderr io.Writer
}

// RunOptions are the options for running a container.
type RunOptions struct {
	// UID is a unique identifier for this workspace
	UID string `json:"uid,omitempty"`

	// Image is the image to run
	Image string `json:"image,omitempty"`

	// User is the user to run the container as
	User string `json:"user,omitempty"`

	// RemoteUser is the developer identity for remote tooling and workspace ownership.
	RemoteUser string `json:"remoteUser,omitempty"`

	// Dockerless builds the developer filesystem inside the runner after creation.
	Dockerless bool `json:"dockerless,omitempty"`

	// ImageEntrypoint is set from inspected image metadata, never reconstructed from argv.
	ImageEntrypoint bool `json:"imageEntrypoint,omitempty"`

	// AllowRecreate authorizes replacing an existing VM and discarding its root disk.
	AllowRecreate bool `json:"allowRecreate,omitempty"`

	// Entrypoint is the entrypoint of the container
	Entrypoint string `json:"entrypoint,omitempty"`

	// Cmd are the cmd for the entrypoint
	Cmd []string `json:"cmd,omitempty"`

	// Env are additional environment variables to set
	Env map[string]string `json:"env,omitempty"`

	// CapAdd are additional capabilities for the container
	CapAdd []string `json:"capAdd,omitempty"`

	// SecurityOpt are additional security options
	SecurityOpt []string `json:"securityOpt,omitempty"`

	// Labels are labels to set on the container
	Labels []string `json:"labels,omitempty"`

	// Privileged indicates if the container should run with elevated permissions
	Privileged *bool `json:"privileged,omitempty"`

	// Init passes the --init flag when creating the container
	Init *bool `json:"init,omitempty"`

	// WorkspaceMount is the mount where the workspace should get mounted
	WorkspaceMount *config.Mount `json:"workspaceMount,omitempty"`

	// Mounts are additional mounts on the container. Supported are volume and bind mounts.
	// Bind mounts are expected to get copied from local to remote once. Volume mounts are expected
	// to be persisted for the lifetime of the container.
	Mounts []*config.Mount `json:"mounts,omitempty"`

	// Userns is the user namespace to use for the container
	Userns string `json:"userns,omitempty"`

	// UidMap are UID mappings for user namespace
	UidMap []string `json:"uidMap,omitempty"`

	// GidMap are GID mappings for user namespace
	GidMap []string `json:"gidMap,omitempty"`

	// Platform is the target platform (os/arch) to run the container under,
	// e.g. "linux/amd64". Empty means use the host's native platform.
	Platform string `json:"platform,omitempty"`

	// ImageBuilt is true if the image was built locally and is not expected to be
	// pullable from a registry. False for a devcontainer.json "image:" reference.
	ImageBuilt bool `json:"imageBuilt,omitempty"`

	HostRequirements *config.HostRequirements `json:"hostRequirements,omitempty"`
}

type HostRequirementsScheduler interface {
	SchedulesHostRequirements()
}

// RecreateRequiredDriver detects incompatible creation-time container contracts.
type RecreateRequiredDriver interface {
	RequiresRecreate(details *config.ContainerDetails, remoteUser string) (bool, string)
}

// ReusePreflightDriver validates an existing workspace against its resolved developer identity.
// It must not mutate the workspace. An error aborts reuse without scheduling recreation.
// Calls require SupportsReusePreflight to report true.
type ReusePreflightDriver interface {
	SupportsReusePreflight() bool
	ReusePreflight(ctx context.Context, workspaceID, remoteUser string) error
}

func DriverRequiresRecreate(
	d Driver,
	details *config.ContainerDetails,
	remoteUser string,
) (bool, string) {
	if migration, ok := d.(RecreateRequiredDriver); ok {
		return migration.RequiresRecreate(details, remoteUser)
	}
	return false, ""
}

// ErrConfineUnsupported reports a runtime that cannot confine a workspace.
var ErrConfineUnsupported = errors.New("this runtime cannot limit a workspace yet")

// ConfineDriver leaves a workspace with one way out, a host socket reached over vsock.
type ConfineDriver interface {
	SupportsConfine() bool
	Confine(ctx context.Context, workspaceID, hostSocket string, port uint32) error
	Release(ctx context.Context, workspaceID string) error
}
