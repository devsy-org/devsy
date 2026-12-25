<script lang="ts">
import WorkspaceLaunchProgress from "./WorkspaceLaunchProgress.svelte"
import { workspaceJobs } from "$lib/stores/workspaces.js"
import { onMount, onDestroy } from "svelte"
import { MediaQuery } from "svelte/reactivity"
import { goto } from "$lib/router.js"
import {
  Check,
  ChevronsUpDown,
  AlertCircle,
  TriangleAlert,
  Loader2,
  GitBranch,
  FolderOpen,
  Container,
  LifeBuoy,
} from "@lucide/svelte"
import { Button } from "$lib/components/ui/button/index.js"
import * as Command from "$lib/components/ui/command/index.js"
import { Input } from "$lib/components/ui/input/index.js"
import { Label } from "$lib/components/ui/label/index.js"
import * as Popover from "$lib/components/ui/popover/index.js"
import * as Dialog from "$lib/components/ui/dialog/index.js"
import * as Alert from "$lib/components/ui/alert/index.js"
import * as ToggleGroup from "$lib/components/ui/toggle-group/index.js"
import * as Select from "$lib/components/ui/select/index.js"
import { Progress } from "$lib/components/ui/progress/index.js"
import { badgeVariants } from "$lib/components/ui/badge/index.js"
import LanguageIcon from "$lib/components/workspace/LanguageIcon.svelte"
import ImagePicker from "$lib/components/workspace/ImagePicker.svelte"
import AgentPicker from "$lib/components/workspace/AgentPicker.svelte"
import AgentLauncher from "$lib/components/workspace/AgentLauncher.svelte"
import { launchableAgents } from "$lib/utils/agents.js"
import WorkspaceResources from "$lib/components/workspace/WorkspaceResources.svelte"
import { agentFeatures, imageCatalog } from "$lib/stores/imageCatalog.js"
import ConfirmDialog from "$lib/components/layout/ConfirmDialog.svelte"
import LogTable from "$lib/components/log/LogTable.svelte"
import {
  createWorkspaceLaunchTimeline,
  reduceWorkspaceLaunchTimeline,
} from "$lib/utils/workspace-launch-timeline.js"
import type { LaunchConfirmationState } from "$lib/utils/workspace-launch-presentation.js"

import {
  workspaceUp,
  workspaceRefresh,
  openDirectoryDialog,
  getHostPlatform,
  getImagePlatforms,
} from "$lib/ipc/commands.js"
import { buildWorkspaceSource } from "$lib/utils/workspace-source.js"
import type {
  WorkspaceSourceType,
  GitRefType,
  DevcontainerMode,
} from "$lib/utils/workspace-source.js"
import { onCommandProgress, onWorkspaceStatus } from "$lib/ipc/events.js"
import type {
  CommandProgress,
  OnExpiry,
  WorkspaceJob,
  WorkspaceStatus,
} from "$lib/types/index.js"
import { providers } from "$lib/stores/providers.js"
import { workspaces } from "$lib/stores/workspaces.js"
import { activeContext } from "$lib/stores/contexts.js"
import { type ErrorFailure, friendlyError } from "$shared/friendly-error.js"
import FailedHookNotice from "$lib/components/workspace/FailedHookNotice.svelte"
import { workspaceLogsRoute } from "$shared/app-route.js"
import { runIdentityFromContext } from "$shared/cli-error.js"
import { isImageCompatible } from "$lib/stores/imageCatalog.js"
import { loadLocalOptions } from "$lib/stores/settings.js"
import { toasts } from "$lib/stores/toasts.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import {
  isRecoverableBuildFailure,
  isCommandSuccess,
  stripAnsi,
} from "$lib/utils/log-parser.js"
import type { UnlistenFn } from "$lib/ipc/types.js"

import {
  deriveWorkspaceId,
  isValidWorkspaceId,
  uniqueWorkspaceId,
  workspaceIdRule,
} from "$lib/utils/workspace-id.js"
import {
  findAliasConflict,
  findLabelConflict,
} from "$lib/utils/workspaceLabel.js"
import {
  normalizeDisplayLabel,
  SSH_HOST_SUFFIX,
  validateDisplayLabel,
  validateSshAlias,
} from "$shared/workspace-presentation.js"

type Step = "provider" | "source" | "ide" | "review" | "launch"
type StepState = "pending" | "active" | "complete" | "error"

const STEPS: { id: Step; label: string }[] = [
  { id: "provider", label: "Provider" },
  { id: "source", label: "Source" },
  { id: "ide", label: "IDE" },
  { id: "review", label: "Review" },
  { id: "launch", label: "Launch" },
]

const darkMode = new MediaQuery("(prefers-color-scheme: dark)")

const IDE_ICON_DARK_VARIANTS = new Set([
  "bob",
  "code-server",
  "cursor",
  "jupyter",
  "marimo",
  "none",
  "zed",
])

const ideIcon = (name: string) => {
  const variant =
    darkMode.current && IDE_ICON_DARK_VARIANTS.has(name) ? `${name}_dark` : name
  return `./icons/ides/${variant}.svg`
}

const IDE_GROUPS = [
  {
    label: "Primary",
    options: [
      { value: "none", label: "None", iconName: "none" },
      { value: "vscode", label: "VS Code", iconName: "vscode" },
      {
        value: "openvscode",
        label: "OpenVSCode Server",
        iconName: "vscodebrowser",
      },
      {
        value: "vscode-web",
        label: "VS Code for the Web",
        iconName: "vscode-web",
      },
      { value: "code-server", label: "code-server", iconName: "code-server" },
      { value: "cursor", label: "Cursor", iconName: "cursor" },
      { value: "zed", label: "Zed", iconName: "zed" },
      { value: "codium", label: "VSCodium", iconName: "codium" },
      { value: "windsurf", label: "Windsurf Editor", iconName: "windsurf" },
      {
        value: "antigravity",
        label: "Google Antigravity",
        iconName: "antigravity",
      },
      { value: "bob", label: "IBM Bob", iconName: "bob" },
    ],
  },
  {
    label: "JetBrains",
    options: [
      { value: "intellij", label: "IntelliJ IDEA", iconName: "intellij" },
      { value: "pycharm", label: "PyCharm", iconName: "pycharm" },
      { value: "phpstorm", label: "PhpStorm", iconName: "phpstorm" },
      { value: "rider", label: "Rider", iconName: "rider" },
      { value: "fleet", label: "Fleet", iconName: "fleet" },
      { value: "goland", label: "GoLand", iconName: "goland" },
      { value: "webstorm", label: "WebStorm", iconName: "webstorm" },
      { value: "rustrover", label: "RustRover", iconName: "rustrover" },
      { value: "rubymine", label: "RubyMine", iconName: "rubymine" },
      { value: "clion", label: "CLion", iconName: "clion" },
      { value: "dataspell", label: "DataSpell", iconName: "dataspell" },
    ],
  },
  {
    label: "Other",
    options: [
      {
        value: "jupyternotebook",
        label: "Jupyter Notebook",
        iconName: "jupyter",
      },
      { value: "marimo", label: "marimo", iconName: "marimo" },
      {
        value: "vscode-insiders",
        label: "VS Code Insiders",
        iconName: "vscode_insiders",
      },
      { value: "positron", label: "Positron", iconName: "positron" },
      { value: "rstudio", label: "RStudio Server", iconName: "rstudio" },
    ],
  },
]

const ALL_IDES = IDE_GROUPS.flatMap((g) => g.options)

const TEMPLATES = [
  {
    name: "Python",
    source: "https://github.com/microsoft/vscode-remote-try-python",
  },
  {
    name: "Node.js",
    source: "https://github.com/microsoft/vscode-remote-try-node",
  },
  { name: "Go", source: "https://github.com/microsoft/vscode-remote-try-go" },
  {
    name: "Rust",
    source: "https://github.com/microsoft/vscode-remote-try-rust",
  },
  {
    name: "Java",
    source: "https://github.com/microsoft/vscode-remote-try-java",
  },
  { name: "PHP", source: "https://github.com/microsoft/vscode-remote-try-php" },
  { name: "C++", source: "https://github.com/microsoft/vscode-remote-try-cpp" },
  {
    name: ".NET",
    source: "https://github.com/microsoft/vscode-remote-try-dotnet",
  },
  {
    name: "Ruby",
    source: "https://github.com/skevetter/devsy-quickstart-ruby",
  },
]

