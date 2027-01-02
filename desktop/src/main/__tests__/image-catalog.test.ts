import { mkdtemp, readFile, rm, writeFile } from "node:fs/promises"
import { tmpdir } from "node:os"
import { join } from "node:path"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import {
  __setFetchForTest,
  DEFAULT_IMAGE_CATALOG_URL,
  loadCatalog,
  resolveCatalogUrl,
} from "../image-catalog.js"

const SEED = {
  version: 1,
  categories: [{ id: "languages", label: "Languages" }],
  images: [
    { id: "seed-img", ref: "seed:1", name: "Seed", categories: ["languages"] },
  ],
}
const REMOTE = {
  version: 1,
  categories: [{ id: "languages", label: "Languages" }],
  images: [
    {
      id: "remote-img",
      ref: "remote:1",
      name: "Remote",
      categories: ["languages"],
    },
  ],
}

let dir: string
let cachePath: string
let seedPath: string

beforeEach(async () => {
  dir = await mkdtemp(join(tmpdir(), "catalog-"))
  cachePath = join(dir, "image-catalog.json")
  seedPath = join(dir, "seed.json")
  await writeFile(seedPath, JSON.stringify(SEED))
})

afterEach(async () => {
  __setFetchForTest(undefined)
  await rm(dir, { recursive: true, force: true })
})

describe("loadCatalog", () => {
  it("fetches remote and writes cache when remote succeeds", async () => {
    __setFetchForTest(async () => new Response(JSON.stringify(REMOTE)))
    const result = await loadCatalog({
      url: "https://example/catalog.json",
      cachePath,
      seedPath,
      ttlMs: 1000,
      force: true,
    })
    expect(result.catalog.images[0].id).toBe("remote-img")
    expect(result.origin).toBe("remote")
    const cached = JSON.parse(await readFile(cachePath, "utf8"))
    expect(cached.catalog.images[0].id).toBe("remote-img")
    expect(typeof cached.fetchedAt).toBe("number")
  })

  it("falls back to on-disk cache when remote fails", async () => {
    await writeFile(
      cachePath,
      JSON.stringify({ fetchedAt: Date.now(), catalog: REMOTE }),
    )
    __setFetchForTest(async () => {
      throw new Error("network down")
    })
    const result = await loadCatalog({
      url: "https://example/catalog.json",
      cachePath,
      seedPath,
      ttlMs: 1000,
      force: true,
    })
    expect(result.catalog.images[0].id).toBe("remote-img")
    expect(result.origin).toBe("cache")
  })

  it("falls back to seed when remote fails and no cache exists", async () => {
    __setFetchForTest(async () => {
      throw new Error("network down")
    })
    const result = await loadCatalog({
      url: "https://example/catalog.json",
      cachePath,
      seedPath,
      ttlMs: 1000,
      force: true,
    })
    expect(result.catalog.images[0].id).toBe("seed-img")
    expect(result.origin).toBe("seed")
  })

  it("returns fresh cache without fetching when within TTL and not forced", async () => {
    await writeFile(
      cachePath,
      JSON.stringify({ fetchedAt: Date.now(), catalog: REMOTE }),
    )
    const fetchSpy = vi.fn()
    __setFetchForTest(fetchSpy as unknown as typeof fetch)
    const result = await loadCatalog({
      url: "https://example/catalog.json",
      cachePath,
      seedPath,
      ttlMs: 60_000,
      force: false,
    })
    expect(fetchSpy).not.toHaveBeenCalled()
    expect(result.catalog.images[0].id).toBe("remote-img")
    expect(result.origin).toBe("cache")
  })

  it("refetches and overwrites when cache is stale even without force", async () => {
    await writeFile(
      cachePath,
      JSON.stringify({ fetchedAt: Date.now() - 10_000, catalog: SEED }),
    )
    __setFetchForTest(async () => new Response(JSON.stringify(REMOTE)))
    const result = await loadCatalog({
      url: "https://example/catalog.json",
      cachePath,
      seedPath,
      ttlMs: 1000,
      force: false,
    })
    expect(result.catalog.images[0].id).toBe("remote-img")
    expect(result.origin).toBe("remote")
    const cached = JSON.parse(await readFile(cachePath, "utf8"))
    expect(cached.catalog.images[0].id).toBe("remote-img")
  })

  it("ignores a corrupt cache file and falls back to seed", async () => {
    await writeFile(cachePath, "{ this is not valid json")
    __setFetchForTest(async () => {
      throw new Error("network down")
    })
    const result = await loadCatalog({
      url: "https://example/catalog.json",
      cachePath,
      seedPath,
      ttlMs: 1000,
      force: false,
    })
    expect(result.catalog.images[0].id).toBe("seed-img")
    expect(result.origin).toBe("seed")
  })

  it("rejects a structurally malformed remote payload and falls back to seed", async () => {
    // images present but entries miss required fields (no ref/categories).
    __setFetchForTest(
      async () =>
        new Response(
          JSON.stringify({ version: 1, categories: [], images: [{ id: "x" }] }),
        ),
    )
    const result = await loadCatalog({
      url: "https://example/catalog.json",
      cachePath,
      seedPath,
      ttlMs: 1000,
      force: true,
    })
    expect(result.catalog.images[0].id).toBe("seed-img")
    expect(result.origin).toBe("seed")
  })

  it("passes an abort signal to the remote fetch", async () => {
    let receivedSignal: AbortSignal | undefined
    __setFetchForTest(async (_url, init) => {
      receivedSignal = (init as RequestInit | undefined)?.signal ?? undefined
      return new Response(JSON.stringify(REMOTE))
    })
    await loadCatalog({
      url: "https://example/catalog.json",
      cachePath,
      seedPath,
      ttlMs: 1000,
      force: true,
    })
    expect(receivedSignal).toBeInstanceOf(AbortSignal)
  })
})

