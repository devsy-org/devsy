package names

import "fmt"

func Flag(name string) string { return "--" + name }

func FlagValue(name, value string) string { return fmt.Sprintf("--%s=%s", name, value) }

func FlagTrue(name string) string { return FlagValue(name, "true") }

func FlagFalse(name string) string { return FlagValue(name, "false") }

// Workspace.
const (
	BuildSecret               = "build-secret"
	CacheFrom                 = "cache-from"
	ContainerDataFolder       = "container-data-folder"
	ContainerStatus           = "container-status"
	ContainerUser             = "container-user"
	Data                      = "data"
	Detach                    = "detach"
	DevContainer              = "devcontainer"
	DevContainerID            = "devcontainer-id"
	DevContainerImage         = "devcontainer-image"
	DevContainerOverlay       = "devcontainer-overlay"
	DevContainerPath          = "devcontainer-path"
	DisableDaemon             = "disable-daemon"
	Env                       = "env"
	FallbackImage             = "fallback-image"
	Features                  = "features"
	FeatureSecretsFile        = "feature-secrets-file"
	Follow                    = "follow"
	Force                     = "force"
	GPUAvailability           = "gpu-availability"
	GracePeriod               = "grace-period"
	ID                        = "id"
	IDLabel                   = "id-label"
	IgnoreNotFound            = "ignore-not-found"
	Isolation                 = "isolation"
	AllowImage                = "allow-image"
	InitEnv                   = "init-env"
	Machine                   = "machine"
	MachineID                 = "machine-id"
	MachineReuse              = "machine-reuse"
	Mount                     = "mount"
	GitWorktreeAccess         = "git-worktree-access"
	NoAutoStart               = "no-auto-start"
	NoCache                   = "no-cache"
	Platform                  = "platform"
	Prebuild                  = "prebuild"
	PrebuildRepo              = "prebuild-repo"
	ProviderID                = "provider-id"
	ProviderOption            = "provider-option"
	MachineProfile            = "machine-profile"
	ExpiresAfter              = "expires-after"
	Extend                    = "extend"
	Tail                      = "tail"
	OnExpiry                  = "on-expiry"
	StopOnly                  = "stop-only"
	Expired                   = "expired"
	Merged                    = "merged"
	IncludeIgnored            = "include-ignored"
	Description               = "description"
	ProviderReuse             = "provider-reuse"
	Pull                      = "pull"
	PullFromInsideContainer   = "pull-from-inside-container"
	FromSnapshot              = "from-snapshot"
	Reconfigure               = "reconfigure"
	Recovery                  = "recovery"
	Recreate                  = "recreate"
	RemoteUser                = "remote-user"
	RemoveVolumes             = "remove-volumes"
	Reset                     = "reset"
	Secret                    = "secret"
	SecretsFile               = "secrets-file"
	SkipPlatform              = "skip-platform"
	SkipProAlias              = "skip-pro"
	Source                    = "source"
	UpdateRemoteUserUID       = "update-remote-user-uid"
	UserEnvProbe              = "user-env-probe"
	WorkspaceEnv              = "workspace-env"
	WorkspaceEnvFile          = "workspace-env-file"
	WorkspaceFolder           = "workspace-folder"
	WorkspaceID               = "workspace-id"
	WorkspaceMountConsistency = "workspace-mount-consistency"
)

// SSH.
const (
	SSHConfigure         = "ssh-configure"
	SSHGPGForwarding     = "ssh-gpg-forwarding"
	SSHConfig            = "ssh-config"
	SSHTunnel            = "ssh-tunnel"
	SSHHostAlias         = "ssh-host-alias"
	ExpectedUID          = "expected-uid"
	ExpectedDisplayName  = "expected-display-name"
	ExpectedSSHHostAlias = "expected-ssh-host-alias"
	AgentForwarding      = "agent-forwarding"
	ReuseSSHAuthSock     = "reuse-ssh-auth-sock"
	Stdio                = "stdio"
	StartServices        = "start-services"
	SSHKeepAliveInterval = "ssh-keepalive-interval"
	ForwardPorts         = "forward-ports"
	ReverseForwardPorts  = "reverse-forward-ports"
	SendEnv              = "send-env"
	SetEnv               = "set-env"
	ForwardPortsTimeout  = "forward-ports-timeout"
	TermMode             = "term-mode"
	InstallTerminfo      = "install-terminfo"
	TrackActivity        = "track-activity"
	NoActivity           = "no-activity"
	ForwardingOnly       = "forwarding-only"
	RequireUID           = "require-uid"
	RequireGID           = "require-gid"
)

// Dotfiles.
const (
	Dotfiles              = "dotfiles"
	DotfilesScript        = "dotfiles-script"
	DotfilesTargetPath    = "dotfiles-target-path"
	DotfilesScriptEnv     = "dotfiles-script-env"
	DotfilesScriptEnvFile = "dotfiles-script-env-file"
	DotfilesRepo          = "dotfiles-repo"
	DotfilesSubmodules    = "dotfiles-submodules"
)

