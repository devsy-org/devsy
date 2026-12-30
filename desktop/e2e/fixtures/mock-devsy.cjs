#!/usr/bin/env node
"use strict"
// Mock devsy binary for e2e tests (cross-platform Node.js version)
// Returns canned JSON responses for each subcommand
// Handles --result-format json, --skip-platform, --skip-pro, and other flags the app sends
// Persists state to a JSON file so provider/workspace CRUD works across calls

const fs = require("node:fs")
const path = require("node:path")
const os = require("node:os")
const net = require("node:net")
const { createHash, randomUUID } = require("node:crypto")
const { mergeTasks, withFileLock } = require("./mock-task-state.cjs")

const STATE_FILE = path.join(os.tmpdir(), "devsy-mock-state.json")

function defaultState() {
  return {
    providers: {
      docker: {
        config: {
          name: "docker",
          version: "v0.5.0",
          icon: "https://devsy.sh/icons/docker.svg",
          description: "Devsy on Docker",
          source: { github: "devsy-org/devsy-provider-docker" },
          options: {
            DOCKER_HOST: {
              displayName: "Docker Host",
              description: "Docker daemon socket to connect to",
              default: "unix:///var/run/docker.sock",
              type: "string",
            },
          },
          optionGroups: [
            { name: "Connection", options: ["DOCKER_HOST"] },
            { name: "Storage", options: ["DISK_SIZE"] },
          ],
        },
        state: { initialized: true },
        default: !process.env.MOCK_NO_DEFAULT_PROVIDER,
      },
      kubernetes: {
        config: {
          name: "kubernetes",
          version: "v0.3.0",
          icon: "https://devsy.sh/icons/k8s.svg",
          description: "Devsy on Kubernetes",
          source: { github: "devsy-org/devsy-provider-kubernetes" },
          options: {},
          optionGroups: [],
        },
        state: { initialized: false },
        default: false,
      },
    },
    workspaces: [
      {
        id: "test-workspace",
        uid: "ws-001",
        source: {
          gitRepository: "https://github.com/example/repo",
          gitBranch: "main",
        },
        provider: { name: "docker" },
        ide: { name: "vscode" },
        status: "Running",
        lastUsed: "2026-04-22T10:00:00Z",
        created: "2026-04-20T08:00:00Z",
        context: "default",
      },
      {
        id: "dev-env",
        uid: "ws-002",
        source: { gitRepository: "https://github.com/example/dev" },
        provider: { name: "kubernetes" },
        ide: { name: "goland" },
        status: "Stopped",
        lastUsed: "2026-04-21T15:00:00Z",
        created: "2026-04-19T09:00:00Z",
        context: "default",
      },
    ],
    secrets: [
      { name: "E2E_API_TOKEN", context: "default", backend: "file", availability: "available", attached: true, created: "2026-04-20T08:00:00Z" },
      { name: "E2E_STAGING_TOKEN", context: "staging", backend: "keyring", availability: "available", attached: false },
    ],
    envVars: [
      { name: "E2E_API_URL", context: "default", value: "https://variables.example.test/api", attached: true },
      { name: "E2E_STAGE_NAME", context: "staging", value: "staging", attached: false },
    ],
    tasks: {},
    deletedTasks: {},
  }
}

function loadState() {
  try {
    const data = fs.readFileSync(STATE_FILE, "utf8")
    const state = JSON.parse(data)
    state.secrets ??= defaultState().secrets
    state.envVars ??= defaultState().envVars
    state.tasks = state.tasks || {}
    state.deletedTasks = state.deletedTasks || {}
    return state
  } catch {
    return defaultState()
  }
}

function saveState(state, deletedTaskIds = []) {
  withFileLock(`${STATE_FILE}.lock`, () => {
    const latest = loadState()
    const deletedTasks = {
      ...(latest.deletedTasks || {}),
      ...(state.deletedTasks || {}),
      ...Object.fromEntries(deletedTaskIds.map((id) => [id, true])),
    }
    const updated = {
      ...state,
      deletedTasks,
      tasks: mergeTasks(
        latest.tasks || {},
        state.tasks || {},
        deletedTaskIds,
        deletedTasks,
      ),
    }
    const temporaryFile = `${STATE_FILE}.${process.pid}.tmp`
    fs.writeFileSync(temporaryFile, JSON.stringify(updated, null, 2), "utf8")
    fs.renameSync(temporaryFile, STATE_FILE)
  })
}

const state = loadState()

const rawArgs = process.argv.slice(2)
if (process.env.MOCK_TERMINAL_DESTINATIONS === "1" && rawArgs[0] === "--log-level=error") rawArgs.shift()
// Context is a global flag and can precede the root command.
const contextIndex = rawArgs.indexOf("--context")
const variableContext = contextIndex >= 0 ? rawArgs[contextIndex + 1] : "default"
if (contextIndex >= 0) rawArgs.splice(contextIndex, 2)

if (rawArgs.includes("workspace") && rawArgs.includes("exec") && rawArgs.includes("rev-parse")) {
  process.stdout.write(`${"a".repeat(40)}\n`)
  process.exit(0)
}
if (rawArgs.includes("workspace") && rawArgs.includes("fork")) {
  const value = (flag) => rawArgs[rawArgs.indexOf(flag) + 1]
  if (value("--require-commit") !== "a".repeat(40)) {
    process.stderr.write("reviewed commit changed\n")
    process.exit(1)
  }
  const id = value("--id")
  state.workspaces.push({ id, uid: `fork-${id}`, context: variableContext, status: "Running", provider: { name: value("--to") } })
  saveState(state)
  process.stdout.write(JSON.stringify({ id, provider: value("--to"), folder: value("--workspace-folder"), commit: value("--require-commit") }))
  process.exit(0)
}

if (rawArgs[0] === "config" && rawArgs[1] === "plan") {
  out({
    source: rawArgs.includes("--config") ? "dockerfile" : "image",
    hostRequirements: { cpus: 4, memory: "8gb", storage: "20gb", gpu: "optional" },
    privileged: true,
    capabilities: ["NET_ADMIN"],
    mountKinds: ["bind"],
    otherAccessDeclared: true,
    waitFor: "postCreateCommand",
    lifecycle: [
      { name: "initializeCommand", location: "host", declared: true, beforeConnection: true },
      { name: "postCreateCommand", location: "container", declared: true, beforeConnection: true },
      { name: "postStartCommand", location: "container", declared: true, beforeConnection: false },
    ],
  })
  process.exit(0)
}

if (rawArgs[0] === "--version") {
  process.stdout.write("v0.1.0-test\n")
  process.exit(0)
}

function out(data) {
  process.stdout.write(
    typeof data === "string"
      ? `${data}\n`
      : `${JSON.stringify(data, null, 2)}\n`,
  )
}

function providerStatus(phase, state, step) {
  out(
    JSON.stringify({
      kind: "status",
      schemaVersion: 1,
      pipeline: "provider",
      phase,
      ...(step ? { step } : {}),
      state,
    }),
  )
}

function workspaceStatus(phase, state, step, error, operationId, parentOperationId) {
  out(
    JSON.stringify({
      kind: "status",
      schemaVersion: 1,
      pipeline: "workspace_up",
      ...(operationId ? { operationId } : {}),
      ...(parentOperationId ? { parentOperationId } : {}),
      phase,
      ...(step ? { step } : {}),
      state,
      ...(error ? { error } : {}),
    }),
  )
}

