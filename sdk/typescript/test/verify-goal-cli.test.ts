import assert from "node:assert/strict"
import { cp, mkdtemp, readFile, rm, writeFile } from "node:fs/promises"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { type TestContext, test } from "node:test"
import { fileURLToPath } from "node:url"
import { Client, DevsyError, type GoalVerification } from "../src/index.ts"

const binary = process.env.DEVSY_SDK_E2E_BINARY
const options = { skip: binary ? false : "DEVSY_SDK_E2E_BINARY is not set" }
const fixture = fileURLToPath(
  new URL("../../conformance/testdata/goal-evidence/", import.meta.url),
)
const evidenceID = "sdk-evidence-example"
const evidenceFile = "check output.txt"
const recordFile = "record.json"

async function copyEvidence(t: TestContext) {
  assert.ok(binary)
  const home = await mkdtemp(join(tmpdir(), "devsy-verify-"))
  t.after(() => rm(home, { force: true, recursive: true }))
  const dir = join(home, "goal evidence")
  await cp(fixture, dir, { recursive: true })
  const client = new Client({
    binary,
    home,
    env: { HOME: home, USERPROFILE: home, DEVSY_DISABLE_TELEMETRY: "true" },
  })
  return { client, dir }
}

test("real CLI verifies delivered evidence", options, async (t) => {
  const { client, dir } = await copyEvidence(t)
  assert.deepEqual(await client.verifyGoal(dir), {
    id: evidenceID,
    outcome: "delivered",
    matches: true,
    problems: [],
  })
})

test("real CLI verifies a matching rejected goal", options, async (t) => {
  const { client, dir } = await copyEvidence(t)
  const path = join(dir, recordFile)
  const record: Pick<GoalVerification, "id" | "outcome"> = JSON.parse(
    await readFile(path, "utf8"),
  )
  record.id = "sdk-rejected-example"
  record.outcome = "rejected"
  await writeFile(path, JSON.stringify(record))
  assert.deepEqual(await client.verifyGoal(dir), {
    id: "sdk-rejected-example",
    outcome: "rejected",
    matches: true,
    problems: [],
  })
})

for (const { name, prepare, problem } of [
  {
    name: "changed evidence",
    prepare: (path: string) => writeFile(path, "changed"),
    problem:
      "local check: evidence check output.txt was changed after the check",
  },
  {
    name: "missing evidence",
    prepare: (path: string) => rm(path),
    problem: "local check: evidence check output.txt is missing",
  },
]) {
  test(`real CLI returns a verdict for ${name}`, options, async (t) => {
    const { client, dir } = await copyEvidence(t)
    await prepare(join(dir, evidenceFile))
    assert.deepEqual(await client.verifyGoal(dir), {
      id: evidenceID,
      outcome: "delivered",
      matches: false,
      problems: [problem],
    })
  })
}

for (const { name, prepare, diagnostic } of [
  {
    name: "missing record",
    prepare: (path: string) => rm(path),
    diagnostic: /record\.json/,
  },
  {
    name: "malformed record",
    prepare: (path: string) => writeFile(path, "!"),
    diagnostic: /invalid character/,
  },
]) {
  test(`real CLI reports an error for a ${name}`, options, async (t) => {
    const { client, dir } = await copyEvidence(t)
    await prepare(join(dir, recordFile))
    await assert.rejects(client.verifyGoal(dir), (error: unknown) => {
      assert.ok(error instanceof DevsyError)
      assert.equal(error.exitCode, 1)
      assert.match(error.message, diagnostic)
      return true
    })
  })
}
