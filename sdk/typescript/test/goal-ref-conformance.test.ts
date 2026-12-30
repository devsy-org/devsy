import assert from "node:assert/strict"
import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { test } from "node:test"
import { fileURLToPath } from "node:url"
import {
  Client,
  DevsyError,
  ExitError,
  type GoalRefOptions,
  type GoalRefVerification,
} from "../src/index.ts"

interface RefCase {
  name: string
  input: GoalRefOptions & { repository: string; goalId: string }
  args: string[] | null
  reply?: { stdout?: string; stderr?: string; exit?: number }
  result?: GoalRefVerification
  error?: {
    invalid?: boolean
    code?: string
    exitCode?: number
    message?: string
  }
}

const binary = fileURLToPath(new URL("fake-devsy.ts", import.meta.url))
const cases: RefCase[] = JSON.parse(
  await readFile(
    new URL("../../conformance/goal-ref-cases.json", import.meta.url),
    "utf8",
  ),
)
const flags = [
  "--result-format=json",
  "--no-status",
  "--log-format=json",
  "--log-level=error",
  "--no-host-credentials=true",
]

for (const item of cases) {
  test(item.name, async (t) => {
    const dir = await mkdtemp(join(tmpdir(), "devsy-goal-ref-"))
    t.after(() => rm(dir, { recursive: true, force: true }))
    await writeFile(
      join(dir, "replies.json"),
      JSON.stringify([item.reply ?? {}]),
    )
    const env = { ...process.env, FAKE_DEVSY_DIR: dir } as Record<
      string,
      string
    >
    const client = new Client({ binary, env })
    const { repository, goalId, ...options } = item.input
    const call = client.verifyGoalRef(repository, goalId, options)
    const expectedError = item.error
    if (expectedError) {
      await assert.rejects(call, (error: unknown) => {
        if (expectedError.invalid) {
          return (
            error instanceof Error &&
            !(error instanceof DevsyError || error instanceof ExitError)
          )
        }
        return (
          error instanceof DevsyError &&
          error.code === expectedError.code &&
          error.exitCode === expectedError.exitCode &&
          error.message.includes(expectedError.message ?? "")
        )
      })
    } else {
      assert.deepEqual(await call, item.result)
    }
    const calls = await readFile(join(dir, "calls"), "utf8").catch(() => "")
    assert.deepEqual(
      calls
        .trim()
        .split("\n")
        .filter(Boolean)
        .map((line) => JSON.parse(line)),
      item.args === null ? [] : [[...flags, ...item.args]],
    )
  })
}