// Parse a slice of args (positional + recognized flags) into a result object.
function parseArgs(args) {
  const positional = []
  let idFlag = ""
  let providerFlag = ""
  let ideFlag = ""
  let nameFlag = ""
  let logLevel = "warn"
  let i = 0
  while (i < args.length) {
    const arg = args[i]
    if (arg === "--log-level") {
      logLevel = args[i + 1] || "warn"
      i += 2
      continue
    }
    if (arg.startsWith("--log-level=")) {
      logLevel = arg.slice("--log-level=".length)
      i++
      continue
    }
    if (arg === "--result-format") {
      i += 2
      continue
    }
    if (
      arg === "--skip-platform" ||
      arg === "--skip-pro" ||
      arg === "--force" ||
      arg.startsWith("--use=")
    ) {
      i++
      continue
    }
    if (arg === "-o" || arg === "--option") {
      i += 2
      continue
    }
    if (arg === "--id") {
      idFlag = args[i + 1] || ""
      i += 2
      continue
    }
    if (arg === "--provider") {
      providerFlag = args[i + 1] || ""
      i += 2
      continue
    }
    if (arg === "--ide") {
      ideFlag = args[i + 1] || ""
      i += 2
      continue
    }
    if (arg === "--name") {
      nameFlag = args[i + 1] || ""
      i += 2
      continue
    }
    if (["--version", "--timeout"].includes(arg)) {
      i += 2
      continue
    }
    if (arg === "--recreate" || arg === "--reset" || arg === "--dry-run") {
      i++
      continue
    }
    if (arg.startsWith("-")) {
      i++
      continue
    }
    positional.push(arg)
    i++
  }
  return { positional, idFlag, providerFlag, ideFlag, nameFlag, logLevel }
}

function emitDiagnostics(logLevel) {
  const levels = { error: 0, warn: 1, info: 2, debug: 3, trace: 4 }
  const selected = levels[logLevel] ?? levels.warn
  if (selected >= levels.info) process.stderr.write("INFO diagnostic line\n")
  if (selected >= levels.warn) process.stderr.write("WARN diagnostic line\n")
}

// Workspace verb handlers. Each accepts the slice of args AFTER its verb,
// so handlers behave identically whether invoked as `<verb> ...` (root
// shortcut) or `workspace <verb> ...` (canonical form).
function handleList() {
  out(process.env.MOCK_TERMINAL_DESTINATIONS === "1"
    ? state.workspaces.map(({ status, terminalStatusUnavailable, ...workspace }) => workspace)
    : state.workspaces)
}

function handleStatus(args) {
  const { positional } = parseArgs(args)
  const target = positional[0]
  const ws = state.workspaces.find((w) => w.id === target)
  if (ws?.terminalStatusUnavailable) {
    process.stderr.write("fixture workspace status unavailable\n")
    process.exit(1)
  }
  if (ws) {
    out({ state: ws.status })
  } else {
    out({ state: "NotFound" })
  }
}

function handleSsh(args) {
  if (process.env.MOCK_TERMINAL_DESTINATIONS === "1") {
    const { positional } = parseArgs(args)
    const target = positional[0]
    fs.appendFileSync(path.join(os.tmpdir(), "fixture-terminal-launches"), `${target} (${variableContext})\n`)
    process.stdout.write(`Fixture connected to ${target} (${variableContext})\n`)
    process.stdin.resume()
    return
  }
  process.exit(0)
}

// Adds or updates a workspace in state, preserving the existing workspace
// shape when the same id already exists so lifecycle transitions are stable.
function materializeWorkspace(wsId, source, providerFlag, ideFlag, status = "Running") {
  const existingIndex = state.workspaces.findIndex((w) => w.id === wsId)
  const now = new Date().toISOString()

  if (existingIndex >= 0) {
    // For existing workspaces, merge only lifecycle fields; preserve metadata
    const existing = state.workspaces[existingIndex]
    state.workspaces[existingIndex] = {
      ...existing,
      status,
      lastUsed: now,
    }
  } else {
    // For new workspaces, build all fields from arguments
    const entry = {
      id: wsId,
      uid: `ws-${Date.now()}`,
      source: { gitRepository: source },
      provider: { name: providerFlag || "docker" },
      ide: { name: ideFlag || "none" },
      status,
      lastUsed: now,
      created: now,
      context: "default",
    }
    state.workspaces.push(entry)
  }
  saveState(state)
}

function handleUp(args) {
  const { positional, idFlag, providerFlag, ideFlag } = parseArgs(args)
  const source = positional[0]
  const wsId =
    idFlag ||
    (source ? source.split("/").pop().replace(".git", "") : "") ||
    "workspace"

  // submits a background task instead of running to completion.
  const isDetach = args.some(
    (a) =>
      a === "--detach" ||
      a === "--detach=true" ||
      a === "-d" ||
      a === "-d=true",
  )
  if (isDetach) {
    const taskId = `task-${randomUUID()}`
    state.tasks[taskId] = {
      id: taskId,
      status: "pending",
      source,
      wsId,
      providerFlag,
      ideFlag,
    }
    saveState(state)
    out({ kind: "task", id: taskId })
    process.exit(0)
    return
  }

  workspaceStatus("building_image", "started", "Building workspace")
  const complete = () => {
  workspaceStatus("resolving_config", "started", undefined, undefined, "resolve")
  workspaceStatus("resolving_config", "succeeded", undefined, undefined, "resolve")
  workspaceStatus("preparing_devcontainer", "started", undefined, undefined, "prepare")
  workspaceStatus("building_image", "started", undefined, undefined, "build", "prepare")
  workspaceStatus("building_image", "succeeded", undefined, undefined, "build", "prepare")
  workspaceStatus("preparing_devcontainer", "succeeded", undefined, undefined, "prepare")
  workspaceStatus("starting_container", "started")
  workspaceStatus("starting_container", "succeeded")
  workspaceStatus("ready", "succeeded")
  materializeWorkspace(wsId, source, providerFlag, ideFlag, "Running")
  process.exit(0)
  }
  if (wsId === "lifecycleprobe") setTimeout(complete, 2000)
  else complete()
}

// Handlers for `workspace operation <verb>`, backing the up --detach flow above.
function handleTaskList() {
  out(Object.values(state.tasks))
}

function handleTaskGet(args) {
  const t = state.tasks[args[0]]
  if (!t) {
    process.stderr.write(`mock-devsy: task not found: ${args[0]}\n`)
    process.exit(1)
    return
  }
  out(t)
}

