import assert from "node:assert/strict"
import { execFileSync } from "node:child_process"
import {
  mkdir,
  mkdtemp,
  readdir,
  readFile,
  rm,
  symlink,
  writeFile,
} from "node:fs/promises"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { Readable } from "node:stream"
import { type TestContext, test } from "node:test"
import { localParts, pack, unpackStream } from "../src/tar.ts"

const long = `${"d".repeat(120)}/${"f".repeat(130)}`

async function temporary(t: TestContext): Promise<string> {
  const dir = await mkdtemp(join(tmpdir(), "devsy-tar-"))
  t.after(() => rm(dir, { recursive: true, force: true }))
  return dir
}

async function tree(t: TestContext, files: string[]): Promise<string> {
  const dir = await temporary(t)
  for (const file of files) {
    await mkdir(join(dir, file, ".."), { recursive: true })
    await writeFile(join(dir, file), file)
  }
  return dir
}

function systemTar(dir: string, format: string): Readable {
  const data = execFileSync(
    "tar",
    [`--format=${format}`, "-cf", "-", "-C", dir, "."],
    { maxBuffer: 1 << 26 },
  )
  return Readable.from([data])
}

for (const format of ["gnu", "posix", "ustar"]) {
  test(`reads ${format} archives from the workspace`, async (t) => {
    const names = ["a b.txt", "sub/é.txt", format === "ustar" ? "x/y" : long]
    const source = await tree(t, names)
    const out = await temporary(t)

    await unpackStream(systemTar(source, format), out)

    for (const name of names) {
      assert.equal(await readFile(join(out, name), "utf8"), name)
    }
  })
}

test("writes archives the system tar reads", async (t) => {
  const source = await tree(t, ["a b.txt", long])
  const out = await temporary(t)
  const chunks: Buffer[] = []
  for await (const chunk of pack(source)) chunks.push(chunk)

  execFileSync("tar", ["-xf", "-", "-C", out], {
    input: Buffer.concat(chunks),
  })

  assert.equal(await readFile(join(out, long), "utf8"), long)
  assert.equal(await readFile(join(out, "a b.txt"), "utf8"), "a b.txt")
})

test("skips git folders and links", async (t) => {
  const source = await tree(t, [".git/config", "a/.GIT/hooks/x", "kept"])
  await symlink("/etc", join(source, "link"))
  const out = await temporary(t)

  await unpackStream(systemTar(source, "gnu"), out)

  assert.deepEqual((await readdir(out)).sort(), ["a", "kept"])
  assert.deepEqual(await readdir(join(out, "a")), [])
})

test("does not write through a link on this computer", async (t) => {
  const source = await tree(t, ["sub/file"])
  const outside = await temporary(t)
  const out = await temporary(t)
  await symlink(outside, join(out, "sub"))

  await assert.rejects(unpackStream(systemTar(source, "gnu"), out), /link/)
  assert.deepEqual(await readdir(outside), [])
})

test("refuses names that leave the destination", () => {
  for (const name of ["../x", "a/../../x", "/etc/passwd"]) {
    assert.throws(() => localParts(name), /leaves the destination/)
  }
})
