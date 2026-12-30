package config

// BoolTrue and BoolFalse are the string representations used for boolean
// configuration values throughout the application (env vars, options, agent config).
const (
	BoolTrue  = "true"
	BoolFalse = "false"
)

// Environment variable constants used throughout the application.
// All constants follow the EnvXxx naming convention.
const (
	// EnvBinaryPath is set to the path of the Devsy binary.
	EnvBinaryPath = "DEVSY"

	EnvProviderCancelFile = "DEVSY_PROVIDER_CANCEL_FILE"

	// EnvHome overrides the default Devsy home directory.
	EnvHome = "DEVSY_HOME"

	// EnvConfig overrides the default config file path.
	EnvConfig = "DEVSY_CONFIG"

	EnvNoHostCredentials = "DEVSY_NO_HOST_CREDENTIALS" // #nosec G101

	// EnvUI indicates the desktop UI is active.
	EnvUI = "DEVSY_UI"

	// EnvDebug is still exported to provider binaries built before they read
	// EnvLogLevel. The CLI itself no longer reads it.
	EnvDebug = "DEVSY_DEBUG"

	// EnvInsecureTLS, when truthy, disables TLS certificate verification for the
	// shared HTTP client and for connections to Devsy Platform that carry
	// credentials. Verification is on by default.
	EnvInsecureTLS = "DEVSY_INSECURE_TLS"

	// EnvInsecureDockerInternal, when truthy, opts into treating a snapshot
	// registry ref rooted at host.docker.internal as insecure (plain HTTP).
	// Off by default: a hostname alone is not proof a registry is local, so
	// this is an explicit opt-in for local dev/test fixtures rather than an
	// automatic judgment call in production registry operations.
	EnvInsecureDockerInternal = "DEVSY_INSECURE_DOCKER_INTERNAL"

	// EnvDisableTelemetry disables telemetry collection.
	EnvDisableTelemetry = "DEVSY_DISABLE_TELEMETRY"

	// EnvPlatformRunner is set by the Devsy Platform runner pod to mark runner-side CLI invocations.
	EnvPlatformRunner = "DEVSY_PLATFORM_RUNNER"

	// EnvPlatformRunnerLegacy is the pre-rename runner marker still set by existing runner pods.
	EnvPlatformRunnerLegacy = "DEVSY_PRO_RUNNER"

	// EnvPlatformEnabled exposes the platform command tree when set to "true".
	EnvPlatformEnabled = "DEVSY_PLATFORM_ENABLED"

	// EnvPlatformEnabledLegacy is the pre-rename switch for the platform command tree.
	EnvPlatformEnabledLegacy = "DEVSY_PRO_ENABLED"

	// EnvTelemetryDistinctID is set by the desktop app on spawned CLI
	// processes so their events share the desktop's analytics identity.
	EnvTelemetryDistinctID = "DEVSY_TELEMETRY_DISTINCT_ID"

	// EnvAgentURL overrides the agent download URL.
	EnvAgentURL = "DEVSY_AGENT_URL"

	// EnvHelperImage overrides the helper image for agent volume operations.
	EnvHelperImage = "DEVSY_HELPER_IMAGE"

	// EnvAgentBinary points to a local agent binary (matching the workspace's
	// Linux architecture) to inject instead of downloading. Enables offline and
	// air-gapped delivery on hosts that cannot supply the binary directly.
	EnvAgentBinary          = "DEVSY_AGENT_BINARY"
	EnvWorkspaceAgentBinary = "DEVSY_WORKSPACE_AGENT_BINARY"

	// EnvAgentPreferDownload forces agent binary download even if a local copy exists.
	EnvAgentPreferDownload = "DEVSY_AGENT_PREFER_DOWNLOAD"

	// EnvAgentPath is the path to the agent binary inside the workspace
	// container, set by agent delivery so the container entrypoint can locate
	// it (defaults to /usr/local/bin/devsy).
	EnvAgentPath = "DEVSY_AGENT_PATH"

	// EnvOS is set to the host operating system.
	EnvOS = "DEVSY_OS"

	// EnvArch is set to the host architecture.
	EnvArch = "DEVSY_ARCH"

	// EnvLogLevel sets the stderr log level (--log-level).
	EnvLogLevel = "DEVSY_LOG_LEVEL"

	// EnvLogFormat sets the stderr log format (--log-format).
	EnvLogFormat = "DEVSY_LOG_FORMAT"

	// EnvResultFormat sets the stdout result format (--result-format).
	EnvResultFormat = "DEVSY_RESULT_FORMAT"

	// EnvNoStatus suppresses live progress on stdout (--no-status).
	EnvNoStatus = "DEVSY_NO_STATUS"

	// EnvWorkspaceID is the current workspace identifier.
	EnvWorkspaceID = "DEVSY_WORKSPACE_ID"

	// EnvWorkspaceUID is the current workspace unique identifier.
	EnvWorkspaceUID = "DEVSY_WORKSPACE_UID"

	// EnvWorkspaceDaemonConfig holds the workspace daemon configuration.
	EnvWorkspaceDaemonConfig = "DEVSY_WORKSPACE_DAEMON_CONFIG"

	// EnvSetupRun passes the non-secret run reference (JSON) from the container
	// setup process to the background hook workers it launches.
	EnvSetupRun = "DEVSY_SETUP_RUN"

	// EnvSecretsEnv passes base64-encoded KEY=VALUE secrets (newline-joined) to
	// agent subprocesses via the environment (not argv, to keep them out of ps).
	EnvSecretsEnv = "DEVSY_SECRETS_ENV" // #nosec G101 -- env var name, not a credential.

	// EnvWorkspaceCredentialsPort is the workspace credentials server port.
	EnvWorkspaceCredentialsPort = "DEVSY_WORKSPACE_CREDENTIALS_PORT" // #nosec G101

	// EnvCredentialsServerPort is the credentials server port on the host side.
	EnvCredentialsServerPort = "DEVSY_CREDENTIALS_SERVER_PORT" // #nosec G101

	// EnvGitHelperPort is the git credential helper forwarding port.
	EnvGitHelperPort = "DEVSY_GIT_HELPER_PORT"

	// EnvFlagsUp holds extra flags for the up command.
	EnvFlagsUp = "DEVSY_FLAGS_UP"

	// EnvFlagsSSH holds extra flags for the ssh command.
	EnvFlagsSSH = "DEVSY_FLAGS_SSH"

	// EnvFlagsDelete holds extra flags for the delete command.
	EnvFlagsDelete = "DEVSY_FLAGS_DELETE"

	// EnvFlagsStatus holds extra flags for the status command.
	EnvFlagsStatus = "DEVSY_FLAGS_STATUS"

	// EnvSubdomain is the subdomain configuration for Devsy Platform.
	EnvSubdomain = "DEVSY_SUBDOMAIN"

	// EnvPrefix is the base prefix for all Devsy environment variables.
	EnvPrefix = "DEVSY_"

	// EnvIDEPrefix is the prefix for IDE-specific option env vars (append IDE name + "_").
	EnvIDEPrefix = EnvPrefix + "IDE_"

	// EnvProviderPrefix is the prefix for provider-specific option env vars (append provider name + "_").
	EnvProviderPrefix = EnvPrefix + "PROVIDER_"

	EnvProviderCatalogURL = EnvPrefix + "CATALOG_URL"

	EnvVersion = EnvPrefix + "VERSION"

	// EnvProviderWorkspaceID is the workspace identifier passed to providers.
	EnvProviderWorkspaceID = "WORKSPACE_ID"

	// EnvProviderWorkspaceUID is the workspace UID passed to providers.
	EnvProviderWorkspaceUID = "WORKSPACE_UID"

	// EnvProviderWorkspacePicture is the workspace picture URL passed to providers.
	EnvProviderWorkspacePicture = "WORKSPACE_PICTURE"

	// EnvProviderWorkspaceFolder is the workspace folder path passed to providers.
	EnvProviderWorkspaceFolder = "WORKSPACE_FOLDER"

	// EnvProviderWorkspaceContext is the workspace context passed to providers.
	EnvProviderWorkspaceContext = "WORKSPACE_CONTEXT"

	// EnvProviderWorkspaceOrigin is the workspace origin passed to providers.
	EnvProviderWorkspaceOrigin = "WORKSPACE_ORIGIN"

	// EnvProviderWorkspaceSource is the workspace source passed to providers.
	EnvProviderWorkspaceSource = "WORKSPACE_SOURCE"

	// EnvProviderWorkspaceProvider is the workspace provider name passed to providers.
	EnvProviderWorkspaceProvider = "WORKSPACE_PROVIDER"

	// EnvProviderMachineID is the machine identifier passed to providers.
	EnvProviderMachineID = "MACHINE_ID"

	// EnvProviderMachineContext is the machine context passed to providers.
	EnvProviderMachineContext = "MACHINE_CONTEXT"

	// EnvProviderMachineFolder is the machine folder path passed to providers.
	EnvProviderMachineFolder = "MACHINE_FOLDER"

	// EnvProviderMachineProvider is the machine provider name passed to providers.
	EnvProviderMachineProvider = "MACHINE_PROVIDER"

	// EnvProviderID is the provider identifier passed to providers.
	EnvProviderID = "PROVIDER_ID"

	// EnvProviderContext is the provider context passed to providers.
	EnvProviderContext = "PROVIDER_CONTEXT"

	// EnvProviderFolder is the provider folder path passed to providers.
	EnvProviderFolder = "PROVIDER_FOLDER"

	// EnvProject is the Devsy project name for platform features.
	EnvProject = "DEVSY_PROJECT"

	// EnvFilterByOwner enables filtering by owner in Devsy.
	EnvFilterByOwner = "DEVSY_FILTER_BY_OWNER"

	// EnvDevcontainerID is the devcontainer identifier.
	EnvDevcontainerID = "DEVCONTAINER_ID"
)