function handleTaskLogs(args) {
  const t = state.tasks[args[0]]
  if (!t) {
    process.stderr.write(`mock-devsy: task not found: ${args[0]}\n`)
    process.exit(1)
    return
  }

  if (t.status !== "pending") {
    // Already terminal: return the stored result instead of re-running
    // materialization and clobbering the workspace state a second time.
    if (t.status !== "succeeded") {
      out(
        JSON.stringify({
          kind: "error",
          outcome: "error",
          message: `task ${t.id} ${t.status}`,
        }),
      )
      process.exit(1)
      return
    }
    out(
      JSON.stringify({
        kind: "result",
        outcome: "success",
        containerId: `mock-container-${t.wsId}`,
        remoteUser: "vscode",
        remoteWorkspaceFolder: `/workspaces/${t.wsId}`,
      }),
    )
    process.exit(0)
    return
  }

  if (t.source && /fail/i.test(t.source)) {
    workspaceStatus("resolving_config", "started", undefined, undefined, "resolve")
    workspaceStatus("resolving_config", "succeeded", undefined, undefined, "resolve")
    workspaceStatus("preparing_devcontainer", "started", undefined, undefined, "prepare")
    workspaceStatus("building_image", "started", undefined, undefined, "build", "prepare")
    workspaceStatus("building_image", "failed", undefined, {
      code: "build_failed",
      message: "The mock image build failed.",
      hint: "Check the build output and retry.",
    }, "build", "prepare")
    t.status = "failed"
    workspaceStatus("preparing_devcontainer", "failed", undefined, {
      code: "build_failed",
      message: "The mock image build failed.",
      hint: "Check the build output and retry.",
    }, "prepare")
    saveState(state)
    out(
      JSON.stringify({
        kind: "error",
        outcome: "error",
        code: "build_failed",
        message: "The mock image build failed.",
        hint: "Check the build output and retry.",
      }),
    )
    process.exit(1)
    return
  }

  workspaceStatus("resolving_config", "started", undefined, undefined, "resolve")
  workspaceStatus("resolving_config", "succeeded", undefined, undefined, "resolve")
  workspaceStatus("preparing_devcontainer", "started", undefined, undefined, "prepare")
  workspaceStatus("building_image", "started", undefined, undefined, "build", "prepare")
  workspaceStatus("building_image", "succeeded", undefined, undefined, "build", "prepare")
  workspaceStatus("preparing_devcontainer", "succeeded", undefined, undefined, "prepare")
  workspaceStatus("starting_container", "started")
  workspaceStatus("starting_container", "succeeded")
  workspaceStatus("ready", "succeeded")
  materializeWorkspace(t.wsId, t.source, t.providerFlag, t.ideFlag)
  t.status = "succeeded"
  saveState(state)

  // Single-line NDJSON result envelope.
  out(
    JSON.stringify({
      kind: "result",
      outcome: "success",
      containerId: `mock-container-${t.wsId}`,
      remoteUser: "vscode",
      remoteWorkspaceFolder: `/workspaces/${t.wsId}`,
    }),
  )
  process.exit(0)
}

function handleTaskCancel(args) {
  const t = state.tasks[args[0]]
  if (!t) {
    process.stderr.write(`mock-devsy: task not found: ${args[0]}\n`)
    process.exit(1)
    return
  }
  // Matches the real CLI's Task.Cancel, which records the outcome as failed.
  t.status = "failed"
  saveState(state)
  out({})
}

function handleTaskRm(args) {
  const id = args[0]
  const force = args.includes("--force")
  const t = state.tasks[id]
  if (!t) {
    process.stderr.write(`mock-devsy: task not found: ${id}\n`)
    process.exit(1)
    return
  }
  if (!force && t.status !== "succeeded" && t.status !== "failed") {
    process.stderr.write(
      `mock-devsy: task ${id} is still ${t.status}; cancel it first or delete with force\n`,
    )
    process.exit(1)
    return
  }
  delete state.tasks[id]
  saveState(state, [id])
  out({})
}

function handleTask(args) {
  const verb = args[0]
  const rest = args.slice(1)
  const handlers = {
    list: () => handleTaskList(),
    ls: () => handleTaskList(),
    status: () => handleTaskGet(rest),
    describe: () => handleTaskGet(rest),
    show: () => handleTaskGet(rest),
    logs: () => handleTaskLogs(rest),
    attach: () => handleTaskLogs(rest),
    cancel: () => handleTaskCancel(rest),
    stop: () => handleTaskCancel(rest),
    rm: () => handleTaskRm(rest),
    delete: () => handleTaskRm(rest),
    remove: () => handleTaskRm(rest),
  }
  const handler = handlers[verb]
  if (!handler) {
    process.stderr.write(`mock-devsy: unknown operation subcommand '${verb}'\n`)
    process.exit(2)
    return
  }
  handler()
}

function handleStop(args) {
  const { positional } = parseArgs(args)
  const wsId = positional[0]
  workspaceStatus("stopping_workspace", "started", "Stopping workspace resources")
  const complete = () => {
    const latest = loadState()
    const ws = latest.workspaces.find((w) => w.id === wsId)
    if (ws) { ws.status = "Stopped"; saveState(latest) }
    workspaceStatus("stopping_workspace", "succeeded")
    process.exit(0)
  }
  if (wsId === "lifecycleprobe") setTimeout(complete, 2000)
  else complete()
}

function handleStart(args) {
  const { positional, idFlag, providerFlag, ideFlag } = parseArgs(args)
  const source = positional[0]
  const wsId = idFlag || source || "workspace"
  workspaceStatus("resolving_config", "started")
  workspaceStatus("resolving_config", "succeeded")
  workspaceStatus("starting_container", "started")
  setTimeout(() => {
    workspaceStatus("starting_container", "succeeded")
    workspaceStatus("ready", "succeeded")
    materializeWorkspace(wsId, source, providerFlag, ideFlag, "Running")
    process.exit(0)
  }, 500)
}

function handleDelete(args) {
  const { positional } = parseArgs(args)
  const wsId = positional[0]
  // *probe suffix delays deletion so lifecycle tests can observe in-flight state.
  const deleteMs = wsId === "lifecycleprobe" ? 8000 : /probe$/.test(wsId) ? 1500 : 0
  workspaceStatus("deleting_workspace", "started", "Removing workspace resources")
  setTimeout(() => {
    out("Deleting workspace...")
    out("Workspace deleted.")
    const latest = loadState()
    const idx = latest.workspaces.findIndex((w) => w.id === wsId)
    if (idx !== -1) {
      latest.workspaces.splice(idx, 1)
      saveState(latest)
    }
    process.exit(0)
  }, deleteMs)
}

function handleRename(args) {
  const { positional } = parseArgs(args)
  const oldId = positional[0]
  const newId = positional[1]
  if (oldId && newId) {
    const idx = state.workspaces.findIndex((w) => w.id === oldId)
    if (idx !== -1) {
      state.workspaces[idx].id = newId
      saveState(state)
    }
  }
  out("")
}

