import assert from "node:assert/strict"
import { mkdir, mkdtemp, readFile, rm, writeFile } from "node:fs/promises"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { test } from "node:test"
import { Client, DevsyError, ErrorCode, ExitError } from "../src/index.ts"

const binary = process.env.DEVSY_SDK_E2E_BINARY
const name = "sdk-ts-e2e"

function code(expected: string) {
  return (error: unknown) =>
    error instanceof DevsyError && error.code === expected
}

test("workspace lifecycle", { skip: !binary, timeout: 900_000 }, async (t) => {
  const client = new Client({ binary })
  const root = await mkdtemp(join(tmpdir(), "devsy-e2e-"))
  t.after(async () => {
    await client.delete(name, { force: true }).catch(() => {})
    await rm(root, { recursive: true, force: true })
  })
  const project = join(root, "project")
  await mkdir(project)
  await writeFile(
    join(project, ".devcontainer.json"),
    '{"image":"mcr.microsoft.com/devcontainers/base:ubuntu"}',
  )

  await assert.rejects(client.status(name), code(ErrorCode.WorkspaceNotFound))
  const workspace = await client.create({ name, source: project })
  await assert.rejects(
    client.create({ name, source: project }),
    code(ErrorCode.WorkspaceExists),
  )
  const untrusted = join(root, "untrusted")
  await mkdir(untrusted)
  await writeFile(
    join(untrusted, ".devcontainer.json"),
    '{"image":"mcr.microsoft.com/devcontainers/base:ubuntu","initializeCommand":"touch ran"}',
  )
  const other = `${name}-untrusted`
  t.after(() => client.delete(other, { force: true }).catch(() => {}))
  await assert.rejects(
    client.create({ name: other, source: untrusted }),
    code(ErrorCode.WorkspaceUntrusted),
  )
  await assert.rejects(readFile(join(untrusted, "ran")))
  await client.create({ name: other, source: untrusted, trustSource: true })
  await readFile(join(untrusted, "ran"))

  const who = await client.output(name, ["id", "-un"])
  assert.equal(who.toString().trim(), workspace.user)

  const stdout: Buffer[] = []
  const stderr: Buffer[] = []
  await assert.rejects(
    client.exec(name, ["sh", "-c", `cat; echo "$GREETING $PWD" >&2; exit 3`], {
      cwd: "/tmp",
      env: { GREETING: "it's me" },
      stdin: "a\0b",
      stdout: (chunk) => stdout.push(chunk),
      stderr: (chunk) => stderr.push(chunk),
    }),
    (error: unknown) => error instanceof ExitError && error.code === 3,
  )
  assert.equal(Buffer.concat(stdout).toString(), "a\0b")
  assert.equal(Buffer.concat(stderr).toString(), "it's me /tmp\n")

  const source = join(root, "source")
  await mkdir(join(source, "sub"), { recursive: true })
  await writeFile(join(source, "sub", "a b.txt"), "hello")
  const big = Buffer.alloc(5 * 1024 * 1024, "devsy")
  await writeFile(join(source, "big"), big)

  await client.copyTo(name, source, "/tmp/copied dir")
  const back = join(root, "back")
  await client.copyFrom(name, "/tmp/copied dir", back)
  assert.equal(await readFile(join(back, "sub", "a b.txt"), "utf8"), "hello")
  assert.ok(big.equals(await readFile(join(back, "big"))))

  await client.copyTo(name, join(source, "big"), "one")
  const single = join(root, "one")
  await client.copyFrom(name, "one", single)
  assert.ok(big.equals(await readFile(single)))
  await assert.rejects(client.copyFrom(name, "/does/not/exist", single))
  assert.ok(big.equals(await readFile(single)))

  const [listed] = await client.list()
  assert.equal(listed.name, name)
  await client.stop(name)
  await assert.rejects(
    client.exec(name, ["true"]),
    code(ErrorCode.WorkspaceNotRunning),
  )
  await client.start(name)
  assert.equal(await client.status(name), "Running")

  await assert.rejects(
    client.exec(name, ["sleep", "60"], { signal: AbortSignal.timeout(2000) }),
    { name: "TimeoutError" },
  )
  await client.delete(name)
})
