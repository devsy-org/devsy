import { randomBytes } from "node:crypto"
import { constants } from "node:fs"
import { mkdtemp, open, rm, writeFile } from "node:fs/promises"
import { tmpdir } from "node:os"
import { basename, join } from "node:path"
import type { CLIError } from "../shared/cli-error.js"
import type {
  GatewayClientConfig,
  GatewayConnection,
  GatewayEndpointView,
  GatewayErrorCode,
  GatewayFailure,
  GatewayGrant,
  GatewayGrantState,
  GatewayKeyPick,
  GatewayList,
  GatewayReply,
  GatewayStatus,
  GatewayWorkerState,
  GatewayWorkerView,
  GatewayWorkspaceAccess,
  GatewayWorkspaceRef,
} from "../shared/gateway.js"
import { PUBLIC_KEY_LINE } from "../shared/gateway.js"

/** The slice of CliRunner this adapter needs. */
export interface GatewayCli {
  run<T>(
    args: string[],
    options?: { maxBuffer?: number; signal?: AbortSignal },
  ): Promise<T>
}

export interface GatewayServiceDeps {
  cli: GatewayCli
  /** Context passed to commands that are not about one workspace. */
  currentContext: () => string
  now?: () => number
  /** Parent for the private key-file directory. Defaults to the OS temp dir. */
  tmpRoot?: () => string
}

export interface GatewayService {
  status(): Promise<GatewayReply<GatewayStatus>>
  list(): Promise<GatewayReply<GatewayList>>
  configure(req: unknown): Promise<GatewayReply<GatewayEndpointView>>
  start(): Promise<GatewayReply<GatewayWorkerView>>
  stop(): Promise<GatewayReply<null>>
  grant(req: unknown): Promise<GatewayReply<GatewayGrant>>
  setWorkspaceAccess(
    req: unknown,
  ): Promise<GatewayReply<GatewayWorkspaceAccess>>
  revoke(req: unknown): Promise<GatewayReply<null>>
  config(req: unknown): Promise<GatewayReply<GatewayClientConfig>>
  sessions(): Promise<GatewayReply<GatewayConnection[]>>
  disconnect(req: unknown): Promise<GatewayReply<null>>
  /** Remembers a path chosen in the main-process dialog and returns a token. */
  registerPick(path: string): GatewayKeyPick
}

export const MAX_PUBLIC_KEY_BYTES = 8 * 1024
const MAX_OUTPUT_BYTES = 1024 * 1024
const PICK_TTL_MS = 5 * 60_000
const MAX_PICKS = 8

// The CLI has its own 30s budget for most commands. These bound the child so a
// hung process cannot hold the UI forever.
const READ_TIMEOUT_MS = 35_000
const WRITE_TIMEOUT_MS = 45_000
const START_TIMEOUT_MS = 60_000
// Granting verifies the account and may start a stopped workspace.
const GRANT_TIMEOUT_MS = 10 * 60_000

const MAX_ID = 256
const MAX_CONTEXT = 128
const MAX_USER = 64
const MAX_LISTEN = 64
const MAX_HOST = 253
const MAX_LABEL = 128
const MAX_MESSAGE = 1000

const WORKER_STATES: ReadonlySet<string> = new Set<GatewayWorkerState>([
  "starting",
  "listening",
  "bind-failed",
  "stopped",
  "unreachable",
])
const GRANT_STATES: ReadonlySet<string> = new Set<GatewayGrantState>([
  "active",
  "revoked",
  "disabled",
  "workspace-disabled",
  "gateway-disabled",
])

/** Carries a reply code out of the validation and parsing helpers. */
class Failure extends Error {
  constructor(
    readonly code: GatewayErrorCode,
    message: string,
  ) {
    super(message)
  }
}

const invalid = (message: string) => new Failure("invalid-request", message)
const badOutput = (what: string) =>
  new Failure("cli-failed", `The gateway returned unexpected output (${what}).`)

export function gatewayFailure(
  code: GatewayErrorCode,
  message: string,
  grantSpecific = false,
): GatewayFailure {
  return grantSpecific
    ? { ok: false, code, message, grantSpecific: true }
    : { ok: false, code, message }
}

function hasControl(value: string): boolean {
  for (let i = 0; i < value.length; i++) {
    const code = value.charCodeAt(i)
    if (code < 0x20 || (code >= 0x7f && code <= 0x9f)) return true
    if (code === 0x2028 || code === 0x2029) return true
  }
  return false
}