// Retained setup history for `workspace logs --source setup`. Two fixed runs
// for ws-001 let Desktop specs exercise list, read, hook filters and the
// read-only branch without a real store.
const SETUP_RUNS = {
  "11111111-1111-4111-8111-111111111111": {
    runId: "11111111-1111-4111-8111-111111111111",
    context: "default",
    workspaceUid: "ws-001",
    workspaceIdAtStart: "example-repo",
    command: "up",
    createdAt: "2026-10-30T10:00:00Z",
    commandState: "failed",
    captureState: "complete",
  },
  "22222222-2222-4222-8222-222222222222": {
    runId: "22222222-2222-4222-8222-222222222222",
    context: "default",
    workspaceUid: "ws-gone",
    workspaceIdAtStart: "deleted-project",
    command: "up",
    createdAt: "2026-10-29T10:00:00Z",
    commandState: "failed",
    captureState: "partial",
  },
  "33333333-3333-4333-8333-333333333333": {
    runId: "33333333-3333-4333-8333-333333333333",
    context: "default",
    workspaceUid: "ws-gone",
    workspaceIdAtStart: "deleted-unavailable",
    command: "up",
    createdAt: "2026-10-28T10:00:00Z",
    commandState: "failed",
    captureState: "unavailable",
  },
  "44444444-4444-4444-8444-444444444444": {
    runId: "44444444-4444-4444-8444-444444444444",
    context: "default",
    workspaceUid: "ws-gone",
    workspaceIdAtStart: "deleted-recording",
    command: "up",
    createdAt: "2026-10-27T10:00:00Z",
    commandState: "failed",
    captureState: "recording",
  },
  "55555555-5555-4555-8555-555555555555": {
    runId: "55555555-5555-4555-8555-555555555555",
    context: "default",
    workspaceUid: "ws-gone",
    workspaceIdAtStart: "deleted-success",
    command: "up",
    createdAt: "2026-10-26T10:00:00Z",
    commandState: "succeeded",
    captureState: "partial",
  },
}
const SETUP_STARTS = path.join(os.tmpdir(), "devsy-mock-setup-starts.jsonl")
const SETUP_PASSED = "66666666-6666-4666-8666-666666666666"
const SETUP_DEFERRED_FAILURE = "77777777-7777-4777-8777-777777777777"
if (fs.existsSync(SETUP_STARTS)) {
  SETUP_RUNS[SETUP_PASSED] = {
    runId: SETUP_PASSED,
    context: "default",
    workspaceUid: "ws-001",
    workspaceIdAtStart: "test-workspace",
    command: "up",
    createdAt: "2026-10-28T10:00:00Z",
    commandState: "succeeded",
    captureState: "complete",
  }
  SETUP_RUNS[SETUP_DEFERRED_FAILURE] = {
    ...SETUP_RUNS[SETUP_PASSED],
    runId: SETUP_DEFERRED_FAILURE,
    createdAt: "2026-10-31T10:00:00Z",
    captureState: "partial",
  }
}
const SETUP_PRODUCER = "b0000000-0000-4000-8000-000000000001"
const SETUP_INV = "a1111111-0000-4000-8000-000000000001"

function setupRecords(runId) {
  let sequence = 0
  const rec = (patch) => ({
    schemaVersion: 1,
    runId,
    producerId: SETUP_PRODUCER,
    sequence: ++sequence,
    time: "2026-10-30T10:00:01Z",
    ...patch,
  })
  if (runId === SETUP_PASSED) {
    return [rec({ kind: "invocation", invocationId: SETUP_INV, hook: "postCreateCommand", phase: "lifecycle", state: "succeeded", exitCode: 0 })]
  }
  return [
    rec({ kind: "invocation", invocationId: SETUP_INV, hook: "postCreateCommand", phase: "lifecycle", state: "running" }),
    rec({ kind: "output", invocationId: SETUP_INV, stream: "stdout", text: "npm install\n", bytes: 12 }),
    rec({ kind: "output", invocationId: SETUP_INV, stream: "stderr", text: "{\"level\":\"error\",\"msg\":\"literal\"}\n", bytes: 33 }),
    rec({ kind: "invocation", invocationId: SETUP_INV, hook: "postCreateCommand", phase: "lifecycle", state: "failed", exitCode: 1 }),
  ]
}

function handleSetupLogs(args) {
  const flag = (name) => {
    const i = args.indexOf(name)
    return i === -1 ? undefined : args[i + 1]
  }
  if (args.includes("--list")) {
    // A leading workspace argument limits the index to that workspace.
    const scoped = args.length > 0 && !args[0].startsWith("-")
    const runs = Object.values(SETUP_RUNS).filter(
      (r) =>
        r.context === variableContext &&
        !(scoped && r.workspaceUid === "ws-gone"),
    )
    out({ schemaVersion: 1, runs, hasMore: false })
    return
  }
  const run = SETUP_RUNS[flag("--run")]
  if (!run) {
    process.stderr.write("mock-devsy: run not found\n")
    process.exit(1)
  }
  out({
    schemaVersion: 1,
    run,
    records: setupRecords(run.runId),
    nextCursor: "mock-cursor",
    hasMore: false,
    complete: true,
  })
}

function handleLogs(args) {
  if (flagValue(args, "--source") === "setup") handleSetupLogs(args)
  else out("")
}

function flagValue(args, name) {
  const i = args.indexOf(name)
  return i === -1 ? undefined : args[i + 1]
}

// Unimplemented workspace verbs: exit 0 with empty output.
function handleNoop() {
  out("")
}

const workspaceHandlers = {
  list: handleList,
  ls: handleList,
  status: handleStatus,
  ssh: handleSsh,
  up: handleUp,
  operation: handleTask,
  start: handleStart,
  stop: handleStop,
  delete: handleDelete,
  rename: handleRename,
  logs: handleLogs,
  exec: handleNoop,
  build: handleNoop,
  export: handleNoop,
  import: handleNoop,
  ping: handleNoop,
  troubleshoot: handleNoop,
}

// Feature verb handlers.
function handleFeatureUpgrade() {
  out("Already up to date.")
  process.exit(0)
}

function handleFeatureNoop() {
  out("")
  process.exit(0)
}

const featureHandlers = {
  upgrade: handleFeatureUpgrade,
  outdated: handleFeatureNoop,
  info: handleFeatureNoop,
  manifest: handleFeatureNoop,
  tags: handleFeatureNoop,
  package: handleFeatureNoop,
  publish: handleFeatureNoop,
  test: handleFeatureNoop,
  "resolve-deps": handleFeatureNoop,
  docs: handleFeatureNoop,
}

// ---- gateway ----------------------------------------------------------------
// Models `devsy gateway ...` after cmd/gateway/*.go. Each CLI call is a new
// process, so the policy and worker live in a JSON file named by
// DEVSY_MOCK_GATEWAY_STATE. Without it the state is fresh and never saved.
// A spec can seed that file before launch or edit it (under the `.lock` file
// beside it) while the app runs. Besides the policy it holds the knobs:
//   worker               what the running worker reports, or null when none runs
//   persistedBindFailed  bind failure recorded by a worker that has exited
//   bindFailure          start fails to bind with this text
//   hostKey              the host key exists (set by a start or a config call;
//                        a file that seeds a listening worker gets it too)
//   users                container accounts that exist
//   failNext             [{ command, message }] one-shot CLI failures
//   delayNext            [{ command, ms }] one-shot late answers: the command
//                        reads state now and replies after the delay
// DEVSY_MOCK_GATEWAY_LOG, when set, gets one JSON line per gateway call. A
// delayed call adds two lines with an "event" field, "captured" and "released".
const GATEWAY_STATE_PATH = process.env.DEVSY_MOCK_GATEWAY_STATE || ""
const GATEWAY_LOG_PATH = process.env.DEVSY_MOCK_GATEWAY_LOG || ""
const GATEWAY_HOST_KEY_LINE =
  "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIE2EHostKeyMockMockMockMockMockMockMock"
const GATEWAY_HOST_KEY_FINGERPRINT = "SHA256:e2eHostKeyFingerprintMock"