const SOURCE_TYPES: {
  value: WorkspaceSourceType
  label: string
  hint: string
  icon: typeof GitBranch
}[] = [
  {
    value: "git",
    label: "Git Repo",
    hint: "Clone a repository",
    icon: GitBranch,
  },
  {
    value: "local",
    label: "Local Directory",
    hint: "Use a folder on this machine",
    icon: FolderOpen,
  },
  {
    value: "image",
    label: "Image",
    hint: "Start from a container image",
    icon: Container,
  },
]

const LAUNCH_TIMEOUT_MS = 10 * 60 * 1000

let {
  open = $bindable(false),
  oncomplete,
}: {
  open: boolean
  oncomplete?: (workspaceId: string) => void
} = $props()

let currentStep = $state<Step>("provider")

// Form state
let selectedProvider = $state(
  $providers.find((p) => p.isDefault && p.state?.initialized)?.name ?? "",
)
let sourceType = $state<WorkspaceSourceType>("git")
let repoUrl = $state("")
let localPath = $state("")
let imageRef = $state("")
let refType = $state<GitRefType>("branch")
let refValue = $state("")
let subPath = $state("")
let devcontainerMode = $state<DevcontainerMode>("auto")
let devcontainerValue = $state("")
let prebuildRepository = $state("")
let workspaceFolder = $state("")
let advancedOpen = $state(false)
let selectedIde = $state("none")
let selectedAgents = $state<string[]>([])
let machineProfile = $state("")
let expiresAfter = $state("")
let onExpiry = $state<OnExpiry>("stop")
let chosenAgents = $derived(
  $imageCatalog.agents.filter((agent) => selectedAgents.includes(agent.id)),
)
let workspaceName = $state("")
let displayLabel = $state("")
let displayLabelTouched = $state(false)
let sshAlias = $state("")
let sshAliasTouched = $state(false)

let assembled = $derived(
  sourceType === "image"
    ? buildWorkspaceSource({ sourceType: "image", imageRef })
    : sourceType === "local"
      ? buildWorkspaceSource({
          sourceType: "local",
          localPath,
          devcontainer: { mode: devcontainerMode, value: devcontainerValue },
          prebuildRepository,
        })
      : buildWorkspaceSource({
          sourceType: "git",
          repoUrl,
          refType,
          refValue,
          subPath,
          devcontainer: { mode: devcontainerMode, value: devcontainerValue },
          prebuildRepository,
        }),
)

let primarySourceValue = $derived(
  sourceType === "git"
    ? repoUrl.trim()
    : sourceType === "local"
      ? localPath.trim()
      : imageRef.trim(),
)

let sourceHasSpaces = $derived(
  sourceType !== "local" && /\s/.test(primarySourceValue),
)

// IDE combobox state
let ideComboOpen = $state(false)
let ideSearch = $state("")

// Launch state
let commandId = $state<string | null>(null)
let outputLines = $state<string[]>([])
let launchRunning = $state(false)
let launchError = $state("")
let launchFailure = $state<ErrorFailure>()
let launchBuildFailed = $state(false)
let launchIsRecovery = $state(false)
let lastAttemptedId = $state("")
let launchCommandSucceeded = $state(false)
let launchSuccess = $state(false)
let launchStatusRefreshError = $state<string | null>(null)
let launchRefreshRetrying = $state(false)
let showLogs = $state(false)
let launchedWorkspaceId = $state<string | null>(null)
let launchTimeline = $state(createWorkspaceLaunchTimeline())
let launchElapsedMs = $state(0)
let launchStartedAtMs = 0
let launchTimer: ReturnType<typeof setInterval> | undefined
let launchJob = $derived(
  lastAttemptedId ? $workspaceJobs[lastAttemptedId] : undefined,
)
let jobMatchesAttempt = $derived(
  !!commandId && launchJob?.commandId === commandId,
)
let launchLogError = $derived(
  jobMatchesAttempt ? launchJob?.logError : undefined,
)
let launchConfirmationState: LaunchConfirmationState = $derived(
  launchSuccess
    ? "confirmed"
    : launchError
      ? "failed"
      : launchRefreshRetrying
        ? "confirming"
        : launchStatusRefreshError || launchLogError
          ? "stale"
          : launchCommandSucceeded
            ? "confirming"
            : "running",
)
$effect(() => {
  if (launchError) showLogs = true
})
$effect(() => {
  const job = launchJob
  if (!jobMatchesAttempt || !job || launchSuccess) return

  if (job.state === "running") return
  if (job.state === "reconciling") {
    finishSuccessfulCommand(lastAttemptedId)
    if (job.refreshError) finishUnconfirmedLaunch(job.refreshError)
    else launchStatusRefreshError = null
    if (job.logError) stopLaunchTimer()
    return
  }
  if (job.state === "succeeded") {
    finishConfirmedLaunch()
    return
  }
  if (!launchError) finishJobFailure(job)
})
let confirmCancelOpen = $state(false)
let unlisten: UnlistenFn | null = null
let unlistenStatus: UnlistenFn | null = null
let watchdog: ReturnType<typeof setTimeout> | null = null
let pendingLines: string[] = []
let flushHandle: number | null = null

// Image platform compatibility (image source only)
let hostPlatform = $state("")
let imagePlatforms = $state<string[]>([])
let checkedRef = $state("")
let compatLoading = $state(false)
let compatChecked = $state(false)
let compatLookupFailed = $state(false)
let emulationEnabled = $state(false)

let initializedProviders = $derived(
  $providers.filter((p) => p.state?.initialized === true),
)

const selectedIdeEntry = $derived(ALL_IDES.find((i) => i.value === selectedIde))
const ideLabel = $derived(selectedIdeEntry?.label ?? "Select an IDE...")
const ideIconSrc = $derived(
  selectedIdeEntry ? ideIcon(selectedIdeEntry.iconName) : undefined,
)

let filteredIdes = $derived(
  ideSearch
    ? ALL_IDES.filter((i) =>
        i.label.toLowerCase().includes(ideSearch.toLowerCase()),
      )
    : ALL_IDES,
)

let resolvedId = $derived(
  workspaceName || deriveWorkspaceNameFromSource(assembled.source),
)

let resolvedIdInvalid = $derived(!isValidWorkspaceId(resolvedId))

let nameConflict = $derived(
  resolvedId !== "" &&
    $workspaces.some((ws) => ws.id.toLowerCase() === resolvedId.toLowerCase()),
)

let displayLabelValue = $derived(
  displayLabelTouched ? displayLabel : resolvedId,
)
let sshAliasValue = $derived(sshAliasTouched ? sshAlias : resolvedId)
let explicitLabel = $derived(
  displayLabelTouched ? normalizeDisplayLabel(displayLabel) : "",
)
let explicitAlias = $derived(sshAliasTouched ? sshAlias.trim() : "")
let launchLabel = $derived(
  explicitLabel !== "" && explicitLabel !== resolvedId ? explicitLabel : "",
)
let launchAlias = $derived(
  explicitAlias !== "" && explicitAlias !== resolvedId ? explicitAlias : "",
)
let launchPresentation = $derived({
  displayName: launchLabel || undefined,
  sshHostAlias: launchAlias || undefined,
})
let labelError = $derived(
  displayLabelTouched ? validateDisplayLabel(displayLabel) : null,
)
let aliasError = $derived(sshAliasTouched ? validateSshAlias(sshAlias) : null)
let labelConflict = $derived(
  !labelError
    ? findLabelConflict(launchLabel || resolvedId, $workspaces, resolvedId)
    : undefined,
)
let aliasConflict = $derived(
  !aliasError && launchAlias
    ? findAliasConflict(launchAlias, $workspaces, resolvedId)
    : undefined,
)
let idHostConflict = $derived(
  resolvedId !== "" && !resolvedIdInvalid
    ? findAliasConflict(resolvedId, $workspaces, resolvedId)
    : undefined,
)
let presentationInvalid = $derived(
  !!(
    labelError ||
    aliasError ||
    labelConflict ||
    aliasConflict ||
    idHostConflict
  ),
)