describe("resolveCatalogUrl", () => {
  it("defaults to the images site", () => {
    expect(DEFAULT_IMAGE_CATALOG_URL).toBe(
      "https://images.devsy.sh/catalog.json",
    )
    expect(resolveCatalogUrl({})).toBe(DEFAULT_IMAGE_CATALOG_URL)
  })

  it("lets DEVSY_IMAGE_CATALOG_URL override the default", () => {
    const url = "http://127.0.0.1:9/catalog.json"
    expect(resolveCatalogUrl({ DEVSY_IMAGE_CATALOG_URL: url })).toBe(url)
  })

  it("keeps only well-formed agents", async () => {
    const agent = {
      id: "a",
      name: "A",
      publisher: "official",
      maintainer: "A",
      features: { "ghcr.io/x/a:1": {} },
    }
    const remote = {
      ...REMOTE,
      agents: [agent, { id: "broken" }, { ...agent, features: {} }, agent],
    }
    __setFetchForTest(async () => new Response(JSON.stringify(remote)))
    const result = await loadCatalog({
      url: "https://example/catalog.json",
      cachePath,
      seedPath,
      ttlMs: 1000,
      force: true,
    })
    expect(result.catalog.agents).toEqual([agent])
  })

  it("fills launch fields for older catalogs without reading the seed", async () => {
    const agent = {
      id: "claude-code",
      name: "Claude Code",
      publisher: "official",
      maintainer: "Anthropic",
      features: { "ghcr.io/x/a:1": {} },
    }
    __setFetchForTest(
      async () => new Response(JSON.stringify({ ...REMOTE, agents: [agent] })),
    )
    const result = await loadCatalog({
      url: "https://example/catalog.json",
      cachePath,
      seedPath: join(cachePath, "missing.json"),
      ttlMs: 1000,
      force: true,
    })
    expect(result.catalog.agents?.[0]).toMatchObject({
      command: "claude",
      task: "claude",
    })
  })
})