class GatewayError extends Error {}

function gatewayFail(message) {
  throw new GatewayError(message)
}

function gatewayDefaults() {
  return {
    configured: false,
    gateway: {
      id: "gw-e2e-mock",
      enabled: false,
      listenAddress: "127.0.0.1:22022",
      advertisedHost: "",
      generation: 1,
    },
    worker: null,
    persistedBindFailed: "",
    bindFailure: "",
    hostKey: false,
    users: ["vscode", "dev"],
    workspaces: [],
    grants: [],
    connections: [],
    seq: 0,
    failNext: [],
    delayNext: [],
  }
}

function gatewayLoad() {
  const fresh = gatewayDefaults()
  if (!GATEWAY_STATE_PATH) return fresh
  try {
    const saved = JSON.parse(fs.readFileSync(GATEWAY_STATE_PATH, "utf8"))
    return {
      ...fresh,
      ...saved,
      gateway: { ...fresh.gateway, ...saved.gateway },
      hostKey: saved.hostKey ?? saved.worker?.state === "listening",
    }
  } catch {
    return fresh
  }
}

function gatewaySave(s) {
  if (!GATEWAY_STATE_PATH) return
  const tmp = `${GATEWAY_STATE_PATH}.${process.pid}.tmp`
  fs.writeFileSync(tmp, JSON.stringify(s, null, 2), "utf8")
  fs.renameSync(tmp, GATEWAY_STATE_PATH)
}

// Runs fn on the loaded state under the lock and saves it afterwards. A throw
// skips the save, like a CLI call that fails before it commits.
function gatewayLocked(fn) {
  const run = () => {
    const s = gatewayLoad()
    const result = fn(s)
    gatewaySave(s)
    return result
  }
  if (!GATEWAY_STATE_PATH) return run()
  return withFileLock(`${GATEWAY_STATE_PATH}.lock`, run)
}

const GATEWAY_VALUE_FLAGS = new Set([
  "name",
  "public-key-file",
  "user",
  "listen",
  "advertise-host",
  "context",
  "result-format",
  "log-level",
  "log-format",
  "timeout",
])

function gatewayParse(args) {
  const positional = []
  const flags = {}
  for (let i = 0; i < args.length; i++) {
    const arg = args[i]
    if (!arg.startsWith("--")) {
      positional.push(arg)
      continue
    }
    const eq = arg.indexOf("=")
    const name = eq === -1 ? arg.slice(2) : arg.slice(2, eq)
    if (eq !== -1) flags[name] = arg.slice(eq + 1)
    else if (GATEWAY_VALUE_FLAGS.has(name)) flags[name] = args[++i] ?? ""
    else flags[name] = "true"
  }
  return { positional, flags }
}

// The address value, not its spelling: [0:0:0:0:0:0:0:1] and [::1] match. An
// IPv4-mapped IPv6 address comes back in its hex form (::ffff:7f00:1).
function gatewayCanonicalHost(host) {
  const bare = host.replace(/^\[|\]$/g, "")
  if (net.isIPv4(bare)) return bare
  if (!net.isIPv6(bare) || bare.includes("%")) return null
  return new URL(`http://[${bare}]/`).hostname.slice(1, -1)
}

function gatewayIsLoopback(addr) {
  const ip = gatewayCanonicalHost(gatewaySplitHostPort(addr)[0])
  return (
    ip !== null &&
    (ip.startsWith("127.") ||
      ip === "::1" ||
      /^::ffff:7f[0-9a-f]{2}:[0-9a-f]{1,4}$/.test(ip))
  )
}

function gatewaySplitHostPort(addr) {
  const i = addr.lastIndexOf(":")
  return [addr.slice(0, i), addr.slice(i + 1)]
}

// Like netip.ParseAddrPort: an IPv4 host is bare, an IPv6 host is bracketed.
function gatewayParseListen(addr) {
  const m = /^(?:\[([^\]]+)\]|([^:[\]]+)):(\d+)$/.exec(addr)
  const validHost = m && (m[1] ? net.isIPv6(m[1]) && !m[1].includes("%") : net.isIPv4(m[2]))
  if (!validHost) gatewayFail(`listen address must be IP:port: invalid address "${addr}"`)
  const port = Number(m[3])
  if (port < 1024 || port > 65535) gatewayFail("port must be 1024-65535")
  if (port === 2222) gatewayFail("port 2222 is reserved")
}

function gatewayView(s) {
  const g = s.gateway
  return {
    gatewayId: g.id,
    enabled: g.enabled,
    listenAddress: g.listenAddress,
    advertisedHost: g.advertisedHost,
    remoteReachable: !gatewayIsLoopback(g.listenAddress),
    generation: g.generation,
  }
}

function gatewayWorkerListening(s) {
  return s.worker?.state === "listening"
}

function gatewayWorkerView(s) {
  const w = s.worker
  if (w) {
    return {
      state: w.state,
      ...(w.listenAddress ? { listenAddress: w.listenAddress } : {}),
      appliedGeneration: w.appliedGeneration ?? s.gateway.generation,
      ...(w.startedAt ? { startedAt: w.startedAt } : {}),
      ...(w.error ? { error: w.error } : {}),
    }
  }
  if (s.persistedBindFailed)
    return {
      state: "bind-failed",
      appliedGeneration: 0,
      error: s.persistedBindFailed,
    }
  return { state: "stopped", appliedGeneration: 0 }
}

function gatewayGrantState(s, g) {
  if (g.revoked) return "revoked"
  if (g.enabled === false) return "disabled"
  const w = s.workspaces.find(
    (x) => x.context === g.context && x.workspaceUid === g.workspaceUid,
  )
  if (!w?.enabled) return "workspace-disabled"
  if (!s.gateway.enabled) return "gateway-disabled"
  return "active"
}

function gatewayGrantView(s, g) {
  return {
    id: g.id,
    label: g.label,
    context: g.context,
    workspaceId: g.workspaceId,
    workspaceUid: g.workspaceUid,
    user: g.user,
    uid: g.uid ?? 1000,
    gid: g.gid ?? 1000,
    fingerprint: g.fingerprint ?? `SHA256:e2eClient${g.id}`,
    state: gatewayGrantState(s, g),
    createdAt: g.createdAt ?? "2026-01-01T00:00:00Z",
  }
}

// Same record lookup as cmd/gateway/workspace.go, against the mock workspaces.
function gatewayResolveWorkspace(contextName, id) {
  const ws = state.workspaces.find(
    (w) => w.id === id && (w.context ?? "default") === contextName,
  )
  if (!ws) gatewayFail(`workspace "${id}" not found in context "${contextName}"`)
  if (!ws.uid)
    gatewayFail(`workspace "${id}" has no uid; recreate it with a current devsy`)
  return ws
}

