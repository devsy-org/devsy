package daemon

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/devsy-org/devsy/pkg/pool/provider"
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
	Agent      agentCommand `json:"agent"`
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
		if !validEnvName(name) {
			return errEnv
		}
		if reservedEnv(name) {
			return errReservedEnv
		}
	}
	return nil
}

func validEnvName(name string) bool {
	if name == "" || strings.Contains(name, "=") {
		return false
	}
	return !strings.ContainsFunc(name, func(r rune) bool {
		return r < 0x20 || r == 0x7f || unicode.IsSpace(r)
	})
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
