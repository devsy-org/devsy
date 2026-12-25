import { randomBytes } from "node:crypto"
import { constants, createReadStream, createWriteStream } from "node:fs"
import {
  chmod,
  lstat,
  mkdir,
  open,
  readdir,
  readlink,
  rename,
  rm,
} from "node:fs/promises"
import { dirname, join } from "node:path"
import type { Readable } from "node:stream"
import { pipeline } from "node:stream/promises"

const block = 512
const maxMetadata = 1024 * 1024

export async function* pack(root: string, at = ""): AsyncGenerator<Buffer> {
  const entries = await readdir(join(root, at), { withFileTypes: true })
  entries.sort((a, b) => (a.name < b.name ? -1 : 1))
  for (const entry of entries) {
    const name = at ? `${at}/${entry.name}` : entry.name
    const path = join(root, name)
    const info = await lstat(path)
    const mode = info.mode & 0o777
    if (info.isDirectory()) {
      yield* header({ name: `${name}/`, mode, size: 0, type: "5" })
      yield* pack(root, name)
    } else if (info.isSymbolicLink()) {
      const link = await readlink(path)
      yield* header({ name, mode, size: 0, type: "2", link })
    } else if (info.isFile()) {
      yield* header({ name, mode, size: info.size, type: "0" })
      yield* contents(path, info.size)
    }
  }
  if (!at) yield Buffer.alloc(block * 2)
}

async function* contents(path: string, size: number): AsyncGenerator<Buffer> {
  let sent = 0
  if (size > 0) {
    for await (const chunk of createReadStream(path, { end: size - 1 })) {
      sent += (chunk as Buffer).length
      yield chunk as Buffer
    }
  }
  if (sent !== size) throw new Error(`${path} changed while it was copied`)
  yield Buffer.alloc(padding(size))
}

interface Entry {
  name: string
  mode: number
  size: number
  type: string
  link?: string
}

function* header(entry: Entry): Generator<Buffer> {
  const records = [
    ...(Buffer.byteLength(entry.name) > 100 ? [["path", entry.name]] : []),
    ...(Buffer.byteLength(entry.link ?? "") > 100
      ? [["linkpath", entry.link ?? ""]]
      : []),
    ...(entry.size >= 8 ** 11 ? [["size", String(entry.size)]] : []),
  ]
  if (records.length > 0) {
    const data = Buffer.from(
      records.map(([key, value]) => record(key, value)).join(""),
    )
    yield rawHeader({ name: "pax", mode: 0o600, size: data.length, type: "x" })
    yield data
    yield Buffer.alloc(padding(data.length))
  }
  const size = entry.size >= 8 ** 11 ? 0 : entry.size
  yield rawHeader({ ...entry, size })
}

function record(key: string, value: string): string {
  const body = ` ${key}=${value}\n`
  const bytes = Buffer.byteLength(body)
  let length = bytes + String(bytes).length
  length = bytes + String(length).length
  return `${length}${body}`
}

function rawHeader(entry: Entry): Buffer {
  const data = Buffer.alloc(block)
  const octal = (value: number, at: number, width: number) =>
    data.write(value.toString(8).padStart(width - 1, "0"), at)
  data.write(entry.name, 0, 100)
  octal(entry.mode, 100, 8)
  octal(0, 108, 8)
  octal(0, 116, 8)
  octal(entry.size, 124, 12)
  octal(Math.floor(Date.now() / 1000), 136, 12)
  data.fill(" ", 148, 156)
  data.write(entry.type, 156)
  data.write(entry.link ?? "", 157, 100)
  data.write("ustar\u000000", 257)
  const sum = data.reduce((total, byte) => total + byte, 0)
  data.write(`${sum.toString(8).padStart(6, "0")}\0 `, 148)
  return data
}

function padding(size: number): number {
  return (block - (size % block)) % block
}

class Reader {
  private readonly chunks: AsyncIterator<Buffer>
  private rest: Buffer = Buffer.alloc(0)

  constructor(source: Readable) {
    this.chunks = source.iterator({ destroyOnReturn: false })
  }

  async *take(size: number): AsyncGenerator<Buffer> {
    let remaining = size
    while (remaining > 0) {
      if (this.rest.length === 0 && !(await this.fill())) {
        throw new Error("the copy from the workspace ended early")
      }
      const chunk = this.rest.subarray(0, remaining)
      this.rest = this.rest.subarray(chunk.length)
      remaining -= chunk.length
      yield chunk
    }
  }

  async *drain(): AsyncGenerator<Buffer> {
    do {
      if (this.rest.length > 0) yield this.rest
      this.rest = Buffer.alloc(0)
    } while (await this.fill())
  }

  async read(size: number): Promise<Buffer> {
    const parts: Buffer[] = []
    for await (const part of this.take(size)) parts.push(part)
    return Buffer.concat(parts)
  }

  async skip(size: number): Promise<void> {
    for await (const _ of this.take(size));
  }

  private async fill(): Promise<boolean> {
    const next = await this.chunks.next()
    if (next.done) return false
    this.rest = next.value
    return true
  }
}

export interface Received {
  commit(): Promise<void>
  discard(): Promise<void>
}

const applied: Received = {
  commit: async () => {},
  discard: async () => {},
}