// Mirrors gateway.ParsePublicKey for the one key type the specs use.
function gatewayParseKey(text) {
  if (text.includes("PRIVATE KEY"))
    gatewayFail("input contains a private key, supply the public key instead")
  const line = text.split(/\r?\n/).find((l) => l.trim() && !l.startsWith("#"))
  const fields = (line ?? "").trim().split(/\s+/)
  const blob = Buffer.from(fields[1] ?? "", "base64")
  const typeLen = blob.length >= 4 ? blob.readUInt32BE(0) : -1
  const type = typeLen > 0 ? blob.subarray(4, 4 + typeLen).toString() : ""
  if (!fields[0] || type !== fields[0])
    gatewayFail("malformed public key: ssh: no key found")
  if (type !== "ssh-ed25519") gatewayFail(`unsupported public key type "${type}"`)
  if (blob.length !== 4 + typeLen + 4 + 32)
    gatewayFail("malformed public key: ssh: invalid ed25519 key")
  const digest = createHash("sha256").update(blob).digest("base64")
  return { fingerprint: `SHA256:${digest.replace(/=+$/, "")}` }
}

function gatewayVerifyUser(s, user) {
  if (user === "root")
    gatewayFail(
      'container user "root" resolves to root (uid 0, gid 0): the grant does not carry a verified non-root account',
    )
  if (!s.users.includes(user))
    gatewayFail(
      `the container user "${user}" does not exist: id: '${user}': no such user`,
    )
}

// A change is applied by the worker only when one answers.
function gatewayApplied(s) {
  return gatewayWorkerListening(s)
    ? { appliedBy: "worker", appliedGeneration: s.gateway.generation }
    : { appliedBy: "policy-file", appliedGeneration: 0 }
}

function gatewayRequireWorker(s) {
  if (!gatewayWorkerListening(s))
    gatewayFail(
      "the gateway is not running: dial unix gateway.sock: connect: no such file or directory",
    )
}

function gatewayClientConfig(s, g) {
  const [host, port] = gatewaySplitHostPort(s.gateway.listenAddress)
  let hostName = s.gateway.advertisedHost
  let note = ""
  if (!hostName) {
    const ip = gatewayCanonicalHost(host)
    if (ip === "0.0.0.0" || ip === "::")
      gatewayFail(
        "the gateway listens on all interfaces; set the host clients use with `devsy gateway configure --advertise-host HOST`",
      )
    hostName = host
    if (gatewayIsLoopback(s.gateway.listenAddress))
      note = "The gateway listens on loopback, so this works from this machine only."
  }
  s.hostKey = true
  const alias = `devsy-gateway-${s.gateway.id}`
  const sshConfig = `${[
    `Host ${g.workspaceId}-${g.id}`,
    `  HostName ${hostName}`,
    `  Port ${port}`,
    `  User ${g.id}`,
    "  IdentityFile ~/.ssh/YOUR_PRIVATE_KEY",
    "  IdentitiesOnly yes",
    `  HostKeyAlias ${alias}`,
    "  UserKnownHostsFile ~/.ssh/devsy-gateway-known-hosts",
    "  StrictHostKeyChecking yes",
    "  ForwardAgent no",
  ].join("\n")}\n`
  return {
    grantId: g.id,
    host: hostName,
    port,
    user: g.id,
    hostKeyAlias: alias,
    hostKeyLine: GATEWAY_HOST_KEY_LINE,
    hostKeyFingerprint: GATEWAY_HOST_KEY_FINGERPRINT,
    clientKeyFingerprint: g.fingerprint ?? `SHA256:e2eClient${g.id}`,
    sshConfig,
    knownHostsLine: `${alias} ${GATEWAY_HOST_KEY_LINE}`,
    ...(note ? { note } : {}),
  }
}

function gatewaySetAccess(s, { positional, flags }, enabled) {
  const contextName = flags.context || "default"
  const ws = gatewayResolveWorkspace(contextName, positional[0])
  s.configured = true
  const found = s.workspaces.find(
    (x) => x.context === contextName && x.workspaceUid === ws.uid,
  )
  if (found) found.enabled = enabled
  else s.workspaces.push({ context: contextName, workspaceUid: ws.uid, enabled })
  if (!enabled)
    s.connections = s.connections.filter(
      (c) => !(c.context === contextName && c.workspaceUid === ws.uid),
    )
  s.gateway.generation += 1
  return {
    context: contextName,
    workspaceId: ws.id,
    workspaceUid: ws.uid,
    enabled,
    ...gatewayApplied(s),
    policyGeneration: s.gateway.generation,
  }
}

// Each handler gets the state and the parsed args and returns the JSON result.
const gatewayHandlers = {
  status(s) {
    if (!s.configured) return { configured: false, worker: gatewayWorkerView(s) }
    return {
      configured: true,
      gateway: gatewayView(s),
      worker: gatewayWorkerView(s),
      ...(s.hostKey ? { hostKeyFingerprint: GATEWAY_HOST_KEY_FINGERPRINT } : {}),
    }
  },

  list(s) {
    return {
      gateway: gatewayView(s),
      grants: s.grants.map((g) => gatewayGrantView(s, g)),
      workspaces: s.workspaces.map((w) => ({
        context: w.context,
        workspaceUid: w.workspaceUid,
        enabled: w.enabled,
      })),
    }
  },

  configure(s, { flags }) {
    const listen = flags.listen ?? ""
    const advertise = flags["advertise-host"] ?? ""
    if (!listen && !advertise) gatewayFail("pass --listen or --advertise-host")
    if (listen) gatewayParseListen(listen)
    s.configured = true
    if (listen) s.gateway.listenAddress = listen
    if (advertise) s.gateway.advertisedHost = advertise
    s.gateway.generation += 1
    if (gatewayWorkerListening(s) && listen) s.worker.listenAddress = listen
    return gatewayView(s)
  },

  start(s) {
    s.configured = true
    s.gateway.enabled = true
    s.gateway.generation += 1
    if (s.bindFailure) {
      // The failed start still records the bind failure and the saved choice.
      s.worker = null
      s.persistedBindFailed = s.bindFailure
      gatewaySave(s)
      gatewayFail(`the gateway could not bind its address: ${s.bindFailure}`)
    }
    s.persistedBindFailed = ""
    s.hostKey = true
    s.worker = {
      state: "listening",
      listenAddress: s.gateway.listenAddress,
      startedAt: new Date().toISOString(),
    }
    return gatewayWorkerView(s)
  },

  stop(s) {
    s.configured = true
    s.gateway.enabled = false
    s.worker = null
    s.persistedBindFailed = ""
    s.connections = []
    return { stopped: true }
  },

  grant(s, { positional, flags }) {
    if (!flags.name || !flags["public-key-file"])
      gatewayFail("--name and --public-key-file are required")
    let keyText
    try {
      keyText = fs.readFileSync(flags["public-key-file"], "utf8")
    } catch (error) {
      gatewayFail(`open ${flags["public-key-file"]}: ${error.code}`)
    }
    const key = gatewayParseKey(keyText)
    const contextName = flags.context || "default"
    const ws = gatewayResolveWorkspace(contextName, positional[0])
    const user = flags.user || "vscode"
    gatewayVerifyUser(s, user)
    s.configured = true
    s.seq += 1
    const grant = {
      id: `g-mock${String(s.seq).padStart(4, "0")}`,
      label: flags.name,
      context: contextName,
      workspaceId: ws.id,
      workspaceUid: ws.uid,
      user,
      uid: 1000,
      gid: 1000,
      fingerprint: key.fingerprint,
      revoked: false,
      enabled: true,
      createdAt: new Date().toISOString(),
    }
    s.grants.push(grant)
    s.gateway.generation += 1
    return gatewayGrantView(s, grant)
  },

  enable: (s, args) => gatewaySetAccess(s, args, true),
  disable: (s, args) => gatewaySetAccess(s, args, false),

  revoke(s, { positional }) {
    const g = s.grants.find((x) => x.id === positional[0])
    if (!g) gatewayFail(`grant "${positional[0]}" not found`)
    g.revoked = true
    s.connections = s.connections.filter((c) => c.grantId !== g.id)
    s.gateway.generation += 1
    return {
      grantId: g.id,
      ...gatewayApplied(s),
      policyGeneration: s.gateway.generation,
    }
  },

  config(s, { positional }) {
    const g = s.grants.find((x) => x.id === positional[0])
    if (!g || g.revoked) gatewayFail(`grant "${positional[0]}" not found or revoked`)
    return gatewayClientConfig(s, g)
  },

  sessions(s) {
    gatewayRequireWorker(s)
    return s.connections.map((c) => ({
      grantGeneration: 1,
      workspaceGeneration: 1,
      fingerprint: "SHA256:e2eClientFingerprintMock",
      startedAt: "2026-01-01T00:00:00Z",
      phase: "connected",
      ...c,
    }))
  },

  disconnect(s, { positional }) {
    gatewayRequireWorker(s)
    const id = positional[0]
    if (!s.connections.some((c) => c.id === id))
      gatewayFail(`connection "${id}" not found`)
    s.connections = s.connections.filter((c) => c.id !== id)
    return { connectionId: id, closed: true }
  },
}

