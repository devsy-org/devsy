import { readFile, writeFile } from "node:fs/promises"
import type {
  CatalogAgent,
  CatalogCategory,
  CatalogImage,
  CatalogOrigin,
  ImageCatalog,
  LoadCatalogResult,
} from "../shared/image-catalog-types.js"
import { mainLog } from "./logging.js"

const FETCH_TIMEOUT_MS = 10_000

export const DEFAULT_IMAGE_CATALOG_URL = "https://images.devsy.sh/catalog.json"

export function resolveCatalogUrl(
  env: Record<string, string | undefined> = process.env,
): string {
  return env.DEVSY_IMAGE_CATALOG_URL ?? DEFAULT_IMAGE_CATALOG_URL
}

export interface CatalogCacheFile {
  fetchedAt: number
  catalog: ImageCatalog
}

export interface LoadCatalogOptions {
  url: string
  cachePath: string
  seedPath: string
  ttlMs: number
  force: boolean
}

export type { CatalogOrigin, LoadCatalogResult }

let fetchImpl: typeof fetch | undefined
export function __setFetchForTest(fn: typeof fetch | undefined): void {
  fetchImpl = fn
}
function getFetch(): typeof fetch {
  return fetchImpl ?? globalThis.fetch
}

function isCatalogCategory(value: unknown): value is CatalogCategory {
  if (!value || typeof value !== "object") return false
  const v = value as Partial<CatalogCategory>
  return typeof v.id === "string" && typeof v.label === "string"
}

function isCatalogImage(value: unknown): value is CatalogImage {
  if (!value || typeof value !== "object") return false
  const v = value as Partial<CatalogImage>
  return (
    typeof v.id === "string" &&
    typeof v.ref === "string" &&
    typeof v.name === "string" &&
    Array.isArray(v.categories) &&
    v.categories.every((c) => typeof c === "string")
  )
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === "object" && !Array.isArray(value)
}

const PLAIN_NAME = /^[a-z][a-z0-9-]*$/

function isOptionalName(value: unknown): boolean {
  return (
    value === undefined || (typeof value === "string" && PLAIN_NAME.test(value))
  )
}

function isCatalogAgent(value: unknown): value is CatalogAgent {
  if (!isPlainObject(value)) return false
  const v = value as Partial<CatalogAgent>
  return (
    typeof v.id === "string" &&
    typeof v.name === "string" &&
    typeof v.maintainer === "string" &&
    (v.publisher === "official" || v.publisher === "community") &&
    isOptionalName(v.command) &&
    isOptionalName(v.task) &&
    (v.signIn === undefined || typeof v.signIn === "string") &&
    (v.description === undefined || typeof v.description === "string") &&
    isPlainObject(v.features) &&
    Object.keys(v.features).length > 0 &&
    Object.values(v.features).every(isPlainObject)
  )
}

function withValidAgents(catalog: ImageCatalog): ImageCatalog {
  const agents: unknown = catalog.agents
  const valid = Array.isArray(agents) ? agents.filter(isCatalogAgent) : []
  return {
    ...catalog,
    agents: [...new Map(valid.map((agent) => [agent.id, agent])).values()],
  }
}

function isImageCatalog(value: unknown): value is ImageCatalog {
  if (!value || typeof value !== "object") return false
  const v = value as Partial<ImageCatalog>
  return (
    Array.isArray(v.categories) &&
    v.categories.every(isCatalogCategory) &&
    Array.isArray(v.images) &&
    v.images.every(isCatalogImage)
  )
}

async function readCache(cachePath: string): Promise<CatalogCacheFile | null> {
  let raw: string
  try {
    raw = await readFile(cachePath, "utf8")
  } catch (err) {
    if ((err as NodeJS.ErrnoException).code !== "ENOENT") {
      mainLog.warn("[image-catalog] failed to read cache:", err)
    }
    return null
  }
  try {
    const parsed = JSON.parse(raw) as CatalogCacheFile
    return typeof parsed?.fetchedAt === "number" &&
      isImageCatalog(parsed.catalog)
      ? parsed
      : null
  } catch (err) {
    mainLog.warn("[image-catalog] corrupt cache file, ignoring:", err)
    return null
  }
}

async function readSeed(seedPath: string): Promise<ImageCatalog> {
  try {
    const raw = await readFile(seedPath, "utf8")
    const seed = JSON.parse(raw) as ImageCatalog
    if (!isImageCatalog(seed)) throw new Error("seed malformed")
    return seed
  } catch (err) {
    mainLog.error(
      "[image-catalog] bundled seed unreadable/corrupt (packaging bug):",
      err,
    )
    throw err
  }
}

export async function loadCatalog(
  opts: LoadCatalogOptions,
): Promise<LoadCatalogResult> {
  const result = await loadRawCatalog(opts)
  const catalog = withValidAgents(result.catalog)
  return { ...result, catalog: await withShippedLaunch(catalog, opts.seedPath) }
}

async function withShippedLaunch(
  catalog: ImageCatalog,
  seedPath: string,
): Promise<ImageCatalog> {
  if (catalog.agents?.every((agent) => agent.command)) return catalog
  const seed = withValidAgents(await readSeed(seedPath))
  const shipped = new Map(seed.agents?.map((agent) => [agent.id, agent]))
  return {
    ...catalog,
    agents: catalog.agents?.map((agent) => {
      if (agent.command) return agent
      const known = shipped.get(agent.id)
      const { command, task, signIn } = known ?? {}
      return { ...agent, command, task, signIn }
    }),
  }
}

async function loadRawCatalog(
  opts: LoadCatalogOptions,
): Promise<LoadCatalogResult> {
  const cache = await readCache(opts.cachePath)
  const fresh = cache && Date.now() - cache.fetchedAt < opts.ttlMs
  if (cache && fresh && !opts.force) {
    return { catalog: cache.catalog, origin: "cache" }
  }

  try {
    const controller = new AbortController()
    const timeout = setTimeout(() => controller.abort(), FETCH_TIMEOUT_MS)
    let res: Response
    try {
      res = await getFetch()(opts.url, { signal: controller.signal })
    } finally {
      clearTimeout(timeout)
    }
    if (!res.ok) throw new Error(`HTTP ${res.status}`)
    const catalog = (await res.json()) as ImageCatalog
    if (!isImageCatalog(catalog)) throw new Error("malformed catalog")
    try {
      const toWrite: CatalogCacheFile = { fetchedAt: Date.now(), catalog }
      await writeFile(opts.cachePath, JSON.stringify(toWrite))
    } catch (err) {
      mainLog.warn(
        "[image-catalog] failed to write cache (continuing with remote):",
        err,
      )
    }
    return { catalog, origin: "remote" }
  } catch (err) {
    mainLog.warn("[image-catalog] remote fetch failed, using fallback:", err)
    if (cache) return { catalog: cache.catalog, origin: "cache" }
    return { catalog: await readSeed(opts.seedPath), origin: "seed" }
  }
}