function requestObject(value: unknown): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value))
    throw invalid("The request is malformed.")
  return value as Record<string, unknown>
}

interface TextRules {
  max: number
  /** Labels may hold spaces. Identifiers, hosts and addresses may not. */
  spaces?: boolean
}

/** Bounded text that can never be read as a CLI flag. */
function text(value: unknown, field: string, rules: TextRules): string {
  if (typeof value !== "string") throw invalid(`${field} is required.`)
  const out = rules.spaces ? value.trim() : value
  if (out.length === 0) throw invalid(`${field} is required.`)
  if (out.length > rules.max) throw invalid(`${field} is too long.`)
  if (hasControl(out)) throw invalid(`${field} has invalid characters.`)
  if (!rules.spaces && /\s/u.test(out))
    throw invalid(`${field} has invalid characters.`)
  if (out.startsWith("-")) throw invalid(`${field} must not start with "-".`)
  return out
}

function optionalText(
  value: unknown,
  field: string,
  rules: TextRules,
): string | undefined {
  if (value === undefined || value === null || value === "") return undefined
  return text(value, field, rules)
}

const ID: TextRules = { max: MAX_ID }

function workspaceRef(req: Record<string, unknown>): GatewayWorkspaceRef {
  return {
    workspaceId: text(req.workspaceId, "workspaceId", ID),
    context: text(req.context, "context", { max: MAX_CONTEXT }),
    expectedUid: text(req.expectedUid, "expectedUid", ID),
  }
}

/**
 * Accepts one public key line. Messages never echo the input, so a pasted
 * private key does not end up in a reply or a log.
 */
export function validatePublicKeyText(input: unknown): string {
  if (typeof input !== "string") throw invalid("A public key is required.")
  if (Buffer.byteLength(input, "utf8") > MAX_PUBLIC_KEY_BYTES)
    throw invalid("The public key is too large.")
  if (input.includes("PRIVATE KEY"))
    throw invalid("That is a private key. Provide the public key (.pub) only.")
  const line = input.trim()
  if (line.length === 0) throw invalid("A public key is required.")
  if (/[\r\n]/u.test(line))
    throw invalid("Provide exactly one public key on a single line.")
  if (hasControl(line)) throw invalid("The public key has invalid characters.")
  if (!PUBLIC_KEY_LINE.test(line))
    throw invalid("That does not look like an SSH public key.")
  return line
}

async function readKeyFile(path: string): Promise<string> {
  let data: Buffer
  try {
    // O_NONBLOCK so a FIFO with no writer fails the isFile check instead of
    // blocking the open. It does not change reads of a regular file.
    const handle = await open(
      path,
      constants.O_RDONLY | (constants.O_NONBLOCK ?? 0),
    )
    try {
      if (!(await handle.stat()).isFile()) throw new Error("not a file")
      const buf = Buffer.alloc(MAX_PUBLIC_KEY_BYTES + 1)
      const { bytesRead } = await handle.read(buf, 0, buf.length, 0)
      data = buf.subarray(0, bytesRead)
    } finally {
      await handle.close()
    }
  } catch {
    throw invalid("The chosen key file could not be read.")
  }
  return validatePublicKeyText(data.toString("utf8"))
}

function record(value: unknown, what: string): Record<string, unknown> {
  if (!value || typeof value !== "object" || Array.isArray(value))
    throw badOutput(what)
  return value as Record<string, unknown>
}

function reqStr(o: Record<string, unknown>, key: string): string {
  const v = o[key]
  if (typeof v !== "string") throw badOutput(key)
  return v
}

function optStr(o: Record<string, unknown>, key: string): string | undefined {
  const v = o[key]
  if (v === undefined || v === null || v === "") return undefined
  if (typeof v !== "string") throw badOutput(key)
  return v
}

function reqNum(o: Record<string, unknown>, key: string): number {
  const v = o[key]
  if (typeof v !== "number" || !Number.isFinite(v)) throw badOutput(key)
  return v
}

function reqBool(o: Record<string, unknown>, key: string): boolean {
  const v = o[key]
  if (typeof v !== "boolean") throw badOutput(key)
  return v
}

function array(value: unknown, what: string): unknown[] {
  if (value === undefined || value === null) return []
  if (!Array.isArray(value)) throw badOutput(what)
  return value
}

