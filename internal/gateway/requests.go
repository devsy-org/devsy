package gateway

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"golang.org/x/crypto/ssh"
)

// Bounds for guest controlled request payloads. They are checked before any
// allocation that depends on a length field inside the payload.
const (
	maxPtyPayload     = 4 << 10
	maxPtyModes       = 2 << 10
	maxTermName       = 64
	maxTermDimension  = 10000
	maxPixelDimension = 1 << 20
	maxExecPayload    = 64 << 10
	maxEnvPayload     = 1 << 10
	maxEnvValue       = 256
	maxSignalPayload  = 64
	maxSubsystemName  = 64
	windowChangeSize  = 16
	maxExitPayload    = 4 << 10
)

var (
	termPattern  = regexp.MustCompile(`^[A-Za-z0-9._+-]+$`)
	lcNamePatten = regexp.MustCompile(`^LC_[A-Z0-9_]{1,56}$`)

	allowedSignals = map[string]bool{
		"ABRT": true, "ALRM": true, "FPE": true, "HUP": true, "ILL": true, "INT": true,
		"KILL": true, "PIPE": true, "QUIT": true, "SEGV": true, "TERM": true,
		"USR1": true, "USR2": true,
	}

	errRejected = errors.New("request rejected")
)

const (
	reqShell        = "shell"
	reqSubsystem    = "subsystem"
	reqPty          = "pty-req"
	reqExec         = "exec"
	reqWindowChange = "window-change"
	reqSignal       = "signal"
	reqEnv          = "env"
)

type ptyPayload struct {
	Term    string
	Columns uint32
	Rows    uint32
	Width   uint32
	Height  uint32
	Modes   string
}

type envPayload struct {
	Name  string
	Value string
}

type stringPayload struct {
	Value string
}

// startRequest reports whether a request type begins the session's single
// shell, exec or subsystem.
func startRequest(kind string) bool {
	return kind == reqShell || kind == reqExec || kind == reqSubsystem
}

// sessionValidators lists the only request types a guest may send on a
// session channel, each with its payload check.
var sessionValidators = map[string]func([]byte) error{
	reqPty:          validatePty,
	reqShell:        requireEmpty,
	reqExec:         validateExec,
	reqSubsystem:    validateSubsystem,
	reqWindowChange: validateWindowChange,
	reqSignal:       validateSignal,
	reqEnv:          validateEnv,
}

// validateSessionRequest decides whether a guest request on a session channel
// may be forwarded. Payloads are checked, never interpreted or executed here.
func validateSessionRequest(kind string, payload []byte) error {
	check, ok := sessionValidators[kind]
	if !ok {
		return fmt.Errorf("%w: %q", errRejected, kind)
	}

	return check(payload)
}

func requireEmpty(payload []byte) error {
	if len(payload) != 0 {
		return errors.New("unexpected payload")
	}

	return nil
}

func validatePty(payload []byte) error {
	if len(payload) > maxPtyPayload {
		return errors.New("pty request too large")
	}
	var p ptyPayload
	if err := ssh.Unmarshal(payload, &p); err != nil {
		return err
	}
	if len(p.Term) == 0 || len(p.Term) > maxTermName || !termPattern.MatchString(p.Term) {
		return errors.New("invalid terminal name")
	}
	if len(p.Modes) > maxPtyModes {
		return errors.New("terminal modes too large")
	}

	return checkTermSize(p.Columns, p.Rows, p.Width, p.Height)
}

func checkTermSize(columns, rows, width, height uint32) error {
	if columns > maxTermDimension || rows > maxTermDimension ||
		width > maxPixelDimension || height > maxPixelDimension {
		return errors.New("terminal size out of range")
	}

	return nil
}

func validateExec(payload []byte) error {
	if len(payload) > maxExecPayload {
		return errors.New("command too large")
	}
	var p stringPayload
	if err := ssh.Unmarshal(payload, &p); err != nil {
		return err
	}
	if strings.ContainsRune(p.Value, 0) {
		return errors.New("command contains a NUL byte")
	}

	return nil
}

func validateSubsystem(payload []byte) error {
	if len(payload) > maxSubsystemName {
		return errors.New("subsystem name too large")
	}
	var p stringPayload
	if err := ssh.Unmarshal(payload, &p); err != nil {
		return err
	}
	if p.Value != "sftp" {
		return fmt.Errorf("%w: subsystem", errRejected)
	}

	return nil
}

func validateWindowChange(payload []byte) error {
	if len(payload) != windowChangeSize {
		return errors.New("bad window-change payload")
	}
	var w struct{ Columns, Rows, Width, Height uint32 }
	if err := ssh.Unmarshal(payload, &w); err != nil {
		return err
	}

	return checkTermSize(w.Columns, w.Rows, w.Width, w.Height)
}

func validateSignal(payload []byte) error {
	if len(payload) > maxSignalPayload {
		return errors.New("signal request too large")
	}
	var p stringPayload
	if err := ssh.Unmarshal(payload, &p); err != nil {
		return err
	}
	if !allowedSignals[p.Value] {
		return fmt.Errorf("%w: signal", errRejected)
	}

	return nil
}

// validateEnv admits only TERM, LANG and LC_* with bounded printable values.
func validateEnv(payload []byte) error {
	if len(payload) > maxEnvPayload {
		return errors.New("env request too large")
	}
	var p envPayload
	if err := ssh.Unmarshal(payload, &p); err != nil {
		return err
	}
	if !envNameAllowed(p.Name) {
		return fmt.Errorf("%w: environment variable", errRejected)
	}
	if len(p.Value) > maxEnvValue || !printableASCII(p.Value) {
		return errors.New("invalid environment value")
	}

	return nil
}

func envNameAllowed(name string) bool {
	return name == "TERM" || name == "LANG" || lcNamePatten.MatchString(name)
}

func printableASCII(s string) bool {
	for _, r := range s {
		if r < 0x20 || r > 0x7e {
			return false
		}
	}

	return true
}
