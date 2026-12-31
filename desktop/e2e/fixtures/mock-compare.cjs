"use strict"
const fs = require("node:fs")
const os = require("node:os")
const path = require("node:path")

const FILE = path.join(os.tmpdir(), "devsy-mock-compare.json")
const POLL_MS = 100
const LIMIT_MS = 90_000

function load() {
  try {
    return JSON.parse(fs.readFileSync(FILE, "utf8"))
  } catch {
    return { comparisons: {}, release: false }
  }
}

function save(state) {
  const temp = `${FILE}.${process.pid}`
  fs.writeFileSync(temp, JSON.stringify(state))
  fs.renameSync(temp, FILE)
}

function values(args, flag) {
  return args.flatMap((arg, index) => (arg === flag ? [args[index + 1]] : []))
}

function positionals(args) {
  const found = []
  for (let index = 0; index < args.length; index++) {
    if (args[index] === "--force") continue
    if (args[index].startsWith("--")) {
      if (!args[index].includes("=")) index++
    }
    else found.push(args[index])
  }
  return found
}

function fail(message) {
  process.stderr.write(
    `${JSON.stringify({ kind: "error", outcome: "error", code: "UNKNOWN", message })}\n`,
  )
  process.exit(1)
}

function finish(name, state) {
  const current = load()
  const comparison = current.comparisons[name]
  if (!comparison) return
  comparison.pid = 0
  comparison.candidates = comparison.candidates.map((candidate) => ({
    ...candidate,
    state,
    ...(state === "changed"
      ? { files: 1, insertions: 1, deletions: 1, agentSeconds: 2, tree: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" }
      : {}),
  }))
  comparison.review =
    state === "changed"
      ? comparison.candidates.map((candidate) => ({
          id: candidate.id,
          files: [
            { path: "greet.py", status: "modified", added: 1, removed: 1 },
          ],
        }))
      : []
  save(current)
}

function plan(args, name, out) {
  if (!args.includes("--result-format=json")) fail("Expected a JSON plan request")
  if (load().comparisons[name]) fail("Choose a new comparison name")
  const source = values(args, "--source")[0]
  if (source === "/not-a-repository") fail("Not a git repository")
  const tries = Number(values(args, "--tries")[0])
  const provider = values(args, "--provider")[0]
  const overrides = Object.fromEntries(values(args, "--candidate-provider").map((entry) => entry.split("=")))
  const candidates = values(args, "--agent").flatMap((entry) => {
    const agent = entry.split("=")[0]
    return Array.from({ length: tries }, (_, index) => {
      const id = tries === 1 ? agent : `${agent}-${index + 1}`
      return { id, agent, try: index + 1, workspace: `cmp-${name}-${id}`, provider: overrides[id] ?? provider }
    })
  })
  return out(JSON.stringify({ name, source: path.resolve(source), tries, hasTests: values(args, "--test-cmd").length > 0, parallel: 3, candidates }))
}

function run(args, name) {
  const state = load()
  if (state.comparisons[name]) {
    state.comparisons[name].pid = process.pid
    state.comparisons[name].cancel = false
    state.comparisons[name].candidates = state.comparisons[name].candidates.map((candidate) => ({ ...candidate, state: "running" }))
    state.release = false
    save(state)
    return waitForFinish(name)
  }
  const provider = values(args, "--provider")[0]
  if (process.env.MOCK_NO_DEFAULT_PROVIDER && !provider)
    fail("prepare workspace client: no default provider found")
  const agents = values(args, "--agent").map((entry) => entry.split("=")[0])
  const tries = Number(values(args, "--tries")[0] ?? 1)
  const candidateProviders = Object.fromEntries(values(args, "--candidate-provider").map((entry) => entry.split("=")))
  state.comparisons[name] = {
    name,
    created: new Date().toISOString(),
    pid: process.pid,
    options: {
      task: values(args, "--task")[0] ?? "",
      provider,
      source: values(args, "--source")[0] ?? "",
      agents: agents.map((agent) => ({ name: agent, command: "" })),
      tries,
    },
    candidates: agents.flatMap((agent) => Array.from({ length: tries }, (_, index) => {
      const id = tries === 1 ? agent : `${agent}-${index + 1}`
      return { id, agent, try: index + 1, provider: candidateProviders[id], state: "running", step: "running agent" }
    })),
  }
  state.release = false
  save(state)
  waitForFinish(name)
}

function waitForFinish(name) {
  const started = Date.now()
  const timer = setInterval(() => {
    const current = load()
    const comparison = current.comparisons[name]
    const cancelled = comparison?.cancel
    if (comparison && !cancelled && !current.release) {
      if (Date.now() - started < LIMIT_MS) return
    }
    clearInterval(timer)
    finish(name, cancelled ? "cancelled" : "changed")
  }, POLL_MS)
}

module.exports = function compare(args, out) {
  const [verb, name, candidate] = positionals(args.filter((arg) => arg !== "--dry-run"))
  if (verb === "run" && args.includes("--dry-run")) return plan(args, name, out)
  const state = load()
  if (verb === "run") return run(args, name)
  if (verb === "status") {
    if (!name) return out(JSON.stringify(Object.values(state.comparisons)))
    if (!state.comparisons[name]) fail(`comparison ${name} not found`)
    return out(JSON.stringify(state.comparisons[name]))
  }
  const comparison = state.comparisons[name]
  if (!comparison) fail(`comparison ${name} not found`)
  const guard = args.find((arg) => arg.startsWith("--require-tree="))
  if ((verb === "diff" || verb === "keep") && guard && comparison.candidates.find((entry) => entry.id === candidate)?.tree !== guard.slice("--require-tree=".length)) fail("candidate changed; review again")
  if (verb === "keep" && !guard) fail("tree guard required")
  if (verb === "check") {
    const entry = comparison.candidates.find((item) => item.id === candidate)
    const provider = args.find((arg) => arg.startsWith("--provider="))?.slice(11)
    if (!entry?.tree || guard !== `--require-tree=${entry.tree}` || !provider || !args.some((arg) => arg.startsWith("--test-cmd="))) fail("invalid check")
    return out(JSON.stringify({ comparison: name, candidate, tree: entry.tree, provider, passed: true }))
  }
  if (verb === "matrix") {
    const entry = comparison.candidates.find((item) => item.id === candidate)
    const providers = args.filter((arg) => arg.startsWith("--target-provider=")).map((arg) => arg.slice("--target-provider=".length))
    const command = args.find((arg) => arg.startsWith("--test-cmd="))?.slice("--test-cmd=".length)
    if (!entry?.tree || guard !== `--require-tree=${entry.tree}` || !command || providers.length < 1 || providers.length > 16) fail("invalid matrix request")
    state.matrix = { name, candidate, tree: entry.tree, providers, command }
    save(state)
    const targets = providers.map((provider) => {
      if (provider === "offline") return { provider, ran: false, passed: false, phase: "preparation", outcome: "not_run", reason: "preparation_failed", cleanup_failed: false }
      if (provider === "remote") return { provider, ran: true, passed: false, phase: "command", outcome: "failed", reason: "command_failed", cleanup_failed: true }
      return { provider, ran: true, passed: true, phase: "command", outcome: "passed", cleanup_failed: false }
    })
    const passed = targets.every((target) => target.passed)
    if (!passed) process.exitCode = 1
    return out(JSON.stringify({ comparison: name, candidate, tree: entry.tree, passed, targets }, null, 2))
  }
  if (verb === "diff")
    return out(
      'diff --git a/greet.py b/greet.py\n-    return "Hi"\n+    return "Hello"',
    )
  if (verb === "stop") comparison.cancel = true
  if (verb === "keep")
    comparison.candidates = comparison.candidates.map((entry) =>
      entry.id === candidate
        ? { ...entry, branch: `compare/${name}-${candidate}` }
        : entry,
    )
  if (verb === "delete") delete state.comparisons[name]
  save(state)
  out("")
}
