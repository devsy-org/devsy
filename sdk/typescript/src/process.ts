import { type ChildProcess, spawn } from "node:child_process"
import type { Readable } from "node:stream"
import { pipeline } from "node:stream/promises"
import { type Envelope, toError } from "./errors.ts"

const marker = Buffer.from('{"kind":"')
const maxHeld = 64 * 1024
const maxTail = 4 * 1024
const waitDelayMs = 10_000

export type Input = Readable | Uint8Array | string
export type Sink = (chunk: Buffer) => void

export class EnvelopeFilter {
  private held = Buffer.alloc(0)
  private recent = Buffer.alloc(0)
  private readonly out: Sink | undefined

  constructor(out?: Sink) {
    this.out = out
  }

  write(chunk: Buffer): void {
    this.held = Buffer.concat([this.held, chunk])
    let keep = heldFrom(this.held)
    if (this.held.length - keep > maxHeld) keep = this.held.length
    this.forward(this.held.subarray(0, keep))
    this.held = Buffer.from(this.held.subarray(keep))
  }

  finish(): Envelope | undefined {
    const envelope = parseEnvelope(this.held.toString().trim())
    if (envelope?.kind !== "error" && envelope?.kind !== "result") {
      this.forward(this.held)
    }
    this.held = Buffer.alloc(0)
    return envelope?.kind === "error" ? envelope : undefined
  }

  tail(): string {
    return this.recent.toString()
  }

  private forward(chunk: Buffer): void {
    if (chunk.length === 0) return
    this.recent = Buffer.concat([this.recent, chunk]).subarray(-maxTail)
    this.out?.(Buffer.from(chunk))
  }
}

function heldFrom(data: Buffer): number {
  const found = data.lastIndexOf(marker)
  if (found >= 0) return found
  for (let n = Math.min(marker.length - 1, data.length); n > 0; n--) {
    if (data.subarray(-n).equals(marker.subarray(0, n))) return data.length - n
  }
  return data.length
}

function parseEnvelope(line: string): Envelope | undefined {
  try {
    const value: unknown = JSON.parse(line)
    if (typeof value === "object" && value !== null && "kind" in value) {
      return value as Envelope
    }
  } catch {
    return undefined
  }
  return undefined
}

export function lastEnvelope(out: string, kind: string): Envelope | undefined {
  return out
    .split("\n")
    .reverse()
    .map(parseEnvelope)
    .find((envelope) => envelope?.kind === kind)
}

export interface Invocation {
  binary: string
  args: string[]
  env?: Record<string, string>
  signal?: AbortSignal
  stdin?: Input
  stderr?: Sink
  consume?: (stdout: Readable) => Promise<void>
  received?: (stdout: string) => void
}

export async function run(invocation: Invocation): Promise<string> {
  const { signal } = invocation
  signal?.throwIfAborted()
  const child = spawn(invocation.binary, invocation.args, {
    env: invocation.env ?? process.env,
    stdio: [invocation.stdin === undefined ? "ignore" : "pipe", "pipe", "pipe"],
  })
  const stop = () => child.kill()
  signal?.addEventListener("abort", stop, { once: true })
  const exited = waitFor(child)
  const filter = new EnvelopeFilter(invocation.stderr)
  child.stderr?.on("data", (chunk: Buffer) => filter.write(chunk))
  feed(child, invocation.stdin)
  const chunks: Buffer[] = []
  let consumed: Promise<unknown> = Promise.resolve()
  if (invocation.consume && child.stdout) {
    consumed = invocation.consume(child.stdout).catch((error: unknown) => {
      child.kill()
      return error
    })
  } else {
    child.stdout?.on("data", (chunk: Buffer) => chunks.push(chunk))
  }
  try {
    const exitCode = await exited
    const failure = await consumed
    const reported = filter.finish()
    signal?.throwIfAborted()
    if (failure !== undefined) throw failure
    const stdout = Buffer.concat(chunks).toString()
    invocation.received?.(stdout)
    if (exitCode === 0) return stdout
    throw toError(
      reported ?? lastEnvelope(stdout, "error"),
      exitCode,
      filter.tail(),
    )
  } finally {
    signal?.removeEventListener("abort", stop)
  }
}

function feed(child: ChildProcess, input: Input | undefined): void {
  const stdin = child.stdin
  if (!stdin || input === undefined) return
  stdin.on("error", () => {})
  if (typeof input === "string" || input instanceof Uint8Array) {
    stdin.end(input)
    return
  }
  pipeline(input, stdin).catch(() => {})
}

function waitFor(child: ChildProcess): Promise<number> {
  return new Promise((resolve, reject) => {
    let timer: NodeJS.Timeout | undefined
    child.on("error", reject)
    child.on("exit", () => {
      timer = setTimeout(() => {
        child.stdout?.destroy()
        child.stderr?.destroy()
      }, waitDelayMs)
    })
    child.on("close", (code) => {
      clearTimeout(timer)
      child.stdin?.destroy()
      resolve(code ?? -1)
    })
  })
}