let imageIncompatible = $derived(
  sourceType === "image" &&
    hostPlatform !== "" &&
    imagePlatforms.length > 0 &&
    !isImageCompatible(imagePlatforms, hostPlatform),
)

// Prefer linux/amd64 if the image offers it; otherwise the first listed
// platform. This is what we run under emulation.
let emulationTarget = $derived(
  imagePlatforms.includes("linux/amd64")
    ? "linux/amd64"
    : (imagePlatforms[0] ?? ""),
)

let imageCompatible = $derived(
  sourceType === "image" &&
    compatChecked &&
    hostPlatform !== "" &&
    imagePlatforms.length > 0 &&
    isImageCompatible(imagePlatforms, hostPlatform),
)

// Lookup resolved but produced nothing actionable: either it errored or the
// registry returned no platform data, so we can't make a compatibility claim.
let compatUnknown = $derived(
  sourceType === "image" &&
    compatChecked &&
    (compatLookupFailed || imagePlatforms.length === 0 || hostPlatform === ""),
)

let stepStates = $derived.by(() => {
  const states: Record<Step, StepState> = {
    provider: "pending",
    source: "pending",
    ide: "pending",
    review: "pending",
    launch: "pending",
  }
  const order: Step[] = ["provider", "source", "ide", "review", "launch"]
  const idx = order.indexOf(currentStep)
  for (let i = 0; i < order.length; i++) {
    if (i < idx) states[order[i]] = "complete"
    else if (i === idx) states[order[i]] = "active"
  }
  if (launchError) states.launch = "error"
  else if (launchSuccess) states.launch = "complete"
  return states
})

let progressValue = $derived(
  (STEPS.findIndex((s) => s.id === currentStep) / (STEPS.length - 1)) * 100,
)

function clearWatchdog() {
  if (watchdog) {
    clearTimeout(watchdog)
    watchdog = null
  }
}

function reset() {
  currentStep = "provider"
  selectedProvider =
    $providers.find((p) => p.isDefault && p.state?.initialized)?.name ?? ""
  sourceType = "git"
  repoUrl = ""
  localPath = ""
  imageRef = ""
  refType = "branch"
  refValue = ""
  subPath = ""
  devcontainerMode = "auto"
  devcontainerValue = ""
  prebuildRepository = ""
  workspaceFolder = ""
  advancedOpen = false
  selectedIde = "none"
  selectedAgents = []
  machineProfile = ""
  expiresAfter = ""
  onExpiry = "stop"
  workspaceName = ""
  displayLabel = ""
  displayLabelTouched = false
  sshAlias = ""
  sshAliasTouched = false
  ideComboOpen = false
  ideSearch = ""
  commandId = null
  outputLines = []
  pendingLines = []
  if (flushHandle !== null) {
    cancelAnimationFrame(flushHandle)
    flushHandle = null
  }
  launchRunning = false
  launchError = ""
  launchFailureContext = undefined
  launchBuildFailed = false
  launchIsRecovery = false
  launchCommandSucceeded = false
  launchSuccess = false
  launchStatusRefreshError = null
  launchRefreshRetrying = false
  showLogs = false
  launchedWorkspaceId = null
  lastAttemptedId = ""
  launchTimeline = createWorkspaceLaunchTimeline()
  launchElapsedMs = 0
  clearInterval(launchTimer)
  launchTimer = undefined
  confirmCancelOpen = false
  checkedRef = ""
  imagePlatforms = []
  compatLoading = false
  compatChecked = false
  compatLookupFailed = false
  emulationEnabled = false
  clearWatchdog()
  unlisten?.()
  unlisten = null
  unlistenStatus?.()
  unlistenStatus = null
}

$effect(() => {
  if (!open) {
    reset()
  }
})

$effect(() => {
  if (
    currentStep === "review" &&
    sourceType === "image" &&
    imageRef.trim() &&
    imageRef.trim() !== checkedRef &&
    !compatLoading
  ) {
    const ref = imageRef.trim()
    checkedRef = ref
    compatLoading = true
    compatChecked = false
    compatLookupFailed = false
    imagePlatforms = []
    emulationEnabled = false
    getImagePlatforms(ref)
      .then((p) => {
        imagePlatforms = p
      })
      .catch((err) => {
        // Advisory only: a failed lookup never blocks launch. Log so a genuine
        // renderer defect isn't silently masked as "image compatible".
        console.warn(`Image platform lookup failed for ${ref}:`, err)
        imagePlatforms = []
        compatLookupFailed = true
      })
      .finally(() => {
        compatLoading = false
        compatChecked = true
      })
  }
})

onMount(() => {
  // Listener is registered at handleLaunch time (race-safe pattern).
  void getHostPlatform()
    .then((p) => (hostPlatform = p))
    .catch((err) => {
      // Advisory only: leaving hostPlatform empty hides the compat check
      // rather than blocking launch. Log so a real defect isn't masked.
      console.warn("Host platform lookup failed:", err)
    })
})

onDestroy(() => {
  unlisten?.()
  unlistenStatus?.()
  clearWatchdog()
  clearInterval(launchTimer)
  if (flushHandle !== null) {
    cancelAnimationFrame(flushHandle)
    flushHandle = null
  }
})

const MAX_LOG_LINES = 5000
const TRIM_TARGET = 4000

function flushLines() {
  flushHandle = null
  if (pendingLines.length === 0) return
  outputLines.push(...pendingLines)
  pendingLines.length = 0
  if (outputLines.length > MAX_LOG_LINES) {
    outputLines.splice(0, outputLines.length - TRIM_TARGET)
  }
}

function queueProgressLines(progress: CommandProgress) {
  const incoming =
    progress.lines ?? (progress.message ? [progress.message] : [])
  if (incoming.length === 0) return
  pendingLines.push(...incoming)
  if (flushHandle === null) {
    flushHandle = requestAnimationFrame(flushLines)
  }
}

function flushProgressOutput() {
  if (flushHandle !== null) {
    cancelAnimationFrame(flushHandle)
  }
  flushLines()
}

function stopLaunchTimer() {
  launchElapsedMs = performance.now() - launchStartedAtMs
  clearInterval(launchTimer)
  launchTimer = undefined
}

function finishProgress(progress: CommandProgress, wsId: string | undefined) {
  flushProgressOutput()
  launchRunning = false
  clearWatchdog()
  if (isCommandSuccess(progress.success)) {
    finishSuccessfulCommand(wsId)
    return
  }
  stopLaunchTimer()
  finishFailedLaunch(progress)
}

function finishSuccessfulCommand(wsId: string | undefined) {
  if (!launchCommandSucceeded) flushProgressOutput()
  launchRunning = false
  launchCommandSucceeded = true
  launchedWorkspaceId = wsId || lastAttemptedId || null
  clearWatchdog()
}

function finishUnconfirmedLaunch(refreshError: string) {
  finishSuccessfulCommand(launchedWorkspaceId ?? lastAttemptedId)
  launchStatusRefreshError = refreshError
  stopLaunchTimer()
}

function finishConfirmedLaunch() {
  if (launchSuccess) return
  finishSuccessfulCommand(launchedWorkspaceId ?? lastAttemptedId)
  launchStatusRefreshError = null
  stopLaunchTimer()
  launchSuccess = true
  if (launchedWorkspaceId) oncomplete?.(launchedWorkspaceId)
}

let launchFailureContext = $state<Record<string, string> | undefined>()
let launchRunIdentity = $derived.by(() => {
  const fromJob = jobMatchesAttempt
    ? {
        runId: launchJob?.runId,
        failedInvocationId: launchJob?.failedInvocationId,
      }
    : {}
  return fromJob.runId ? fromJob : runIdentityFromContext(launchFailureContext)
})

