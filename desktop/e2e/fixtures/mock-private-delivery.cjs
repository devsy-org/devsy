const { execFileSync } = require("node:child_process")
const { writeFileSync } = require("node:fs")

const args = process.argv.slice(2)
const [command, action] = args
const separator = args.indexOf("--")
const flags = args.slice(2, separator)
const [repository, goalId] = args.slice(separator + 1)
const required = flags.find((flag) => flag.startsWith("--require-commit="))?.slice(17)

function git(...args) {
  return execFileSync("git", ["-C", repository, ...args])
}

if (command === "agent" && action === "verify") {
  const id = flags.find((flag) => flag.startsWith("--from-git=")).slice(11)
  const commit = git("rev-parse", `refs/devsy/goals/${id}/evidence`).toString().trim()
  process.stdout.write(`${JSON.stringify({ id, outcome: "delivered", matches: true, problems: [] })}\n`)
  process.exit(!required || required === commit ? 0 : 3)
}

if (command === "agent" && action === "bundle") {
  const evidenceRef = `refs/devsy/goals/${goalId}/evidence`
  const branch = `goal/${goalId}`
  const commit = git("rev-parse", evidenceRef).toString().trim()
  const path = flags.find((flag) => flag.startsWith("--output=")).slice(9)
  if (required !== commit) process.exit(1)
  try {
    const bundle = git("bundle", "create", "-", `refs/heads/${branch}`, evidenceRef)
    writeFileSync(path, bundle, { flag: "wx", mode: 0o600 })
  } catch {
    process.exit(1)
  }
  process.stdout.write(`${JSON.stringify({ id: goalId, commit, branch, evidenceRef, path })}\n`)
  process.exit(0)
}

require("./mock-devsy.cjs")
