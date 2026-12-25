package land

import (
	"errors"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/batch"
	"github.com/gofrs/flock"
)

const (
	Added         = "added"
	AlreadyAdded  = "already_added"
	Conflict      = "conflict"
	FailsCombined = "fails_combined"
	Unstable      = "checks_unstable"
	Refused       = "refused"

	recheckValid = 5 * time.Minute
)

type Request struct {
	Repo          string           `json:"repo"`
	Onto          string           `json:"onto"`
	Result        string           `json:"result"`
	Task          string           `json:"task,omitempty"`
	Goal          string           `json:"goal,omitempty"`
	From          string           `json:"from,omitempty"`
	Checks        []Check          `json:"checks,omitempty"`
	Workspaces    batch.Workspaces `json:"-"`
	AllowContract bool             `json:"allowContractChange,omitempty"`
	Wait          time.Duration    `json:"-"`
	Turn          time.Duration    `json:"-"`
	Timeout       time.Duration    `json:"-"`
	Fresh         bool             `json:"-"`
	Trust         bool             `json:"-"`
	Remove        bool             `json:"-"`
}

type Landing struct {
	Task   string    `json:"task,omitempty"`
	Goal   string    `json:"goal,omitempty"`
	Result string    `json:"result"`
	Tip    string    `json:"tip"`
	Files  []string  `json:"files,omitempty"`
	At     time.Time `json:"at,omitzero"`
}

type Record struct {
	Outcome  string    `json:"outcome"`
	Onto     string    `json:"onto"`
	Tip      string    `json:"tip,omitempty"`
	Previous string    `json:"previousTip,omitempty"`
	Result   string    `json:"result,omitempty"`
	Base     string    `json:"base,omitempty"`
	Task     string    `json:"task,omitempty"`
	Reason   string    `json:"reason,omitempty"`
	Files    []string  `json:"files,omitempty"`
	Check    string    `json:"check,omitempty"`
	Output   string    `json:"output,omitempty"`
	Since    []Landing `json:"addedSinceYourBase,omitempty"`
	Advice   string    `json:"advice,omitempty"`
	Evidence []string  `json:"evidence,omitempty"`
}

type landTurn struct {
	Task  string    `json:"task"`
	Until time.Time `json:"until,omitzero"`
}

type landLog struct {
	Verified   string     `json:"verified,omitempty"`
	VerifiedAt time.Time  `json:"verifiedAt,omitzero"`
	Turns      []landTurn `json:"turns,omitempty"`
	Setup      string     `json:"setup,omitempty"`
}

type lander struct {
	req      Request
	dir      string
	scratch  string
	copy     string
	log      landLog
	record   Record
	ready    bool
	exported string
	broken   error
	moved    bool
	queued   []string
	lock     *flock.Flock
}

type Item struct {
	Result string `json:"result"`
	Task   string `json:"task,omitempty"`
	Goal   string `json:"goal,omitempty"`
}

type Check struct {
	Name  string `json:"name"`
	Run   string `json:"run"`
	Stage string `json:"stage,omitempty"`
}

func ExitCode(outcome string) int {
	switch outcome {
	case Added, AlreadyAdded:
		return 0
	case Conflict, FailsCombined:
		return 2
	}
	return 3
}

func ParseChecks(values []string) ([]Check, error) {
	var checks []Check
	for _, value := range values {
		name, run, ok := strings.Cut(value, "=")
		if !ok || name == "" || run == "" {
			return nil, errors.New("a check is written name=command")
		}
		checks = append(checks, Check{Name: name, Run: run})
	}
	return checks, nil
}
