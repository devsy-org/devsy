package goal

import "time"

const (
	OutcomeDelivered   = "delivered"
	OutcomeRejected    = "rejected"
	OutcomeNeedsPerson = "needs_person"

	KindGuard = "guard"
	KindGoal  = "goal"

	StageTest = "test"
	StageLive = "live"

	DeliverBranch = "branch"
	DeliverMerge  = "merge"

	CheckerHost     = "host"
	CheckerContract = "contract at base commit"
)

type Check struct {
	Name  string `json:"name"`
	Run   string `json:"run"`
	Stage string `json:"stage,omitempty"`
	Kind  string `json:"kind,omitempty"`
}

type Task struct {
	ID           string   `json:"id"`
	Goal         string   `json:"goal"`
	Source       string   `json:"source"`
	Base         string   `json:"base"`
	Checks       []Check  `json:"checks,omitempty"`
	Pages        []string `json:"pages,omitempty"`
	Paths        []string `json:"paths,omitempty"`
	Feedback     string   `json:"feedback,omitempty"`
	Answer       string   `json:"answer,omitempty"`
	Deliver      string   `json:"deliver,omitempty"`
	MaxAttempts  int      `json:"maxAttempts,omitempty"`
	Agent        string   `json:"agent"`
	AgentName    string   `json:"agentName,omitempty"`
	Reviewer     string   `json:"reviewer,omitempty"`
	ReviewerName string   `json:"reviewerName,omitempty"`
	PassEnv      []string `json:"passEnv,omitempty"`
	Planner      string   `json:"planner,omitempty"`
	PlannerName  string   `json:"plannerName,omitempty"`
	MaxMinutes   int      `json:"maxMinutes,omitempty"`
	MaxCostUSD   float64  `json:"maxCostUsd,omitempty"`

	ReleaseUnasked bool `json:"releaseWithoutAsking,omitempty"`

	Workspace *WorkspaceSpec `json:"workspace,omitempty"`
	Plan      *Plan          `json:"plan,omitempty"`

	subpath string
}

type WorkspaceSpec struct {
	Devsy         string   `json:"devsy,omitempty"`
	FallbackImage string   `json:"fallbackImage,omitempty"`
	Provider      string   `json:"provider,omitempty"`
	CheckProvider string   `json:"checkProvider,omitempty"`
	Context       string   `json:"context,omitempty"`
	Tools         []string `json:"tools,omitempty"`
	AgentsOnHost  bool     `json:"agentsOnHost,omitempty"`
	Keys          []string `json:"keys,omitempty"`
	AllowHosts    []string `json:"allowHosts,omitempty"`
}

type DeployCommands struct {
	Preview  string `json:"preview"`
	Promote  string `json:"promote"`
	Rollback string `json:"rollback"`
	Remove   string `json:"remove,omitempty"`
}

type Contract struct {
	Build     string          `json:"build"`
	Output    string          `json:"output"`
	Test      string          `json:"test,omitempty"`
	Checks    []Check         `json:"checks,omitempty"`
	Pages     []string        `json:"pages,omitempty"`
	Protected []string        `json:"protected,omitempty"`
	Viewports []string        `json:"viewports,omitempty"`
	AskBefore []string        `json:"askBefore,omitempty"`
	MaxLines  int             `json:"maxChangedLines,omitempty"`
	Deploy    *DeployCommands `json:"deploy,omitempty"`

	MaxMinutes     int     `json:"maxMinutes,omitempty"`
	MaxCostUSD     float64 `json:"maxCostUsd,omitempty"`
	ConfirmRelease bool    `json:"confirmRelease,omitempty"`
}

type Evidence struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

type Gate struct {
	Attempt  int        `json:"attempt"`
	Name     string     `json:"name"`
	Checker  string     `json:"checker"`
	Passed   bool       `json:"passed"`
	Detail   string     `json:"detail,omitempty"`
	Evidence []Evidence `json:"evidence,omitempty"`
}

type Attempt struct {
	Number    int      `json:"number"`
	AgentExit int      `json:"agentExit"`
	AgentSaid string   `json:"agentSaid,omitempty"`
	Commit    string   `json:"commit,omitempty"`
	Files     []string `json:"files,omitempty"`
	Failed    []string `json:"failed,omitempty"`
	Preview   string   `json:"preview,omitempty"`
}

type Deployment struct {
	Target     string `json:"target"`
	Release    string `json:"release"`
	URL        string `json:"url,omitempty"`
	Promoted   bool   `json:"promoted"`
	RolledBack bool   `json:"rolledBack,omitempty"`
}

type Record struct {
	ID            string      `json:"id"`
	Goal          string      `json:"goal"`
	Outcome       string      `json:"outcome"`
	Reason        string      `json:"reason"`
	Question      string      `json:"question,omitempty"`
	Writer        string      `json:"writer"`
	CheckProvider string      `json:"checkProvider,omitempty"`
	Branch        string      `json:"branch,omitempty"`
	Repository    string      `json:"repository,omitempty"`
	MergeCommand  string      `json:"mergeCommand,omitempty"`
	Commit        string      `json:"commit,omitempty"`
	BaseCommit    string      `json:"baseCommit"`
	Attempts      int         `json:"attempts"`
	AttemptLog    []Attempt   `json:"attemptLog,omitempty"`
	Gates         []Gate      `json:"gates"`
	Deployment    *Deployment `json:"deployment,omitempty"`
	EvidenceDir   string      `json:"evidenceDir"`
	EvidenceRef   string      `json:"evidenceRef,omitempty"`
	Request       string      `json:"request,omitempty"`
	Awaiting      string      `json:"awaiting,omitempty"`
	Spent         *Spent      `json:"spent,omitempty"`
	StartedAt     time.Time   `json:"startedAt"`
	FinishedAt    time.Time   `json:"finishedAt"`

	releaseSettled bool
}

type Verification struct {
	ID       string   `json:"id"`
	Outcome  string   `json:"outcome"`
	Matches  bool     `json:"matches"`
	Problems []string `json:"problems"`
	Commit   string   `json:"-"`
}

type Plan struct {
	Checks []Check  `json:"checks"`
	Pages  []string `json:"pages"`
	Notes  string   `json:"notes,omitempty"`
}
