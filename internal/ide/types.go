package ide

import (
	"fmt"
	"io"
	"time"

	"github.com/devsy-org/devsy/pkg/command"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
)

// PythonInstallCommand returns the shell command that installs a Python package
// for the given user, preferring uv when present and falling back to pip3 then
// pip. Returns an error if none are available.
//
// When uv is used, the package is installed as a uv-managed tool (isolated
// env, shim binary placed in ~/.local/bin); this avoids touching system
// Python and sidesteps PEP 668 externally-managed-environment errors. The
// pip fallbacks preserve the existing system-install behavior.
func PythonInstallCommand(userName, pkg string) (string, error) {
	switch {
	case command.ExistsForUser("uv", userName):
		return fmt.Sprintf("uv tool install %s", pkg), nil
	case command.ExistsForUser("pip3", userName):
		return fmt.Sprintf("pip3 install %s", pkg), nil
	case command.ExistsForUser("pip", userName):
		return fmt.Sprintf("pip install %s", pkg), nil
	}
	return "", fmt.Errorf("none of uv, pip3, or pip exist; install Python tooling first")
}

type IDE interface {
	Install() error
}

type Options map[string]Option

type Option struct {
	// Name is the name of the IDE option
	Name string `json:"name,omitempty"`

	// Description is the description of the IDE option
	Description string `json:"description,omitempty"`

	// Default is the default value for this option
	Default string `json:"default,omitempty"`

	// Enum is the possible values for this option
	Enum []string `json:"enum,omitempty"`

	// ValidationPattern to use to validate this option
	ValidationPattern string `json:"validationPattern,omitempty"`

	// ValidationMessage to print if validation fails
	ValidationMessage string `json:"validationMessage,omitempty"`
}

const (
	ServerHostOption  = "SERVER_HOST"
	AllInterfacesHost = "0.0.0.0"
	LoopbackHost      = "127.0.0.1"
)

func ServerHost() Option {
	return Option{
		Name:        ServerHostOption,
		Description: "The address the IDE server listens on inside the workspace",
		Default:     AllInterfacesHost,
		Enum:        []string{AllInterfacesHost, LoopbackHost},
	}
}

func (o Options) GetValue(values map[string]config.OptionValue, key string) string {
	if values != nil && values[key].Value != "" {
		return values[key].Value
	} else if o[key].Default != "" {
		return o[key].Default
	}

	return ""
}

// ReusesAuthSock determines if the --reuse-ssh-auth-sock flag should be passed to the
// ssh server helper based on the IDE. Browser based IDEs use a browser tunnel to
// communicate with the remote server instead of an independent ssh connection.
func ReusesAuthSock(ide string) bool {
	switch ide {
	case string(config.IDEOpenVSCode):
		return true
	case string(config.IDECodeServer):
		return true
	case string(config.IDEVSCodeWeb):
		return true
	case string(config.IDEJupyterNotebook):
		return true
	case string(config.IDEMarimo):
		return true
	default:
		return false
	}
}

type ProgressReader struct {
	Reader    io.Reader
	TotalSize int64

	lastMessage time.Time
	bytesRead   int64
}

func (p *ProgressReader) Read(b []byte) (n int, err error) {
	n, err = p.Reader.Read(b)
	p.bytesRead += int64(n)
	if time.Since(p.lastMessage) > time.Second*1 {
		log.Infof(
			"Downloaded %.2f / %.2f MB",
			float64(p.bytesRead)/1024/1024,
			float64(p.TotalSize/1024/1024),
		)
		p.lastMessage = time.Now()
	}

	return n, err
}
