"use strict"
const fs = require("node:fs")
const os = require("node:os")
const path = require("node:path")

const FILE = path.join(os.tmpdir(), "devsy-mock-agent.json")
const UNREACHABLE = path.join(os.tmpdir(), "devsy-mock-agent-unreachable.json")
const FAILED = path.join(os.tmpdir(), "devsy-mock-agent-failed")

function load() {
  try {
    return JSON.parse(fs.readFileSync(FILE, "utf8"))
  } catch {
    return []
  }
}

function save(tasks) {
  const temp = `${FILE}.${process.pid}`
  fs.writeFileSync(temp, JSON.stringify(tasks))
  fs.renameSync(temp, FILE)
}

function flag(args, name) {
  const found = args.find((arg) => arg.startsWith(`${name}=`))
  return found ? found.slice(name.length + 1) : ""
}

function update(workspace, name, change) {
  save(
    load().map((task) =>
      task.workspace === workspace && task.name === name
        ? { ...task, ...change(task) }
        : task,
    ),
  )
}

const finished = { status: "done", files: 1, added: 1, removed: 1 }
const diff = "diff --git a/greet.py b/greet.py\n--- a/greet.py\n+++ b/greet.py\n@@ -1 +1 @@\n-Hi\n+Hello\n"
const reviewId = (task) => `${task.name}:${task.turn}:${task.revision || 0}`

module.exports = (args, out) => {
  const [verb, workspace, ...rest] = args
  if (verb === "status") {
    if (fs.existsSync(FAILED)) {
      process.stderr.write("agent status unavailable\n")
      process.exitCode = 1
      return
    }
    let unreachable = []
    try {
      unreachable = JSON.parse(fs.readFileSync(UNREACHABLE, "utf8"))
    } catch {}
    const tasks = load().filter((task) => !unreachable.includes(task.workspace))
    out([...tasks, ...unreachable.map((workspace) => ({ workspace, unreachable: "offline" }))])
  } else if (verb === "start") {
    const agent = flag(args, "--agent")
    save([
      ...load(),
      {
        workspace,
        name: flag(args, "--name"),
        agent: agent.includes("=") ? "custom" : agent,
        task: flag(args, "--task"),
        status: "waiting",
        question: "Which greeting should it use?",
        questionId: `${flag(args, "--name")}-1`,
        options: ["Good morning", "Howdy"],
        turn: 1,
        started: new Date().toISOString(),
        files: 0,
        added: 0,
        removed: 0,
      },
    ])
  } else if (verb === "answer") {
    const [target, answer] = args.slice(args.indexOf("--") + 1)
    update(target, flag(args, "--name"), (task) => ({
      ...finished,
      question: "",
      questionId: "",
      options: [],
      lastOutput: `Used ${answer}`,
      turn: task.turn + 1,
    }))
  } else if (verb === "stop") {
    update(workspace, rest[0], () => ({
      status: "stopped",
      question: "",
      questionId: "",
      options: [],
    }))
  } else if (verb === "diff") {
    process.stdout.write(diff)
  } else if (verb === "review") {
    const task = load().find((entry) => entry.workspace === workspace && entry.name === rest[0])
    if (!task || task.oldHelper) { process.stderr.write("Review unsupported\n"); process.exitCode = 1; return }
    out({ state: task, ...(task.large ? {} : { id: reviewId(task) }), diff: task.large ? "x".repeat(200 * 1024 + 1) : diff })
  } else if (verb === "keep") {
    const task = load().find((entry) => entry.workspace === workspace && entry.name === rest[0])
    if (!task || flag(args, "--review-id") !== reviewId(task)) {
      process.stderr.write("Review changed; review again\n")
      process.exitCode = 1
      return
    }
    update(workspace, rest[0], () => ({ kept: true }))
  } else if (verb === "discard") {
    update(workspace, rest[0], () => ({ discarded: true }))
  }
}
