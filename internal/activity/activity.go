package activity

import (
	"os"
	"os/user"
	"strings"
	"sync/atomic"
	"time"

	"github.com/devsy-org/devsy/internal/isolation"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
)

const (
	WorkspaceCreate = "workspace.create"
	WorkspaceStart  = "workspace.start"
	WorkspaceStop   = "workspace.stop"
	WorkspaceDelete = "workspace.delete"
	CommandRun      = "command.run"

	OutcomeOK     = "ok"
	OutcomeFailed = "failed"

	ActorUser  = "user"
	ActorAgent = "agent"

	IsolationContainer = "container"

	EnvActor = "DEVSY_ACTOR"
)

type Workspace struct {
	UID     string `json:"uid"`
	Name    string `json:"name"`
	Context string `json:"context"`
}

type Actor struct {
	Type string `json:"type"`
	Name string `json:"name"`
}

type Detail struct {
	Program  string `json:"program,omitempty"`
	ExitCode *int   `json:"exitCode,omitempty"`
}

type Event struct {
	ID        string    `json:"id"`
	Seq       uint64    `json:"seq"`
	Time      time.Time `json:"time"`
	Kind      string    `json:"kind"`
	Workspace Workspace `json:"workspace"`
	Actor     Actor     `json:"actor"`
	Outcome   string    `json:"outcome"`
	Isolation string    `json:"isolation"`
	Detail    Detail    `json:"detail,omitzero"`
}

var defaultActor atomic.Pointer[Actor]

func SetDefaultActor(actor Actor) { defaultActor.Store(&actor) }

func currentActor() Actor {
	if value := os.Getenv(EnvActor); value != "" {
		kind, name, found := strings.Cut(value, ":")
		if found && (kind == ActorUser || kind == ActorAgent) && name != "" {
			return Actor{Type: kind, Name: name}
		}
	}
	if actor := defaultActor.Load(); actor != nil {
		return *actor
	}
	actor := Actor{Type: ActorUser}
	if current, err := user.Current(); err == nil {
		actor.Name = current.Username
	}
	return actor
}

func Record(kind string, ws *provider.Workspace, err error, detail Detail) {
	if ws == nil {
		return
	}
	outcome := OutcomeOK
	if err != nil || (detail.ExitCode != nil && *detail.ExitCode != 0) {
		outcome = OutcomeFailed
	}
	store, storeErr := DefaultStore()
	if storeErr == nil {
		_, storeErr = store.Append(Event{
			Kind:      kind,
			Workspace: Workspace{UID: ws.UID, Name: ws.ID, Context: ws.Context},
			Actor:     currentActor(),
			Outcome:   outcome,
			Isolation: isolationOf(ws),
			Detail:    detail,
		})
	}
	if storeErr != nil {
		log.Debugf("record %s activity: %v", kind, storeErr)
	}
}

func DefaultStore() (*Store, error) {
	dir, err := config.DefaultPathManager().ActivityDir()
	if err != nil {
		return nil, err
	}
	return NewStore(dir), nil
}

func isolationOf(ws *provider.Workspace) string {
	if ws.Isolation == isolation.Strong {
		return isolation.MicroVM
	}
	cfg, err := provider.LoadProviderConfig(ws.Context, ws.Provider.Name)
	if err != nil {
		return IsolationContainer
	}
	if _, ok := isolation.Runtime(cfg, cfg.Agent.Driver); ok {
		return isolation.MicroVM
	}
	return IsolationContainer
}