function parseEndpoint(raw: unknown): GatewayEndpointView {
  const o = record(raw, "gateway")
  return {
    gatewayId: reqStr(o, "gatewayId"),
    enabled: reqBool(o, "enabled"),
    listenAddress: reqStr(o, "listenAddress"),
    advertisedHost: reqStr(o, "advertisedHost"),
    remoteReachable: reqBool(o, "remoteReachable"),
    generation: reqNum(o, "generation"),
  }
}

/** Unknown states map to "unreachable" so a new CLI value never shows as listening. */
function parseWorker(raw: unknown): GatewayWorkerView {
  const o = record(raw, "worker")
  const state = reqStr(o, "state")
  const known = WORKER_STATES.has(state)
  const view: GatewayWorkerView = {
    state: known ? (state as GatewayWorkerState) : "unreachable",
    appliedGeneration: reqNum(o, "appliedGeneration"),
  }
  const listenAddress = optStr(o, "listenAddress")
  if (listenAddress) view.listenAddress = listenAddress
  const startedAt = optStr(o, "startedAt")
  if (startedAt) view.startedAt = startedAt
  const error = optStr(o, "error")
  if (error) view.error = error
  else if (!known) view.error = "The gateway reported an unknown state."
  return view
}

/** A stopped worker with the saved choice off is "disabled", not a fault. */
export function parseStatus(raw: unknown): GatewayStatus {
  const o = record(raw, "status")
  const worker = parseWorker(o.worker)
  const gateway = o.gateway === undefined ? undefined : parseEndpoint(o.gateway)
  if (worker.state === "stopped" && gateway?.enabled !== true)
    worker.state = "disabled"
  const status: GatewayStatus = { configured: reqBool(o, "configured"), worker }
  if (gateway) status.gateway = gateway
  const fingerprint = optStr(o, "hostKeyFingerprint")
  if (fingerprint) status.hostKeyFingerprint = fingerprint
  return status
}

function parseGrant(raw: unknown): GatewayGrant {
  const o = record(raw, "grant")
  const state = reqStr(o, "state")
  return {
    id: reqStr(o, "id"),
    label: reqStr(o, "label"),
    context: reqStr(o, "context"),
    workspaceId: reqStr(o, "workspaceId"),
    workspaceUid: reqStr(o, "workspaceUid"),
    user: reqStr(o, "user"),
    uid: reqNum(o, "uid"),
    gid: reqNum(o, "gid"),
    fingerprint: reqStr(o, "fingerprint"),
    // Anything unrecognized is shown as not admitting connections.
    state: GRANT_STATES.has(state) ? (state as GatewayGrantState) : "disabled",
    createdAt: reqStr(o, "createdAt"),
  }
}

function parseAccess(raw: unknown): GatewayWorkspaceAccess {
  const o = record(raw, "workspace access")
  return {
    context: reqStr(o, "context"),
    workspaceUid: reqStr(o, "workspaceUid"),
    enabled: reqBool(o, "enabled"),
  }
}

function parseList(raw: unknown): GatewayList {
  const o = record(raw, "list")
  return {
    gateway: parseEndpoint(o.gateway),
    grants: array(o.grants, "grants").map(parseGrant),
    workspaces: array(o.workspaces, "workspaces").map(parseAccess),
  }
}

function parseConnection(raw: unknown): GatewayConnection {
  const o = record(raw, "connection")
  return {
    id: reqStr(o, "id"),
    grantId: reqStr(o, "grantId"),
    context: reqStr(o, "context"),
    workspaceUid: reqStr(o, "workspaceUid"),
    fingerprint: reqStr(o, "fingerprint"),
    remoteAddress: reqStr(o, "remoteAddress"),
    startedAt: reqStr(o, "startedAt"),
    phase: reqStr(o, "phase"),
  }
}

function parseClientConfig(raw: unknown): GatewayClientConfig {
  const o = record(raw, "config")
  const cfg: GatewayClientConfig = {
    grantId: reqStr(o, "grantId"),
    host: reqStr(o, "host"),
    port: reqStr(o, "port"),
    user: reqStr(o, "user"),
    hostKeyAlias: reqStr(o, "hostKeyAlias"),
    hostKeyLine: reqStr(o, "hostKeyLine"),
    hostKeyFingerprint: reqStr(o, "hostKeyFingerprint"),
    clientKeyFingerprint: reqStr(o, "clientKeyFingerprint"),
    sshConfig: reqStr(o, "sshConfig"),
    knownHostsLine: reqStr(o, "knownHostsLine"),
  }
  const note = optStr(o, "note")
  if (note) cfg.note = note
  return cfg
}