// Same shape as the CLI's JSON error envelope, which the app reads from stderr.
function gatewayWriteError(message) {
  process.stderr.write(
    `${JSON.stringify({
      schemaVersion: 1,
      kind: "error",
      outcome: "error",
      code: "UNKNOWN",
      message,
    })}\n`,
  )
}

function handleGateway(args) {
  const verb = args[0]
  const parsed = gatewayParse(args.slice(1))
  if (GATEWAY_LOG_PATH)
    fs.appendFileSync(GATEWAY_LOG_PATH, `${JSON.stringify({ verb, args })}\n`)
  const handler = gatewayHandlers[verb]
  if (!handler) {
    process.stderr.write(`mock-devsy: unknown gateway subcommand '${verb}'\n`)
    process.exitCode = 2
    return
  }
  // One-shot knobs apply to the next matching call, before it does any work.
  const knobs = gatewayLocked((s) => {
    const fail = s.failNext.findIndex((f) => f.command === verb)
    const delay = s.delayNext.findIndex((d) => d.command === verb)
    return {
      fail: fail === -1 ? undefined : s.failNext.splice(fail, 1)[0],
      delayMs: delay === -1 ? 0 : s.delayNext.splice(delay, 1)[0].ms,
    }
  })
  const event = (name) => {
    if (GATEWAY_LOG_PATH)
      fs.appendFileSync(GATEWAY_LOG_PATH, `${JSON.stringify({ verb, event: name })}\n`)
  }
  try {
    if (knobs.fail) gatewayFail(knobs.fail.message)
    const result = gatewayLocked((s) => handler(s, parsed))
    if (knobs.delayMs) {
      // The answer is late but not fresh: it carries the state read above.
      event("captured")
      Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, knobs.delayMs)
      event("released")
    }
    process.stdout.write(`${JSON.stringify(result, null, 2)}\n`)
  } catch (error) {
    if (!(error instanceof GatewayError)) throw error
    gatewayWriteError(error.message)
    process.exitCode = 1
  }
}

if (rawArgs[0] === "gateway") {
  handleGateway(rawArgs.slice(1))
  return
}

const cmd = rawArgs[0] || ""
emitDiagnostics(parseArgs(rawArgs).logLevel)

if (cmd === "pool" && process.env.MOCK_POOL_HOME) {
  const binary = path.resolve(__dirname, "../../resources/bin/devsy")
  const result = require("node:child_process").spawnSync(binary, rawArgs, {
    env: {
      ...process.env,
      DEVSY_HOME: process.env.MOCK_POOL_HOME,
      DEVSY_DISABLE_TELEMETRY: "true",
    },
    stdio: "inherit",
  })
  if (result.error) throw result.error
  process.exit(result.status ?? 1)
}
if (cmd === "agent" && rawArgs[1] === "verify") {
  const id = rawArgs.find((arg) => arg.startsWith("--from-git="))?.slice(11)
  if (id === "error") process.exit(1)
  if (id === "malformed") {
    process.stdout.write("not json")
    process.exit(0)
  }
  const mismatch = id === "mismatch"
  const unmet = id === "unmet" || rawArgs.some((arg) => arg.startsWith("--require-commit="))
  out({ id, outcome: id === "unmet" ? "rejected" : "delivered", matches: !mismatch, problems: mismatch ? ["Evidence changed"] : [] })
  process.exit(mismatch ? 2 : unmet ? 3 : 0)
}

if (cmd === "agent" && rawArgs[1] === "compare") {
  require("./mock-compare.cjs")(rawArgs.slice(2), out)
  return
}

if (cmd === "agent") {
  if (rawArgs[1] === "start" && fs.existsSync(SETUP_STARTS)) {
    const workspace = rawArgs[2]
    const setupFlag = rawArgs.find((arg) => arg.startsWith("--require-setup="))
    const runId = setupFlag?.slice("--require-setup=".length) ?? null
    fs.appendFileSync(SETUP_STARTS, `${JSON.stringify({ workspace, context: variableContext, runId })}\n`)
    const run = SETUP_RUNS[runId]
    const target = state.workspaces.find((entry) => entry.id === workspace && entry.context === variableContext)
    if (setupFlag && (!run || !target || run.workspaceUid !== target.uid || run.context !== variableContext || runId !== SETUP_PASSED)) {
      process.stderr.write(`${JSON.stringify({
        schemaVersion: 1,
        kind: "error",
        outcome: "error",
        code: "UNKNOWN",
        message: "Required setup run did not pass: a setup hook failed",
      })}\n`)
      process.exitCode = 1
      return
    }
  }
  require("./mock-agent.cjs")(rawArgs.slice(1), out)
  return
}

// Canonical form: `devsy feature <verb> ...`
if (cmd === "feature") {
  const verb = rawArgs[1]
  const handler = featureHandlers[verb]
  if (!handler) {
    process.stderr.write(`mock-devsy: unknown feature subcommand '${verb}'\n`)
    process.exit(2)
  }
  handler(rawArgs.slice(2))
  process.exit(0)
}

// Canonical form: `devsy workspace <verb> ...`
if (cmd === "workspace") {
  const verb = rawArgs[1]
  const handler = workspaceHandlers[verb]
  if (!handler) {
    process.stderr.write(`mock-devsy: unknown workspace subcommand '${verb}'\n`)
    process.exit(2)
  }
  // No unconditional exit(0) here: handleDelete's setTimeout would get killed
  // before firing. `return` still skips the non-workspace switch below.
  handler(rawArgs.slice(2))
  return
}

// Non-workspace top-level commands (preserved verbatim).
const parsed = parseArgs(rawArgs)
const sub = parsed.positional[1] || ""
const extra = parsed.positional[2] || ""
const extra2 = parsed.positional[3] || ""
const { nameFlag } = parsed