// Git.
const (
	GitCloneStrategy     = "git-clone-strategy"
	GitRecurseSubmodules = "git-recurse-submodules"
	GitLFSMode           = "git-lfs-mode"
	GitSSHSigningKey     = "git-ssh-signing-key"
	GitToken             = "git-token"
	GitTokenUsername     = "git-token-username"
)

// Lifecycle.
const (
	SkipPostCreate          = "skip-post-create"
	SkipPostStart           = "skip-post-start"
	SkipPostAttach          = "skip-post-attach"
	SkipNonBlockingCommands = "skip-non-blocking-commands"
	SkipHostRequirements    = "skip-host-requirements"
	TerminalColumns         = "terminal-columns"
	TerminalRows            = "terminal-rows"
	InteractivePostStart    = "interactive-post-start"
)

// IDE.
const (
	IDE       = "ide"
	IDEOption = "ide-option"
	IDELaunch = "ide-launch"
	Option    = "option"
)

// Podman.
const (
	Userns = "userns"
	UIDMap = "uidmap"
	GIDMap = "gidmap"
)

// Exec.
const (
	ContainerID = "container-id"
	DockerPath  = "docker-path"
	RemoteEnv   = "remote-env"
)

// Agent container.
const (
	ContainerWorkspaceInfo = "container-workspace-info"
	ChownWorkspace         = "chown-workspace"
	ChownVolume            = "chown-volume"
	StreamMounts           = "stream-mounts"
	InjectGitCredentials   = "inject-git-credentials" //nolint:gosec // G101: flag name, not a credential
	NoHostCredentials      = "no-host-credentials"    //nolint:gosec // G101: flag name, not a credential
)

// Dotfiles.
const (
	Repository            = "repository"
	StrictHostKeyChecking = "strict-host-key-checking"
	InstallScript         = "install-script"
)

// Build.
const (
	SkipDelete            = "skip-delete"
	Tag                   = "tag"
	SkipPush              = "skip-push"
	Push                  = "push"
	Label                 = "label"
	Output                = "output"
	ExperimentalLockfile  = "experimental-lockfile"
	FrozenLockfile        = "frozen-lockfile"
	Desktop               = "desktop"
	NoLockfile            = "no-lockfile"
	ImageName             = "image-name"
	NoBuild               = "no-build"
	ForceBuild            = "force-build"
	ForceInternalBuildKit = "force-internal-buildkit"
)

// Testing.
const (
	DaemonInterval  = "daemon-interval"
	ForceDockerless = "force-dockerless"
	RequireSetup    = "require-setup"
	SetupTimeout    = "setup-timeout"
)

// Secret / env values.
const (
	Value    = "value"
	FromFile = "from-file"
	Stdin    = "stdin"
)

// Miscellaneous.
const (
	Apply                = "apply"
	DevPodHome           = "devpod-home"
	Command              = "command"
	Session              = "session"
	Context              = "context"
	User                 = "user"
	RequireExisting      = "require-existing"
	RequireRunning       = "require-running"
	WorkspaceExec        = "workspace-exec"
	NoStart              = "no-start"
	Workdir              = "workdir"
	Home                 = "home"
	LogLevel             = "log-level"
	LogFormat            = "log-format"
	LogOutput            = "log-output"
	ResultFormat         = "result-format"
	NoStatus             = "no-status"
	SetupInfo            = "setup-info"
	SecretsEnv           = "secrets-env"
	OwnerTrust           = "ownertrust"
	SocketPath           = "socketpath"
	GitKey               = "gitkey"
	ShutdownAction       = "shutdown-action"
	Timeout              = "timeout"
	Flavor               = "flavor"
	Quiet                = "quiet"
	Owner                = "owner"
	AgentDir             = "agent-dir"
	StateRoot            = "state-root"
	StateLayout          = "state-layout"
	DiagnosticsReaderUID = "diagnostics-reader-uid"
	DiagnosticsReaderGID = "diagnostics-reader-gid"
	UID                  = "uid"
	OpenBrowser          = "open-browser"
	InheritListener      = "inherit-listener"
	Config               = "config"
	Name                 = "name"
	Listen               = "listen"
	AdvertiseHost        = "advertise-host"
	PublicKeyFile        = "public-key-file"
	DryRun               = "dry-run"
)

// Feature / template commands.
const (
	BaseImage                    = "base-image"
	ForceCleanOutputFolder       = "force-clean-output-folder"
	GitHubOwner                  = "github-owner"
	GitHubRepo                   = "github-repo"
	IncludeFeaturesConfiguration = "include-features-configuration"
	IncludeMergedConfiguration   = "include-merged-configuration"
	OmitPaths                    = "omit-paths"
	OutputFolder                 = "output-folder"
	OverrideConfig               = "override-config"
	PreserveTestContainers       = "preserve-test-containers"
	ProjectFolder                = "project-folder"
	Registry                     = "registry"
	ShowDependencies             = "show-dependencies"
	ShowTags                     = "show-tags"
	SkipScenarios                = "skip-scenarios"
	Target                       = "target"
	TemplateArgs                 = "template-args"
	TemplateID                   = "template-id"
)

