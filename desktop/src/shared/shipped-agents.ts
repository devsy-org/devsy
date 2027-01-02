import seed from "../../resources/image-catalog-seed.json"
import type { CatalogAgent } from "./image-catalog-types.js"

export const shippedAgents = seed.agents as unknown as CatalogAgent[]