switch (cmd) {
  case "provider":
    switch (sub) {
      case "list":
        out(rawArgs.includes("--available")
          ? ["docker", "kubernetes", "microsandbox", "terraform", "civo"]
          : state.providers)
        break
      case "get":
      case "options":
        out({
          DOCKER_HOST: {
            name: "DOCKER_HOST",
            displayName: "Docker Host",
            description: "Docker daemon socket to connect to",
            default: "unix:///var/run/docker.sock",
            value: "unix:///var/run/docker.sock",
            type: "string",
          },
          DISK_SIZE: {
            name: "DISK_SIZE",
            displayName: "Disk Size",
            description: "Size of the disk in GB",
            default: "30",
            value: "30",
            type: "string",
          },
        })
        break
      case "add": {
        const provName = nameFlag || extra
        if (provName) {
          const takesDefault = !rawArgs.includes("--use=false")
          if (takesDefault) {
            for (const key of Object.keys(state.providers)) {
              state.providers[key].default = false
            }
          }
          state.providers[provName] = {
            config: {
              name: provName,
              version: "v0.1.0",
              icon: "",
              description: "",
              source: { raw: extra },
              options: {},
              optionGroups: [],
            },
            state: { initialized: false },
            default: takesDefault,
          }
          saveState(state)
        }
        // No ready phase: install finished, init has not run.
        providerStatus("installing_provider", "started")
        providerStatus("installing_provider", "succeeded", provName)
        process.exit(0)
        break
      }
      case "init": {
        const provName = extra || providerFlag
        providerStatus("resolving_options", "started", provName)
        providerStatus("resolving_options", "succeeded", provName)
        providerStatus("running_init", "started", provName)
        // *probe suffix delays init so lifecycle tests can observe in-flight state.
        const initMs = /probe$/.test(provName) ? 5000 : 150
        setTimeout(() => {
          const latest = loadState()
          if (provName && latest.providers[provName]) {
            latest.providers[provName].state.initialized = true
            saveState(latest)
          }
          providerStatus("running_init", "succeeded", provName)
          providerStatus("ready", "succeeded", provName)
          process.exit(0)
        }, initMs)
        break
      }
      case "delete": {
        const provName = extra
        if (provName && state.providers[provName]) {
          delete state.providers[provName]
          saveState(state)
        }
        out("")
        break
      }
      case "rename": {
        const oldName = extra
        const newName = nameFlag || extra2
        if (oldName && newName && state.providers[oldName]) {
          const entry = state.providers[oldName]
          entry.config.name = newName
          state.providers[newName] = entry
          delete state.providers[oldName]
          saveState(state)
        }
        out("")
        break
      }
      case "configure": {
        const provName = extra
        if (provName && state.providers[provName]) {
          state.providers[provName].state.initialized = true
          saveState(state)
        }
        out("")
        break
      }
      case "use": {
        const provName = extra
        if (provName && state.providers[provName]) {
          for (const key of Object.keys(state.providers)) {
            state.providers[key].default = false
          }
          state.providers[provName].default = true
          saveState(state)
        }
        out("")
        break
      }
      case "set-source": {
        const provName = extra
        if (provName && state.providers[provName]) {
          state.providers[provName].state.initialized = false
          saveState(state)
        }
        providerStatus("installing_provider", "started", provName)
        providerStatus("installing_provider", "succeeded", provName)
        process.exit(0)
        break
      }
      case "versions":
        out([])
        break
      case "set":
      case "set-options":
      case "update":
        out("")
        break
      default:
        out("")
        break
    }
    break

  case "machine":
    switch (sub) {
      case "list":
        out([])
        break
      case "status":
        out({ state: "Running" })
        break
      case "create":
      case "delete":
      case "start":
      case "stop":
        out("")
        break
      default:
        out("")
        break
    }
    break

  case "context":
    switch (sub) {
      case "list":
        out([
          { name: "default", default: state.terminalContext !== "staging" },
          { name: "staging", default: state.terminalContext === "staging" },
        ])
        break
      case "get":
        out({
          TELEMETRY: { value: "true" },
          AGENT_URL: { value: "" },
          DOTFILES_URL: { value: "" },
          DOTFILES_SCRIPT: { value: "" },
          SSH_INJECT_DOCKER_CREDENTIALS: { value: "true" },
          SSH_INJECT_GIT_CREDENTIALS: { value: "true" },
          SSH_INJECT_GITHUB_CREDENTIALS: { value: "false" },
          GIT_SSH_SIGNATURE_FORWARDING: { value: "true" },
          SSH_AGENT_FORWARDING: { value: "true" },
          SSH_ADD_PRIVATE_KEYS: { value: "true" },
          SSH_STRICT_HOST_KEY_CHECKING: { value: "false" },
          GPG_AGENT_FORWARDING: { value: "false" },
          AGENT_INJECT_TIMEOUT: { value: "20" },
          REGISTRY_CACHE: { value: "" },
          EXIT_AFTER_TIMEOUT: { value: "true" },
          SSH_CONFIG_PATH: { value: "" },
          SSH_CONFIG_INCLUDE_PATH: { value: "" },
          ...(state.contextOptions?.[variableContext] || {}),
        })
        break
      case "set": {
        if (state.failContextSave) {
          process.stderr.write("fixture context save failure\n")
          process.exit(1)
        }
        const name = extra || variableContext
        state.contextOptions ??= {}
        state.contextOptions[name] ??= {}
        for (let i = 0; i < rawArgs.length; i++) {
          if (rawArgs[i] === "-o") {
            const [key, ...values] = rawArgs[++i].split("=")
            state.contextOptions[name][key] = {value: values.join("=")}
          }
        }
        saveState(state)
        out("")
        break
      }
      case "use":
      case "create":
      case "delete":
        out("")
        break
      default:
        out("")
        break
    }
    break

  case "secret":
  case "env": {
    const rows = cmd === "secret" ? state.secrets : state.envVars
    if (sub === "protection" && extra === "status") {
      out({ availability: "available", keySource: "file", remembered: false,
        rememberedAvailable: true, fileEntries: state.secrets.filter((row) => row.backend === "file") })
    } else if (sub === "list") out(rows)
    else if (["set", "delete", "attach", "detach"].includes(sub)) {
      const index = rows.findIndex((row) => row.name === extra && row.context === variableContext)
      if (sub === "set") {
        const row = cmd === "secret"
          ? { name: extra, context: variableContext, backend: "file", availability: "available", attached: false }
          : { name: extra, context: variableContext, value: rawArgs[rawArgs.indexOf("--value") + 1] ?? "", attached: false }
        if (cmd === "secret" && rawArgs.includes("--stdin")) fs.readFileSync(0, "utf8")
        if (index >= 0) rows[index] = { ...rows[index], ...row, attached: rows[index].attached }
        else rows.push(row)
      } else if (sub === "delete" && index >= 0) rows.splice(index, 1)
      else if (index >= 0) rows[index].attached = sub === "attach"
      saveState(state)
      out("")
    } else out("")
    break
  }

  case "version":
    out("v0.1.0-test")
    break

  default:
    process.stderr.write(`mock-devsy: unknown command '${cmd}'\n`)
    process.exit(1)
}
