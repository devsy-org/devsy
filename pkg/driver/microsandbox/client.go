package microsandbox

import (
	"context"
	"io"
	"time"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	v1 "github.com/google/go-containerregistry/pkg/v1"
)

type preparedImage struct {
	reference string
	image     v1.Image
	cleanup   func()
}

type sandboxSpec struct {
	AllowRecreate bool
	Image         string
	User          string
	Entrypoint    string
	Cmd           []string
	Memory        uint32
	CPUs          uint8
	Env           map[string]string
	Labels        map[string]string
	Ephemeral     bool
	IdleTimeout   time.Duration
	Mounts        []volumeMount
	MaxMemory     uint32
	MaxCPUs       uint8
	BlockEgress   bool
	RootDiskGB    uint32
}

type volumeMount struct {
	Target   string
	Source   string
	Volume   string
	Tmpfs    bool
	File     bool
	ReadOnly bool
	Policy   mountPolicy
}

type sandboxInfo struct {
	Name      string
	Running   bool
	CreatedAt time.Time
	Labels    map[string]string
	Mounts    []config.ContainerMount
}

type execRequest struct {
	Command string
	Argv    []string
	User    string
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
}

// sandboxClient abstracts the microsandbox runtime so the driver can be tested
// against a fake. Lifecycle ordering (e.g. stop before remove) is the driver's
// job, not the client's.
type sandboxClient interface {
	EnsureInstalled(ctx context.Context) error
	Version(ctx context.Context) (string, error)
	PrepareImage(ctx context.Context, image string, builtLocally bool) (*preparedImage, error)
	EnsureImage(ctx context.Context, image *preparedImage) error
	PrepareVolumes(ctx context.Context, mounts []volumeMount) error
	Create(ctx context.Context, name string, spec sandboxSpec) error
	Find(ctx context.Context, name string) (*sandboxInfo, error)
	Start(ctx context.Context, name string) error
	Stop(ctx context.Context, name string) error
	Remove(ctx context.Context, name string) error
	Exec(ctx context.Context, name string, req execRequest) error
	Logs(ctx context.Context, name string, w io.Writer) error
}