// Provider command.
const (
	Available      = "available"
	Create         = "create"
	FromExisting   = "from-existing"
	Prerelease     = "prerelease"
	ProviderSource = "provider-source"
	Theme          = "theme"
	Use            = "use"
	Version        = "version"
)

// Platform commands.
const (
	Channel          = "channel"
	ChartPath        = "chart-path"
	ChartRepo        = "chart-repo"
	DisplayName      = "display-name"
	Email            = "email"
	Header           = "header"
	HelmChartPath    = "helm-chart-path"
	HelmChartVersion = "helm-chart-version"
	HelmSet          = "helm-set"
	HelmValues       = "helm-values"
	Host             = "host"
	Insecure         = "insecure"
	Instance         = "instance"
	KubeContext      = "kube-context"
	Login            = "login"
	NoLogin          = "no-login"
	NoTunnel         = "no-tunnel"
	NoWait           = "no-wait"
	Own              = "own"
	Password         = "password"
	PreventWakeup    = "prevent-wakeup"
	Project          = "project"
	Provider         = "provider"
	ReuseValues      = "reuse-values"
	ServiceAccount   = "service-account"
	Token            = "token"
	Upgrade          = "upgrade"
	Values           = "values"
	Wait             = "wait"
)

// Internal / agent commands.
const (
	Address               = "address"
	AuthSockID            = "auth-sock-id"
	ConfigureDockerHelper = "configure-docker-helper"
	ConfigureGitHelper    = "configure-git-helper"
	Container             = "container"
	Daemon                = "daemon"
	Docker                = "docker"
	DockerArg             = "docker-arg"
	DockerCommand         = "docker-command"
	DockerImage           = "docker-image"
	Dry                   = "dry"
	ExecOutputCap         = "exec-output-cap"
	ExecTimeoutDefault    = "exec-timeout-default"
	ExecTimeoutMax        = "exec-timeout-max"
	ExtraPorts            = "extra-ports"
	Fail                  = "fail"
	FailOnErrorCode       = "fail-on-error-code"
	File                  = "file"
	FilterByOwner         = "filter-by-owner"
	FleetWorkspaceID      = "workspaceid"
	ForceBrowser          = "force-browser"
	GitUserSigningKey     = "git-user-signing-key"
	HelperImage           = "helper-image"
	Hidden                = "hidden"
	Interval              = "interval"
	KeyFile               = "key-file"
	MaxConcurrentOps      = "mcp-max-concurrent-ops"
	AllowTrustRepository  = "allow-trust-repository"
	MaxDepth              = "max-depth"
	Namespace             = "namespace"
	Port                  = "port"
	Request               = "request"
	SingleMachine         = "single-machine"
	SkipInit              = "skip-init"
	SkipOnCreate          = "skip-on-create"
	SkipUpdateContent     = "skip-update-content"
	TargetURL             = "target-url"
	TaskID                = "task-id"
	Workspace             = "workspace"
	WorkspaceInfo         = "workspace-info"
	WorkspaceProject      = "workspace-project"
	WorkspaceUID          = "workspace-uid"
)

// Batch.
const (
	Repo       = "repo"
	ReposFile  = "repos-file"
	Script     = "script"
	RunCmd     = "run-cmd"
	TestCmd    = "test-cmd"
	Parallel   = "parallel"
	KeepFailed = "keep-failed"
	PassEnv    = "pass-env"
	Group      = "group"
	QuestionID = "question-id"
	ReviewID   = "review-id"
	WaitFor    = "wait-for"

	RestrictHostAccess = "restrict-host-access"
	Trust              = "trust"
	RequireTrust       = "require-trust"
	TrustRepositories  = "trust-repositories"
	TrustRepository    = "trust-repository"
	Yes                = "yes"
	Merge              = "merge"
	Method             = "method"
	Title              = "title"
	Body               = "body"
	IncludeFailedTests = "include-failed-tests"
)

// Compare.
const (
	Task               = "task"
	TaskFile           = "task-file"
	Agent              = "agent"
	Tries              = "tries"
	SetupCmd           = "setup-cmd"
	IncludeUncommitted = "include-uncommitted"
	KeepWorkspaces     = "keep-workspaces"
	WaitingExit        = "waiting-exit"
	LoginExit          = "login-exit"
	RetryFailed        = "retry-failed"
	Branch             = "branch"
	Message            = "message"
)

// Land.
const (
	Into              = "into"
	Goal              = "goal"
	From              = "from"
	ResultsFile       = "results-file"
	Turn              = "turn"
	Check             = "check"
	AllowCheckChanges = "allow-check-changes"
	FreshWorkspace    = "fresh-workspace"
	RemoveWorkspace   = "remove-workspace"
)