function flag(name: string, value: string): string {
  return `--${name}=${value}`
}

function failureMessage(err: unknown, hide: string[]): string {
  const cliError = (err as { cliError?: CLIError } | null)?.cliError
  let message =
    cliError?.message ?? (err instanceof Error ? err.message : String(err))
  if (/maxBuffer/u.test(message))
    message = "The gateway command produced too much output."
  for (const secret of hide)
    if (secret) message = message.replaceAll(secret, "the key file")
  let clean = ""
  for (const ch of message) clean += hasControl(ch) && ch !== "\n" ? " " : ch
  clean = clean.trim()
  if (clean.length > MAX_MESSAGE) clean = `${clean.slice(0, MAX_MESSAGE)}...`
  return clean || "The gateway command failed."
}

interface PickEntry {
  path: string
  expires: number
}

export function createGatewayService(deps: GatewayServiceDeps): GatewayService {
  const now = deps.now ?? Date.now
  const picks = new Map<string, PickEntry>()

  const prunePicks = () => {
    for (const [token, entry] of picks)
      if (entry.expires <= now()) picks.delete(token)
  }

  // A token outlives a failed grant so the user can fix the form and retry. It
  // is dropped when a grant succeeds, or when it expires.
  const lookupPick = (token: unknown): { token: string; path: string } => {
    const value = text(token, "pickToken", { max: 128 })
    prunePicks()
    const entry = picks.get(value)
    if (!entry) throw invalid("The chosen key file expired. Choose it again.")
    return { token: value, path: entry.path }
  }

  const contextForRead = (): string => {
    try {
      return text(deps.currentContext(), "context", { max: MAX_CONTEXT })
    } catch {
      return "default"
    }
  }

  async function exec<T>(
    args: string[],
    timeoutMs: number,
    hide: string[] = [],
  ): Promise<T> {
    const signal = AbortSignal.timeout(timeoutMs)
    try {
      return await deps.cli.run<T>(args, {
        maxBuffer: MAX_OUTPUT_BYTES,
        signal,
      })
    } catch (err) {
      if (signal.aborted)
        throw new Failure(
          "cli-failed",
          "The gateway command timed out. Check the current state before retrying.",
        )
      throw new Failure("cli-failed", failureMessage(err, hide))
    }
  }

  const gw = (sub: string[], context: string, extra: string[] = []) => [
    "gateway",
    ...sub,
    ...extra,
    flag("context", context),
    flag("result-format", "json"),
  ]

  async function reply<T>(
    grantSpecific: boolean,
    fn: () => Promise<T>,
  ): Promise<GatewayReply<T>> {
    try {
      return { ok: true, value: await fn() }
    } catch (err) {
      if (err instanceof Failure)
        return gatewayFailure(err.code, err.message, grantSpecific)
      return gatewayFailure(
        "cli-failed",
        "The gateway command failed unexpectedly.",
        grantSpecific,
      )
    }
  }

  /** The CLI resolves the workspace by ID. UID is the authorization key. */
  async function verifyWorkspace(ref: GatewayWorkspaceRef): Promise<void> {
    const raw = await exec<unknown>(
      [
        "workspace",
        "list",
        "--skip-platform",
        flag("context", ref.context),
        flag("result-format", "json"),
      ],
      READ_TIMEOUT_MS,
    )
    const found = array(raw, "workspaces").find(
      (item) =>
        item &&
        typeof item === "object" &&
        (item as { id?: unknown }).id === ref.workspaceId,
    ) as { uid?: unknown } | undefined
    if (!found)
      throw invalid("The workspace was not found. Reload and try again.")
    if (found.uid !== ref.expectedUid)
      throw invalid("The workspace changed. Reload and try again.")
  }

  async function keyLine(
    key: unknown,
  ): Promise<{ line: string; pickToken?: string }> {
    const k = requestObject(key)
    if (k.kind === "text") return { line: validatePublicKeyText(k.text) }
    if (k.kind === "file") {
      const pick = lookupPick(k.pickToken)
      return { line: await readKeyFile(pick.path), pickToken: pick.token }
    }
    throw invalid("Choose a public key source.")
  }

  async function withKeyFile<T>(
    line: string,
    use: (path: string, dir: string) => Promise<T>,
  ): Promise<T> {
    const dir = await mkdtemp(join(deps.tmpRoot?.() ?? tmpdir(), "devsy-gw-"))
    try {
      const path = join(dir, "client.pub")
      await writeFile(path, `${line}\n`, { mode: 0o600, flag: "wx" })
      return await use(path, dir)
    } finally {
      await rm(dir, { recursive: true, force: true }).catch(() => undefined)
    }
  }

  return {
    status: () =>
      reply(false, async () =>
        parseStatus(
          await exec(gw(["status"], contextForRead()), READ_TIMEOUT_MS),
        ),
      ),

    list: () =>
      reply(false, async () =>
        parseList(await exec(gw(["list"], contextForRead()), READ_TIMEOUT_MS)),
      ),

    configure: (req) =>
      reply(false, async () => {
        const r = requestObject(req)
        const listen = optionalText(r.listen, "listen", { max: MAX_LISTEN })
        const host = optionalText(r.advertiseHost, "advertiseHost", {
          max: MAX_HOST,
        })
        if (!listen && !host)
          throw invalid("Set a listen address or an advertised host.")
        const extra = [
          ...(listen ? [flag("listen", listen)] : []),
          ...(host ? [flag("advertise-host", host)] : []),
        ]
        return parseEndpoint(
          await exec(
            gw(["configure"], contextForRead(), extra),
            WRITE_TIMEOUT_MS,
          ),
        )
      }),

    start: () =>
      reply(false, async () =>
        parseWorker(
          await exec(gw(["start"], contextForRead()), START_TIMEOUT_MS),
        ),
      ),

    stop: () =>
      reply(false, async () => {
        const o = record(
          await exec(gw(["stop"], contextForRead()), WRITE_TIMEOUT_MS),
          "stop",
        )
        if (o.stopped !== true) throw badOutput("stopped")
        return null
      }),

    grant: (req) =>
      reply(true, async () => {
        const r = requestObject(req)
        const ref = workspaceRef(r)
        const label = text(r.label, "label", { max: MAX_LABEL, spaces: true })
        const user = optionalText(r.user, "user", { max: MAX_USER })
        const { line, pickToken } = await keyLine(r.key)
        await verifyWorkspace(ref)
        const granted = await withKeyFile(line, async (path, dir) =>
          parseGrant(
            await exec(
              gw(["grant", ref.workspaceId], ref.context, [
                flag("name", label),
                flag("public-key-file", path),
                ...(user ? [flag("user", user)] : []),
              ]),
              GRANT_TIMEOUT_MS,
              [path, dir],
            ),
          ),
        )
        if (pickToken) picks.delete(pickToken)
        return granted
      }),

    setWorkspaceAccess: (req) =>
      reply(false, async () => {
        const r = requestObject(req)
        const ref = workspaceRef(r)
        if (typeof r.enabled !== "boolean")
          throw invalid("enabled is required.")
        await verifyWorkspace(ref)
        return parseAccess(
          await exec(
            gw(
              [r.enabled ? "enable" : "disable", ref.workspaceId],
              ref.context,
            ),
            WRITE_TIMEOUT_MS,
          ),
        )
      }),

    revoke: (req) =>
      reply(true, async () => {
        const grantId = text(requestObject(req).grantId, "grantId", ID)
        await exec(gw(["revoke", grantId], contextForRead()), WRITE_TIMEOUT_MS)
        return null
      }),

    config: (req) =>
      reply(true, async () => {
        const grantId = text(requestObject(req).grantId, "grantId", ID)
        return parseClientConfig(
          await exec(
            gw(["config", grantId], contextForRead()),
            READ_TIMEOUT_MS,
          ),
        )
      }),

    sessions: () =>
      reply(false, async () =>
        array(
          await exec(gw(["sessions"], contextForRead()), READ_TIMEOUT_MS),
          "sessions",
        ).map(parseConnection),
      ),

    disconnect: (req) =>
      reply(false, async () => {
        const id = text(requestObject(req).connectionId, "connectionId", ID)
        await exec(gw(["disconnect", id], contextForRead()), WRITE_TIMEOUT_MS)
        return null
      }),

    registerPick(path) {
      prunePicks()
      while (picks.size >= MAX_PICKS) {
        const oldest = picks.keys().next().value
        if (oldest === undefined) break
        picks.delete(oldest)
      }
      const pickToken = randomBytes(16).toString("hex")
      picks.set(pickToken, { path, expires: now() + PICK_TTL_MS })
      let fileName = ""
      for (const ch of basename(path).slice(0, 255))
        fileName += hasControl(ch) ? "?" : ch
      return { pickToken, fileName }
    },
  }
}