function viewLaunchOutput() {
  const id = launchedWorkspaceId ?? lastAttemptedId ?? resolvedId
  const run = launchRunIdentity
  if (!id || !run.runId) return
  const context =
    $workspaces.find((ws) => ws.id === id)?.context ||
    $activeContext ||
    "default"
  open = false
  goto(
    workspaceLogsRoute(id, {
      context,
      runId: run.runId,
      invocationId: run.failedInvocationId,
    }),
  )
}

function finishJobFailure(job: WorkspaceJob) {
  launchStatusRefreshError = null
  finishFailedLaunch({
    commandId: job.commandId,
    done: true,
    success: false,
    cliError: job.status?.error
      ? {
          code: job.status.error.code ?? "workspace_operation_failed",
          message: job.status.error.message,
          hint: job.status.error.hint,
          context: job.status.error.context,
        }
      : job.error
        ? { code: "workspace_operation_failed", message: job.error }
        : undefined,
  })
}

function finishFailedLaunch(progress: CommandProgress) {
  flushProgressOutput()
  launchRunning = false
  launchCommandSucceeded = false
  launchSuccess = false
  clearWatchdog()
  stopLaunchTimer()
  const cliError = progress.cliError
  launchFailure = cliError
  launchFailureContext = cliError?.context
  launchError = cliError?.message
    ? `${cliError.message}${cliError.hint ? ` Try: ${cliError.hint}` : ""}`
    : "Workspace creation failed. Check output for details."
  if (!isRecoverableBuildFailure(progress.cliError)) return
  const pref = loadLocalOptions().onBuildFailure
  if (pref === "auto-recovery" && !launchIsRecovery) {
    void handleLaunch(true)
  } else if (pref !== "nothing") {
    launchBuildFailed = true
  }
}

function handleProgress(progress: CommandProgress, wsId: string | undefined) {
  queueProgressLines(progress)
  if (progress.done && launchRunning) {
    finishProgress(progress, wsId)
  }
}

async function handleLaunch(recovery = false) {
  // Retrying/recovering the id we already attempted is allowed; only a
  // genuinely new conflicting id is blocked.
  if (
    resolvedIdInvalid ||
    presentationInvalid ||
    (nameConflict && resolvedId !== lastAttemptedId)
  ) {
    return
  }
  lastAttemptedId = resolvedId
  launchIsRecovery = recovery
  launchCommandSucceeded = false
  launchSuccess = false
  launchStatusRefreshError = null
  launchRefreshRetrying = false
  launchRunning = true
  launchFailure = undefined
  launchTimeline = createWorkspaceLaunchTimeline()
  launchStartedAtMs = performance.now()
  launchElapsedMs = 0
  clearInterval(launchTimer)
  launchTimer = setInterval(() => {
    if (launchRunning || launchCommandSucceeded) {
      launchElapsedMs = performance.now() - launchStartedAtMs
    }
  }, 1000)
  launchError = ""
  launchFailureContext = undefined
  launchBuildFailed = false
  launchSuccess = false
  showLogs = false
  outputLines = []
  pendingLines = []
  if (flushHandle !== null) {
    cancelAnimationFrame(flushHandle)
    flushHandle = null
  }
  commandId = null
  launchedWorkspaceId = null
  clearWatchdog()

  const workspaceId = resolvedId

  try {
    const pendingEvents: CommandProgress[] = []
    let resolvedCommandId: string | null = null

    unlisten?.()
    unlisten = await onCommandProgress((progress) => {
      if (resolvedCommandId) {
        if (progress.commandId === resolvedCommandId) {
          handleProgress(progress, workspaceId)
        }
      } else {
        pendingEvents.push(progress)
      }
    })

    const pendingStatuses: WorkspaceStatus[] = []
    unlistenStatus?.()
    unlistenStatus = await onWorkspaceStatus((status) => {
      if (status.workspaceId !== workspaceId) return
      if (resolvedCommandId === status.commandId) {
        launchTimeline = reduceWorkspaceLaunchTimeline(
          launchTimeline,
          status,
          performance.now(),
        )
      } else if (pendingStatuses.length < 100) {
        pendingStatuses.push(status)
      }
    })

    if (!isValidWorkspaceId(workspaceId)) throw new Error(workspaceIdRule)
    const cmdId = await workspaceUp({
      source: assembled.source,
      workspaceId,
      ...launchPresentation,
      provider: selectedProvider || undefined,
      ide: selectedIde,
      ideLaunch: "auto",
      workspaceFolder: workspaceFolder.trim() || undefined,
      devcontainer: assembled.devcontainer,
      prebuildRepository: assembled.prebuildRepository,
      platform:
        imageIncompatible && emulationEnabled && emulationTarget
          ? emulationTarget
          : undefined,
      features: agentFeatures($imageCatalog.agents, selectedAgents),
      machineProfile: machineProfile || undefined,
      expiresAfter: expiresAfter || undefined,
      onExpiry: expiresAfter ? onExpiry : undefined,
      recovery,
    })

    commandId = cmdId
    resolvedCommandId = cmdId

    for (const status of pendingStatuses) {
      if (status.commandId === cmdId) {
        launchTimeline = reduceWorkspaceLaunchTimeline(
          launchTimeline,
          status,
          performance.now(),
        )
      }
    }

    for (const event of pendingEvents) {
      if (event.commandId === cmdId) {
        handleProgress(event, workspaceId)
      }
    }

    watchdog = setTimeout(() => {
      if (launchRunning) {
        launchRunning = false
        launchCommandSucceeded = false
        stopLaunchTimer()
        launchError =
          "Workspace creation timed out after 10 minutes. The process may still be running in the background."
        toasts.error(launchError)
        unlisten?.()
        unlisten = null
        commandId = null
        launchedWorkspaceId = null
      }
    }, LAUNCH_TIMEOUT_MS)
  } catch (err) {
    launchRunning = false
    stopLaunchTimer()
    launchError = `Failed to create workspace: ${extractErrorMessage(err)}`
    toasts.error(launchError)
    unlisten?.()
    unlisten = null
    commandId = null
  }
}

async function retryLaunchStatus() {
  const id = launchedWorkspaceId ?? lastAttemptedId
  if (!id || launchRefreshRetrying) return

  launchRefreshRetrying = true
  try {
    await workspaceRefresh(id)
  } catch (error) {
    toasts.error(
      `Could not refresh workspace status: ${extractErrorMessage(error)}`,
    )
  } finally {
    launchRefreshRetrying = false
  }
}

function handleOpenChange(newOpen: boolean) {
  if (!newOpen && launchRunning) {
    confirmCancelOpen = true
    return
  }
  open = newOpen
}

function goToStep(step: Step) {
  currentStep = step
}

function deriveWorkspaceNameFromSource(source: string): string {
  return deriveWorkspaceId(source)
}

function uniquifyName(base: string): string {
  return uniqueWorkspaceId(
    base,
    $workspaces.map((ws) => ws.id),
  )
}

function continueFromProvider() {
  if (!selectedProvider) return
  currentStep = "source"
}

function continueFromSource() {
  if (!primarySourceValue) return
  if (!workspaceName.trim()) {
    const derived = deriveWorkspaceNameFromSource(assembled.source)
    if (derived) workspaceName = uniquifyName(derived)
  }
  currentStep = "ide"
}

async function handleBrowse() {
  try {
    const picked = await openDirectoryDialog()
    if (picked) localPath = picked
  } catch (err) {
    toasts.error(`Failed to open directory picker: ${extractErrorMessage(err)}`)
  }
}

function continueOnEnter(event: KeyboardEvent) {
  if (event.key !== "Enter" || event.isComposing) return
  if (!primarySourceValue || sourceHasSpaces) return
  event.preventDefault()
  continueFromSource()
}

function continueFromIde() {
  currentStep = "review"
}

function continueFromReview() {
  if (resolvedIdInvalid || nameConflict) return
  currentStep = "launch"
  handleLaunch()
}

function selectTemplate(t: { name: string; source: string }) {
  repoUrl = t.source
  if (!workspaceName) {
    workspaceName = uniquifyName(deriveWorkspaceId(t.name))
  }
}
</script>

