#!/usr/bin/env node
import { appendFileSync, readFileSync } from "node:fs"

const dir = process.env.FAKE_DEVSY_DIR
if (!dir) throw new Error("FAKE_DEVSY_DIR is not set")
let calls = ""
try {
  calls = readFileSync(`${dir}/calls`, "utf8")
} catch {
  calls = ""
}
appendFileSync(`${dir}/calls`, `${JSON.stringify(process.argv.slice(2))}\n`)
const replies = JSON.parse(readFileSync(`${dir}/replies.json`, "utf8"))
const reply = replies[calls.split("\n").length - 1]
if (!reply) throw new Error("unexpected call")
process.stdout.write(reply.stdout ?? "")
process.stderr.write(reply.stderr ?? "")
process.exitCode = reply.exit ?? 0
