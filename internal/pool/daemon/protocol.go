package daemon

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/devsy-org/devsy/internal/pool/provider"
)

const maxRequestLine = 64 << 10

var errRequest = errors.New("invalid request frame")

type request struct {
	V          int          `json:"v"`
	Op         string       `json:"op"`
	Reason     string       `json:"reason,omitempty"`
	RequestID  string       `json:"request_id,omitempty"`
	Session    string       `json:"session,omitempty"`
	Ref        string       `json:"ref,omitempty"`
	PromptFile string       `json:"prompt_file,omitempty"`
	Patch      bool         `json:"patch,omitempty"`
	Detach     bool         `json:"detach,omitempty"`
	AgentName  string       `json:"agent_name,omitempty"`
	Agent      agentCommand `json:"agent"`
	Stdin      []byte       `json:"-"`

	patchDone func([]byte, error)
	execDone  func(provider.ExecResult)
	output    func(stream string, data []byte)
}

type agentCommand struct {
	Argv []string          `json:"argv"`
	Env  map[string]string `json:"env,omitempty"`
}

func readRequest(reader *bufio.Reader) (request, error) {
	line, err := reader.ReadSlice('\n')
	if err != nil || len(line) > maxRequestLine+1 || !utf8.Valid(line) {
		return request{}, errRequest
	}
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	var req request
	if !json.Valid(line) || decoder.Decode(&req) != nil || req.V != 1 {
		return request{}, errRequest
	}
	err = req.validateEnv()
	return req, err
}

func (r request) validateEnv() error {
	for name := range r.Agent.Env {
		if !provider.ValidExecEnvName(name) {
			return errEnv
		}
		if reservedEnv(name) {
			return errReservedEnv
		}
	}
	return nil
}

func reservedEnv(name string) bool {
	return strings.HasPrefix(strings.ToUpper(name), "DEVSY_") ||
		slices.ContainsFunc(provider.WorkspaceProxyNames(), func(proxy string) bool {
			return strings.EqualFold(name, proxy)
		})
}

var (
	errEnv         = errors.New("invalid environment variable name")
	errReservedEnv = errors.New("reserved environment variable")
)