{#snippet advancedSection(isGit: boolean)}
  <div>
    <Button
      type="button"
      variant="ghost"
      size="sm"
      onclick={() => (advancedOpen = !advancedOpen)}
    >
      {advancedOpen ? "Hide" : "Show"} advanced options
    </Button>
    {#if advancedOpen}
      <div class="mt-2 space-y-3">
        {#if isGit}
          <div class="grid grid-cols-2 gap-3">
            <div class="space-y-1.5">
              <Label for="workspace-ref-type" class="text-sm">Ref Type</Label>
              <Select.Root type="single" bind:value={refType}>
                <Select.Trigger id="workspace-ref-type" class="h-8 w-full rounded-lg">
                  {refType === "branch" ? "Branch" : refType === "commit" ? "Commit" : "Pull / Merge Request"}
                </Select.Trigger>
                <Select.Content>
                  <Select.Item value="branch">Branch</Select.Item>
                  <Select.Item value="commit">Commit</Select.Item>
                  <Select.Item value="pr">Pull / Merge Request</Select.Item>
                </Select.Content>
              </Select.Root>
            </div>
            <div class="space-y-1.5">
              <Label for="workspace-ref-value" class="text-sm">
                {refType === "branch" ? "Branch name" : refType === "commit" ? "Commit SHA" : "PR / MR number"}
              </Label>
              <Input
                id="workspace-ref-value"
                placeholder={refType === "branch" ? "main" : refType === "commit" ? "abc123..." : "42"}
                value={refValue}
                oninput={(e) => (refValue = e.currentTarget.value)}
              />
            </div>
          </div>
        {/if}

        {#if isGit}
          <div class="space-y-1.5">
            <Label for="workspace-subfolder" class="text-sm">Project subfolder</Label>
            <Input
              id="workspace-subfolder"
              placeholder="packages/api"
              value={subPath}
              oninput={(e) => (subPath = e.currentTarget.value)}
            />
            <p class="text-xs text-muted-foreground">
              The folder inside the repo that holds your project. Leave blank to use the repo root.
            </p>
          </div>
        {/if}

        <div class="space-y-1.5">
          <Label for="workspace-folder" class="text-sm">Open folder in container</Label>
          <Input
            id="workspace-folder"
            placeholder="/workspaces/app"
            value={workspaceFolder}
            oninput={(e) => (workspaceFolder = e.currentTarget.value)}
          />
          <p class="text-xs text-muted-foreground">
            The folder your editor opens once the container is running. Leave blank to use the default.
          </p>
        </div>

        <div class="space-y-1.5">
          <Label for="workspace-devcontainer-mode" class="text-sm">Dev container source</Label>
          <Select.Root type="single" bind:value={devcontainerMode}>
            <Select.Trigger id="workspace-devcontainer-mode" class="h-8 w-full rounded-lg">
              {devcontainerMode === "auto"
                ? "Auto-detect (default)"
                : devcontainerMode === "path"
                  ? "Config file path"
                  : devcontainerMode === "image"
                    ? "Container image"
                    : devcontainerMode === "id"
                      ? "Named profile"
                      : "Ignore project config"}
            </Select.Trigger>
            <Select.Content>
              <Select.Item value="auto">Auto-detect (default)</Select.Item>
              <Select.Item value="path">Config file path</Select.Item>
              <Select.Item value="image">Container image</Select.Item>
              <Select.Item value="id">Named profile</Select.Item>
              <Select.Item value="none">Ignore project config</Select.Item>
            </Select.Content>
          </Select.Root>
          {#if devcontainerMode === "path" || devcontainerMode === "image" || devcontainerMode === "id"}
            <Label for="workspace-devcontainer-value" class="text-sm">
              {devcontainerMode === "path"
                ? "Config file path"
                : devcontainerMode === "image"
                  ? "Container image"
                  : "Profile name"}
            </Label>
            <Input
              id="workspace-devcontainer-value"
              placeholder={devcontainerMode === "path"
                ? ".devcontainer/devcontainer.json"
                : devcontainerMode === "image"
                  ? "mcr.microsoft.com/devcontainers/python:3"
                  : "my-profile"}
              value={devcontainerValue}
              oninput={(e) => (devcontainerValue = e.currentTarget.value)}
            />
          {/if}
          <p class="text-xs text-muted-foreground">
            {devcontainerMode === "auto"
              ? "Use the devcontainer.json discovered in the project."
              : devcontainerMode === "path"
                ? "Build from a devcontainer.json at this path, overriding project discovery."
                : devcontainerMode === "image"
                  ? "Ignore the project config and run this image directly."
                  : devcontainerMode === "id"
                    ? "Use the named .devcontainer/<name> profile in the project."
                    : "Ignore the project config; falls back to the language default."}
          </p>
        </div>

        <div class="space-y-1.5">
          <Label for="workspace-prebuild-repository" class="text-sm">Prebuild repository</Label>
          <Input
            id="workspace-prebuild-repository"
            placeholder="ghcr.io/org/prebuilds (optional)"
            value={prebuildRepository}
            oninput={(e) => (prebuildRepository = e.currentTarget.value)}
          />
        </div>
      </div>
    {/if}
  </div>
{/snippet}

<Dialog.Root {open} onOpenChange={handleOpenChange}>
  <Dialog.Content class="{currentStep === 'launch' ? 'sm:max-w-2xl' : 'sm:max-w-4xl'} max-h-[92vh] flex flex-col gap-0 p-0 overflow-hidden">
    <Dialog.Header class="border-b px-6 pt-5 pb-3 text-left">
      <Dialog.Title class="text-xl font-semibold tracking-tight">Create Workspace</Dialog.Title>
      <Dialog.Description class="mt-1 text-sm text-muted-foreground">
        Choose where it runs, what to open, then review before launch.
      </Dialog.Description>
    </Dialog.Header>

    {#if currentStep !== "launch"}
      <div class="px-6 pt-3">
        <Progress value={progressValue} max={100} aria-label={`Step ${STEPS.findIndex((step) => step.id === currentStep) + 1} of ${STEPS.length}: ${STEPS.find((step) => step.id === currentStep)?.label}`} class="h-1" />
      </div>
    {/if}

    <!-- Step indicator -->
    {#if currentStep !== "launch"}
    <ol aria-label="Workspace creation steps" class="flex items-center justify-between px-6 pt-4 pb-2">
      {#each STEPS as step, i (step.id)}
        <li aria-current={step.id === currentStep ? "step" : undefined} class="flex min-w-0 flex-1 items-center gap-1.5">
          <div
            class="flex h-6 w-6 items-center justify-center rounded-full text-xs font-medium
              {stepStates[step.id] === 'complete' ? 'bg-primary text-primary-foreground' : ''}
              {stepStates[step.id] === 'active' ? 'bg-primary text-primary-foreground' : ''}
              {stepStates[step.id] === 'error' ? 'bg-destructive text-destructive-foreground' : ''}
              {stepStates[step.id] === 'pending' ? 'bg-muted text-muted-foreground' : ''}"
          >
            {#if stepStates[step.id] === "complete"}
              <Check class="h-3.5 w-3.5" />
            {:else if stepStates[step.id] === "error"}
              <AlertCircle class="h-3.5 w-3.5" />
            {:else}
              {i + 1}
            {/if}
          </div>
          <span class="sr-only text-xs font-medium sm:not-sr-only {stepStates[step.id] === 'active' ? 'text-foreground' : 'text-muted-foreground'}">
            {step.label}
          </span>
          {#if i < STEPS.length - 1}
            <div aria-hidden="true" class="mx-1 h-px flex-1 bg-border"></div>
          {/if}
        </li>
      {/each}
    </ol>
    {/if}

    <!-- Step content -->
    <div class="flex-1 overflow-y-auto px-6 pb-6 {currentStep === 'launch' ? 'pt-6' : 'pt-2'}">
      {#if currentStep === "provider"}
        <div class="space-y-4">
          <div>
            <h2 class="text-lg font-semibold">Choose a Provider</h2>
            <p class="text-sm text-muted-foreground">Select an initialized provider to host your workspace.</p>
          </div>

          {#if initializedProviders.length === 0}
            <Alert.Root variant="destructive">
              <AlertCircle class="h-4 w-4" />
              <Alert.Description>
                At least one initialized provider is required to create a workspace.
              </Alert.Description>
            </Alert.Root>
            <Button
              variant="outline"
              onclick={() => { goto('/providers/add'); open = false }}
            >
              Add Provider
            </Button>
          {:else}
            <div class="grid grid-cols-1 gap-2 sm:grid-cols-2">
              {#each initializedProviders as p (p.name)}
                <button
                  type="button"
                  aria-pressed={selectedProvider === p.name}
                  class="flex w-full items-center gap-3 rounded-lg border p-3 text-left transition-colors hover:bg-accent/50
                    {selectedProvider === p.name ? 'border-primary ring-1 ring-primary' : ''}"
                  onclick={() => { selectedProvider = p.name }}
                >
                  <Check class="h-4 w-4 {selectedProvider === p.name ? 'opacity-100 text-primary' : 'opacity-0'}" />
                  <div class="flex-1">
                    <div class="flex items-center gap-2">
                      <div class="text-sm font-medium">{p.name}</div>
                      {#if p.isDefault}
                        <span class={badgeVariants({ variant: "default" })}>Default</span>
                      {/if}
                    </div>
                    {#if p.description}
                      <div class="text-xs text-muted-foreground">{p.description}</div>
                    {/if}
                  </div>
                </button>
              {/each}
            </div>
          {/if}

        </div>

      {:else if currentStep === "source"}
        <div class="space-y-4">
          <div>
            <h2 class="text-lg font-semibold">Choose a Source</h2>
            <p class="text-sm text-muted-foreground">
              Start from a Git repository, a local directory, or a container image.
            </p>
          </div>

          <ToggleGroup.Root
            type="single"
            variant="outline"
            value={sourceType}
            onValueChange={(v) => { if (v) sourceType = v as WorkspaceSourceType }}
            class="w-full"
          >
            {#each SOURCE_TYPES as source (source.value)}
              <ToggleGroup.Item
                value={source.value}
                aria-label={source.label}
                class="h-auto flex-col gap-1 py-3 data-[state=on]:border-primary data-[state=on]:bg-primary/5 data-[state=on]:text-primary"
              >
                <source.icon class="h-5 w-5" />
                <span class="text-sm font-medium">{source.label}</span>
                <span class="text-xs text-muted-foreground">{source.hint}</span>
              </ToggleGroup.Item>
            {/each}
          </ToggleGroup.Root>

          <!-- GIT -->
          {#if sourceType === "git"}
            <div class="space-y-4 pt-2" data-testid="source-panel">
              <div class="space-y-1.5">
                <Label for="workspace-repository-url" class="text-sm">Repository URL *</Label>
                <Input
                  id="workspace-repository-url"
                  aria-describedby="workspace-repository-help"
                  placeholder="github.com/org/repo"
                  value={repoUrl}
                  oninput={(e) => (repoUrl = e.currentTarget.value)}
                  onkeydown={continueOnEnter}
                  aria-invalid={sourceHasSpaces}
                />
                {#if sourceHasSpaces}
                  <p class="text-xs font-medium text-destructive" role="alert">A repository URL cannot contain spaces.</p>
                {/if}
                <p id="workspace-repository-help" class="text-xs text-muted-foreground">Enter a repository URL, or choose a template below.</p>
              </div>

              <div class="space-y-2">
                <h3 class="text-xs font-medium uppercase tracking-wider text-muted-foreground">Quick Start Templates</h3>
                <div class="grid grid-cols-2 gap-2 sm:grid-cols-3">
                  {#each TEMPLATES as template (template.name)}
                    <button
                      type="button"
                      aria-pressed={repoUrl === template.source}
                      class="flex min-w-0 items-center gap-2 rounded-lg border bg-card p-2 text-left text-sm transition-colors hover:bg-accent/50 {repoUrl === template.source ? 'border-primary ring-1 ring-primary' : ''}"
                      onclick={() => selectTemplate(template)}
                    >
                      <LanguageIcon name={template.name} class="h-6 w-6 shrink-0" />
                      <span class="truncate text-xs">{template.name}</span>
                    </button>
                  {/each}
                </div>
              </div>

              {@render advancedSection(true)}
            </div>

          <!-- LOCAL -->
          {:else if sourceType === "local"}
            <div class="space-y-4 pt-2" data-testid="source-panel">
              <div class="space-y-1.5">
                <Label for="workspace-local-directory" class="text-sm">Local Directory *</Label>
                <div class="flex gap-2">
                  <Input
                    id="workspace-local-directory"
                    aria-describedby="workspace-local-directory-help"
                    placeholder="/path/to/project"
                    value={localPath}
                    oninput={(e) => (localPath = e.currentTarget.value)}
                    onkeydown={continueOnEnter}
                  />
                  <Button variant="outline" onclick={handleBrowse}>Browse...</Button>
                </div>
                <p class="text-xs text-muted-foreground">
                  <span id="workspace-local-directory-help">Local sources require a provider running on this machine.</span>
                </p>
              </div>

              {@render advancedSection(false)}
            </div>

          <!-- IMAGE -->
          {:else}
            <div class="space-y-4 pt-2" data-testid="source-panel">
              <ImagePicker bind:value={imageRef} />
            </div>
          {/if}

        </div>

      {:else if currentStep === "ide"}
        <div class="space-y-4">
          <div>
            <h2 class="text-lg font-semibold">Choose an IDE</h2>
            <p class="text-sm text-muted-foreground">Pick an IDE to open the workspace with. (Optional)</p>
          </div>

          <div class="space-y-1.5">
            <Label for="workspace-ide-picker" class="text-sm">IDE (optional)</Label>
            <Popover.Root bind:open={ideComboOpen}>
              <Popover.Trigger id="workspace-ide-picker" class="w-full">
                {#snippet child({ props })}
                  <Button {...props} variant="outline" class="h-9 w-full justify-between">
                    <span class="flex items-center gap-2 flex-1 truncate text-left">
                      {#if ideIconSrc}
                        <img src={ideIconSrc} alt="" class="h-4 w-4 shrink-0" />
                      {/if}
                      <span class="truncate">{ideLabel}</span>
                    </span>
                    <ChevronsUpDown class="ml-2 h-4 w-4 shrink-0 opacity-50" />
                  </Button>
                {/snippet}
              </Popover.Trigger>
              <Popover.Content class="w-[var(--bits-popover-anchor-width)] p-0" align="start">
                <Command.Root shouldFilter={false}>
                  <Command.Input placeholder="Search IDEs..." bind:value={ideSearch} />
                  <Command.List class="max-h-60">
                    <Command.Empty>No IDE found.</Command.Empty>
                    <Command.Group>
                      {#each filteredIdes as ide (ide.value)}
                        <Command.Item
                          value={ide.value}
                          class="justify-start"
                          onSelect={() => { selectedIde = ide.value; ideComboOpen = false; ideSearch = "" }}
                        >
                          <Check class="mr-2 h-4 w-4 {selectedIde === ide.value ? 'opacity-100' : 'opacity-0'}" />
                          <img src={ideIcon(ide.iconName)} alt="" class="mr-2 h-4 w-4 shrink-0" />
                          {ide.label}
                        </Command.Item>
                      {/each}
                    </Command.Group>
                  </Command.List>
                </Command.Root>
              </Popover.Content>
            </Popover.Root>
            <p class="text-xs text-muted-foreground">Choose an IDE to open after setup, or select “None” to open the workspace later.</p>
          </div>

          <AgentPicker bind:selected={selectedAgents} />

        </div>

      {:else if currentStep === "review"}
        <div class="space-y-4">
          <div>
            <h2 class="text-lg font-semibold">Review</h2>
            <p class="text-sm text-muted-foreground">Confirm your workspace configuration before launching.</p>
          </div>

          {#if resolvedIdInvalid}
            <Alert.Root>
              <TriangleAlert class="h-4 w-4 text-amber-600" />
              <Alert.Description class="text-amber-700 dark:text-amber-400">
                <span id="workspace-name-invalid">{workspaceIdRule} Try "{deriveWorkspaceId(resolvedId)}".</span>
              </Alert.Description>
            </Alert.Root>
          {/if}

          {#if nameConflict}
            <Alert.Root>
              <TriangleAlert class="h-4 w-4 text-amber-600" />
              <Alert.Description class="text-amber-700 dark:text-amber-400">
                <span id="workspace-name-conflict">A workspace named "{resolvedId}" already exists. Choose a different name.</span>
              </Alert.Description>
            </Alert.Root>
          {/if}

          {#if idHostConflict}
            <Alert.Root>
              <TriangleAlert class="h-4 w-4 text-amber-600" />
              <Alert.Description class="text-amber-700 dark:text-amber-400">
                <span id="workspace-name-host-conflict">SSH host {resolvedId}{SSH_HOST_SUFFIX} is already used by workspace "{idHostConflict.id}". Choose a different workspace ID.</span>
              </Alert.Description>
            </Alert.Root>
          {/if}

          <dl class="space-y-3 rounded-lg border bg-card p-4 text-sm">
            <div class="grid grid-cols-[minmax(0,8rem)_minmax(0,1fr)] items-start gap-3">
              <dt class="text-muted-foreground">Provider</dt>
              <dd class="flex min-w-0 items-start gap-2 text-left font-medium">
                <span class="[overflow-wrap:anywhere]">{selectedProvider}</span>
                <Button type="button" aria-label="Edit provider" variant="ghost" size="sm" class="h-7 shrink-0 px-2" onclick={() => goToStep("provider")}>Edit</Button>
              </dd>
            </div>
            <div class="grid grid-cols-[minmax(0,8rem)_minmax(0,1fr)] items-start gap-3">
              <dt class="text-muted-foreground">Source type</dt>
              <dd class="text-left font-medium capitalize">{sourceType}</dd>
            </div>
            <div class="grid grid-cols-[minmax(0,8rem)_minmax(0,1fr)] items-start gap-3">
              <dt class="text-muted-foreground">Source</dt>
              <dd class="flex min-w-0 items-start gap-2 text-left font-medium">
                <span class="min-w-0 font-mono [overflow-wrap:anywhere]">{assembled.source}</span>
                <Button type="button" aria-label="Edit source" variant="ghost" size="sm" class="h-7 shrink-0 px-2" onclick={() => goToStep("source")}>Edit</Button>
              </dd>
            </div>
            {#if sourceType === "git" && refValue.trim()}
              <div class="grid grid-cols-[minmax(0,8rem)_minmax(0,1fr)] items-start gap-3">
                <dt class="text-muted-foreground">
                  {refType === "branch" ? "Branch" : refType === "commit" ? "Commit" : "Pull / Merge request"}
                </dt>
                <dd class="text-left font-medium [overflow-wrap:anywhere]">{refValue}</dd>
              </div>
            {/if}
            {#if sourceType === "git" && subPath.trim()}
              <div class="grid grid-cols-[minmax(0,8rem)_minmax(0,1fr)] items-start gap-3">
                <dt class="text-muted-foreground">Project subfolder</dt>
                <dd class="text-left font-medium [overflow-wrap:anywhere]">{subPath}</dd>
              </div>
            {/if}
            {#if assembled.devcontainer}
              <div class="grid grid-cols-[minmax(0,8rem)_minmax(0,1fr)] items-start gap-3">
                <dt class="text-muted-foreground">Dev container source</dt>
                <dd class="text-left font-medium [overflow-wrap:anywhere]">{assembled.devcontainer}</dd>
              </div>
            {/if}
            {#if assembled.prebuildRepository}
              <div class="grid grid-cols-[minmax(0,8rem)_minmax(0,1fr)] items-start gap-3">
                <dt class="text-muted-foreground">Prebuild repo</dt>
                <dd class="text-left font-medium [overflow-wrap:anywhere]">{assembled.prebuildRepository}</dd>
              </div>
            {/if}
            {#if workspaceFolder}
              <div class="grid grid-cols-[minmax(0,8rem)_minmax(0,1fr)] items-start gap-3">
                <dt class="text-muted-foreground">Open folder in container</dt>
                <dd class="text-left font-medium [overflow-wrap:anywhere]">{workspaceFolder}</dd>
              </div>
            {/if}
            <div class="grid grid-cols-[minmax(0,8rem)_minmax(0,1fr)] items-start gap-3">
              <dt class="text-muted-foreground">IDE</dt>
              <dd class="flex min-w-0 items-center gap-2 text-left font-medium">
                {#if ideIconSrc}
                  <img src={ideIconSrc} alt="" class="h-4 w-4 shrink-0" />
                {/if}
                <span>{ideLabel}</span>
                <Button type="button" aria-label="Edit IDE" variant="ghost" size="sm" class="h-7 shrink-0 px-2" onclick={() => goToStep("ide")}>Edit</Button>
              </dd>
            </div>
            {#if chosenAgents.length > 0}
              <div class="grid grid-cols-[minmax(0,8rem)_minmax(0,1fr)] items-start gap-3">
                <dt class="text-muted-foreground">Coding agents</dt>
                <dd class="text-left font-medium [overflow-wrap:anywhere]">{chosenAgents.map((agent) => agent.name).join(", ")}</dd>
              </div>
            {/if}
            {#if launchLabel}
              <div class="grid grid-cols-[minmax(0,8rem)_minmax(0,1fr)] items-start gap-3">
                <dt class="text-muted-foreground">Display label</dt>
                <dd class="text-left font-medium [overflow-wrap:anywhere]">{launchLabel}</dd>
              </div>
            {/if}
            {#if launchAlias}
              <div class="grid grid-cols-[minmax(0,8rem)_minmax(0,1fr)] items-start gap-3">
                <dt class="text-muted-foreground">SSH host</dt>
                <dd class="text-left font-medium font-mono [overflow-wrap:anywhere]">{launchAlias}{SSH_HOST_SUFFIX}</dd>
              </div>
            {/if}
            <div class="grid grid-cols-[minmax(0,8rem)_minmax(0,1fr)] items-start gap-3">
              <dt class="text-muted-foreground">Workspace ID</dt>
              <dd class="text-left font-medium font-mono [overflow-wrap:anywhere]">{resolvedId}</dd>
            </div>
          </dl>

          <div class="space-y-1.5">
            <Label for="workspace-display-label" class="text-sm">Display label</Label>
            <Input
              id="workspace-display-label"
              aria-invalid={!!(labelError || labelConflict)}
              aria-describedby={labelError || labelConflict ? "workspace-display-label-help workspace-display-label-error" : "workspace-display-label-help"}
              autocomplete="off"
              value={displayLabelValue}
              oninput={(e) => { displayLabel = e.currentTarget.value; displayLabelTouched = true }}
            />
            <p id="workspace-display-label-help" class="text-xs text-muted-foreground">How this workspace is shown in Devsy. Does not change the ID or SSH host.</p>
            {#if labelError || labelConflict}
              <p id="workspace-display-label-error" class="text-xs font-medium text-destructive" role="alert">
                {labelError ?? `Display label is already used by workspace "${labelConflict?.id}".`}
              </p>
            {/if}
          </div>

          <div class="space-y-1.5">
            <Label for="workspace-ssh-alias" class="text-sm">SSH alias</Label>
            <div class="flex items-center gap-2">
              <Input
                id="workspace-ssh-alias"
                class="font-mono"
                aria-invalid={!!(aliasError || aliasConflict)}
                aria-describedby={aliasError || aliasConflict ? "workspace-ssh-alias-help workspace-ssh-alias-error" : "workspace-ssh-alias-help"}
                autocomplete="off"
                autocapitalize="off"
                spellcheck={false}
                value={sshAliasValue}
                oninput={(e) => { sshAlias = e.currentTarget.value; sshAliasTouched = true }}
              />
              <span class="font-mono text-sm text-muted-foreground">{SSH_HOST_SUFFIX}</span>
            </div>
            <p id="workspace-ssh-alias-help" class="text-xs text-muted-foreground">Preferred SSH host. The workspace stays reachable as {resolvedId}{SSH_HOST_SUFFIX}.</p>
            {#if aliasError || aliasConflict}
              <p id="workspace-ssh-alias-error" class="text-xs font-medium text-destructive" role="alert">
                {aliasError ?? `SSH host ${launchAlias}${SSH_HOST_SUFFIX} is already used by workspace "${aliasConflict?.id}".`}
              </p>
            {/if}
          </div>

          <div class="space-y-1.5">
            <Label for="workspace-name" class="text-sm">Workspace ID</Label>
            <Input
              id="workspace-name"
              aria-invalid={resolvedIdInvalid || nameConflict || !!idHostConflict}
              aria-describedby={resolvedIdInvalid ? "workspace-name-invalid" : nameConflict ? "workspace-name-conflict" : idHostConflict ? "workspace-name-host-conflict" : "workspace-name-help"}
              placeholder="Optional - derived from source if empty"
              value={workspaceName}
              oninput={(e) => (workspaceName = e.currentTarget.value)}
            />
            <p id="workspace-name-help" class="text-xs text-muted-foreground">Permanent internal identifier and canonical SSH host name. Leave blank to derive it from the source.</p>
          </div>

          <WorkspaceResources
            provider={selectedProvider}
            bind:machineProfile
            bind:expiresAfter
            bind:onExpiry
          />

          {#if sourceType === "image" && compatLoading}
            <p class="flex items-center gap-2 text-sm text-muted-foreground">
              <Loader2 class="h-4 w-4 animate-spin" />
              Checking image compatibility...
            </p>
          {/if}

          {#if imageCompatible}
            <p class="flex items-center gap-2 text-sm text-emerald-700 dark:text-emerald-400">
              <Check class="h-4 w-4 shrink-0" />
              <span>
                Compatible with your machine ({hostPlatform})
                <span class="block text-xs text-muted-foreground">
                  Image supports {imagePlatforms.join(", ")}
                </span>
              </span>
            </p>
          {/if}

          {#if compatUnknown}
            <p class="text-sm text-muted-foreground">
              Could not verify compatibility for your machine ({hostPlatform ||
                "unknown"}); the image will be pulled as-is.
            </p>
          {/if}

          {#if imageIncompatible}
            <Alert.Root>
              <TriangleAlert class="h-4 w-4 text-amber-600" />
              <Alert.Description class="text-amber-700 dark:text-amber-400">
                This image has no build for your machine ({hostPlatform}) and will
                fail to start unless you run it under emulation below.
                {#if imagePlatforms.length > 0}
                  <span class="block text-xs">
                    Image supports {imagePlatforms.join(", ")}.
                  </span>
                {/if}
              </Alert.Description>
            </Alert.Root>

            <label class="flex items-start gap-2 text-sm">
              <input
                type="checkbox"
                class="mt-0.5"
                checked={emulationEnabled}
                onchange={(e) => (emulationEnabled = e.currentTarget.checked)}
              />
              <span>
                <span class="font-medium">Run under emulation ({emulationTarget})</span>
                <span class="block text-xs text-muted-foreground">
                  Runs an {emulationTarget} image on your machine via emulation. Works, but noticeably slower.
                </span>
              </span>
            </label>
          {/if}

        </div>

      {:else if currentStep === "launch"}
        <div class="space-y-4">
          {#if launchSuccess && launchedWorkspaceId && chosenAgents.length > 0}
            <AgentLauncher
              agents={launchableAgents(chosenAgents)}
              onOpen={(agent) => {
                const id = launchedWorkspaceId
                open = false
                if (id) goto(`/workspaces/${id}?agent=${agent.id}`)
              }}
            />
          {/if}
          {#if launchSuccess && launchedWorkspaceId}
            {@const launched = $workspaces.find((ws) => ws.id === launchedWorkspaceId)}
            <FailedHookNotice
              context={launched?.context || $activeContext || "default"}
              workspaceId={launchedWorkspaceId}
              workspaceUid={launched?.uid}
            />
          {/if}

          <WorkspaceLaunchProgress
            workspaceId={launchedWorkspaceId ?? lastAttemptedId ?? resolvedId}
            label={launchLabel || undefined}
            provider={selectedProvider || undefined}
            ideLabel={selectedIde === "none" ? "No IDE" : (selectedIdeEntry?.label ?? selectedIde)}
            timeline={launchTimeline}
            running={launchRunning || launchConfirmationState === "confirming"}
            error={launchError || undefined}
            friendly={launchError ? friendlyError((jobMatchesAttempt ? launchJob?.failure : undefined) ?? launchFailure) : undefined}
            confirmationState={launchConfirmationState}
            logError={launchLogError}
            refreshError={launchStatusRefreshError ?? undefined}
            refreshRetrying={launchRefreshRetrying}
            onRetryStatus={retryLaunchStatus}
            elapsedMs={launchElapsedMs}
            logsAvailable={outputLines.length > 0}
            logsOpen={showLogs}
            onToggleLogs={() => (showLogs = !showLogs)}
            onViewOutput={launchRunIdentity.runId ? viewLaunchOutput : undefined}
          />

          {#if outputLines.length > 0}
            <div class="space-y-2">
              {#if showLogs}
                <div class="space-y-2">
                  <div class="flex justify-end">
                    <Button
                      variant="outline"
                      size="sm"
                      onclick={async () => {
                        try {
                          await navigator.clipboard.writeText(outputLines.map(stripAnsi).join("\n"))
                          toasts.success("Copied to clipboard")
                        } catch {
                          toasts.error("Failed to copy")
                        }
                      }}
                    >
                      Copy
                    </Button>
                  </div>
                  <LogTable lines={outputLines} maxHeightClass="max-h-80" follow />
                </div>
              {/if}
            </div>
          {/if}

          {#if launchError || launchSuccess || launchStatusRefreshError || launchLogError}
            <div class="flex flex-wrap justify-end gap-2 border-t pt-4">
              {#if !launchError && (launchSuccess || launchStatusRefreshError || launchLogError)}
                <Button variant="outline" onclick={() => (open = false)}>Close</Button>
                <Button
                  onclick={() => {
                    const id = launchedWorkspaceId ?? resolvedId
                    open = false
                    if (id) goto(`/workspaces/${id}`)
                  }}
                >
                  Open Workspace
                </Button>
                {#if launchLogError}<Button onclick={() => handleLaunch()}>Retry</Button>{/if}
              {:else if launchError}
                <Button variant="outline" onclick={() => (open = false)}>Close</Button>
                {#if launchBuildFailed && !launchIsRecovery}
                  <Button variant="secondary" onclick={() => handleLaunch(true)}>
                    <LifeBuoy class="h-4 w-4" />
                    Reopen in Recovery Container
                  </Button>
                {/if}
                <Button onclick={() => handleLaunch()}>Retry</Button>
              {/if}
            </div>
          {/if}
        </div>
      {/if}
    </div>
    {#if currentStep !== "launch"}
      <footer
        aria-label="Workspace creation actions"
        class="flex shrink-0 justify-between gap-2 border-t bg-popover px-6 py-4"
      >
        {#if currentStep === "provider"}
          <span aria-hidden="true"></span>
          <Button
            disabled={!selectedProvider || initializedProviders.length === 0}
            onclick={continueFromProvider}
          >
            Continue
          </Button>
        {:else if currentStep === "source"}
          <Button variant="outline" onclick={() => goToStep("provider")}>Back</Button>
          <Button disabled={!primarySourceValue || sourceHasSpaces} onclick={continueFromSource}>Continue</Button>
        {:else if currentStep === "ide"}
          <Button variant="outline" onclick={() => goToStep("source")}>Back</Button>
          <Button onclick={continueFromIde}>Continue</Button>
        {:else if currentStep === "review"}
          <Button variant="outline" onclick={() => goToStep("ide")}>Back</Button>
          <Button disabled={resolvedIdInvalid || nameConflict || presentationInvalid} onclick={continueFromReview}>
            Launch
          </Button>
        {/if}
      </footer>
    {/if}
  </Dialog.Content>
</Dialog.Root>

<ConfirmDialog
  bind:open={confirmCancelOpen}
  title="Close workspace creation?"
  description="Workspace creation will continue in the background. You can monitor it from Task Monitor."
  confirmLabel="Close"
  onconfirm={() => {
    open = false
    confirmCancelOpen = false
  }}
/>