export async function receive(
  source: Readable,
  hostPath: string,
): Promise<Received> {
  const reader = new Reader(source)
  const kind = (await reader.read(1)).toString()
  if (kind === "d") {
    await unpack(reader, hostPath)
    for await (const _ of reader.drain());
    return applied
  }
  const temp = join(
    dirname(hostPath),
    `.devsy-copy-${randomBytes(8).toString("hex")}`,
  )
  const discard = () => rm(temp, { force: true })
  try {
    await pipeline(
      reader.drain(),
      createWriteStream(temp, { flags: "wx", mode: 0o600 }),
    )
    await chmod(temp, 0o644)
  } catch (error) {
    await discard()
    throw error
  }
  return { commit: () => rename(temp, hostPath), discard }
}

export async function unpackStream(
  source: Readable,
  dir: string,
): Promise<void> {
  await unpack(new Reader(source), dir)
}

async function unpack(reader: Reader, dir: string): Promise<void> {
  await mkdir(dir, { recursive: true, mode: 0o750 })
  let extended: Partial<Entry> = {}
  for (;;) {
    const data = await reader.read(block)
    if (data.every((byte) => byte === 0)) return
    const parsed = parseHeader(data)
    if (parsed.type === "x" || parsed.type === "L") {
      extended = await readExtended(reader, parsed)
      continue
    }
    const entry = { ...parsed, ...extended }
    extended = {}
    await extract(reader, dir, entry)
    await reader.skip(padding(entry.size))
  }
}

function text(data: Buffer, at: number, width: number): string {
  const field = data.subarray(at, at + width)
  const end = field.indexOf(0)
  return field.subarray(0, end < 0 ? width : end).toString()
}

function number(data: Buffer, at: number, width: number): number {
  if (data[at] & 0x80) {
    return data
      .subarray(at + 1, at + width)
      .reduce((total, byte) => total * 256 + byte, 0)
  }
  return Number.parseInt(text(data, at, width).trim() || "0", 8)
}

function parseHeader(data: Buffer): Entry {
  const prefix =
    text(data, 257, 8) === "ustar" ? text(data, 345, 155) : undefined
  const name = text(data, 0, 100)
  const size = number(data, 124, 12)
  if (!Number.isSafeInteger(size) || size < 0) {
    throw new Error("the copy from the workspace is damaged")
  }
  return {
    name: prefix ? `${prefix}/${name}` : name,
    mode: number(data, 100, 8) & 0o777,
    size,
    type: text(data, 156, 1) || "0",
  }
}

async function readExtended(
  reader: Reader,
  entry: Entry,
): Promise<Partial<Entry>> {
  if (entry.size > maxMetadata) {
    throw new Error("the copy from the workspace is damaged")
  }
  const data = await reader.read(entry.size)
  await reader.skip(padding(entry.size))
  if (entry.type === "L") return { name: text(data, 0, data.length) }
  const values: Partial<Entry> = {}
  let at = 0
  while (at < data.length) {
    const space = data.indexOf(" ", at)
    const length = Number(data.subarray(at, space).toString())
    if (space < 0 || !(length > 0)) break
    const pair = data.subarray(space + 1, at + length - 1).toString()
    const [key, ...value] = pair.split("=")
    if (key === "path") values.name = value.join("=")
    if (key === "size") values.size = Number(value.join("="))
    at += length
  }
  return values
}

export function localParts(name: string): string[] {
  const parts = name.split("/").filter((part) => part && part !== ".")
  const separator = process.platform === "win32" ? /\\|:/ : undefined
  if (
    name.startsWith("/") ||
    parts.some((part) => part === ".." || separator?.test(part))
  ) {
    throw new Error(`copy "${name}": path leaves the destination folder`)
  }
  return parts
}

function inGitFolder(parts: string[]): boolean {
  return parts.some((part) => {
    const trimmed = part.replace(/[ .]+$/, "").toLowerCase()
    return trimmed === ".git" || trimmed === "git~1"
  })
}

async function refuseLinks(dir: string, parts: string[]): Promise<void> {
  let path = dir
  for (const part of parts) {
    path = join(path, part)
    const info = await lstat(path).catch((error: NodeJS.ErrnoException) => {
      if (error.code === "ENOENT") return undefined
      throw error
    })
    if (!info) return
    if (info.isSymbolicLink()) {
      throw new Error(`copy to "${path}": it is a link on this computer`)
    }
  }
}

async function extract(
  reader: Reader,
  dir: string,
  entry: Entry,
): Promise<void> {
  const parts = localParts(entry.name)
  const wanted =
    (entry.type === "0" || entry.type === "5") &&
    parts.length > 0 &&
    !inGitFolder(parts)
  if (!wanted) return reader.skip(entry.size)
  await refuseLinks(dir, parts)
  const path = join(dir, ...parts)
  if (entry.type === "5") {
    await mkdir(path, { recursive: true, mode: entry.mode | 0o700 })
    return reader.skip(entry.size)
  }
  await mkdir(dirname(path), { recursive: true, mode: 0o750 })
  const flags =
    constants.O_WRONLY |
    constants.O_CREAT |
    constants.O_TRUNC |
    (constants.O_NOFOLLOW ?? 0)
  const file = await open(path, flags, entry.mode)
  try {
    for await (const chunk of reader.take(entry.size)) await file.write(chunk)
  } finally {
    await file.close()
  }
}
