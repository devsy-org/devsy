import { readFileSync } from "node:fs"
import { type CatalogAgent, isImageCatalog } from "../src/lib/catalog-schema.js"

export function validateCatalog(data: unknown): string[] {
  if (!isImageCatalog(data)) return ["catalog does not match schema"]

  const errors: string[] = []
  const categoryIds = new Set(data.categories.map((c) => c.id))
  const seen = new Set<string>()

  for (const image of data.images) {
    if (seen.has(image.id)) errors.push(`duplicate image id: ${image.id}`)
    seen.add(image.id)
    for (const cat of image.categories) {
      if (!categoryIds.has(cat)) {
        errors.push(`image ${image.id} references unknown category: ${cat}`)
      }
    }
  }
  errors.push(...validateAgents(data.agents ?? []))
  return errors
}

const PLAIN_NAME = /^[a-z][a-z0-9-]*$/
const TAGGED_REF = /^[^/\s]+\.[^/\s]+\/\S+:[^/:\s]+$/
const FEATURE_TARBALL = /^https:\/\/\S+\/devcontainer-feature-[\w-]+\.tgz$/

function isPlainName(value: unknown): boolean {
  return typeof value === "string" && PLAIN_NAME.test(value)
}

function validateAgents(agents: CatalogAgent[]): string[] {
  const errors: string[] = []
  const seen = new Set<string>()
  const options = new Map<string, string>()

  for (const agent of agents) {
    if (seen.has(agent.id)) errors.push(`duplicate agent id: ${agent.id}`)
    seen.add(agent.id)
    if (!isPlainName(agent.command)) {
      errors.push(`agent ${agent.id} needs a plain command name`)
    }
    if (agent.task !== undefined && !isPlainName(agent.task)) {
      errors.push(`agent ${agent.id} has an invalid task name`)
    }
    if (typeof agent.signIn !== "string" || !agent.signIn) {
      errors.push(`agent ${agent.id} needs a signIn hint`)
    }
    for (const [ref, value] of Object.entries(agent.features)) {
      if (!TAGGED_REF.test(ref) && !FEATURE_TARBALL.test(ref)) {
        errors.push(`agent ${agent.id} has an untagged feature: ${ref}`)
      }
      const encoded = JSON.stringify(value)
      if (options.has(ref) && options.get(ref) !== encoded) {
        errors.push(`agent ${agent.id} sets different options for: ${ref}`)
      }
      options.set(ref, encoded)
    }
  }
  return errors
}

// CLI entry: `tsx scripts/validate-catalog.ts <path>`
const invokedDirectly =
  process.argv[1] && import.meta.url === `file://${process.argv[1]}`
if (invokedDirectly) {
  const path = process.argv[2]
  if (!path) {
    console.error("usage: validate-catalog <catalog.json>")
    process.exit(2)
  }
  let data: unknown
  try {
    data = JSON.parse(readFileSync(path, "utf8"))
  } catch (err) {
    console.error(`failed to read/parse ${path}:`, err)
    process.exit(1)
  }
  const errors = validateCatalog(data)
  if (errors.length > 0) {
    console.error("catalog validation failed:")
    for (const e of errors) console.error(`  - ${e}`)
    process.exit(1)
  }
  console.log("catalog OK")
}
