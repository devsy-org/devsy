import type { CatalogAgent } from "./catalog-schema"

export function agentCommand(agent: CatalogAgent): string {
  const features = JSON.stringify(agent.features).replaceAll("'", "'\\''")
  return `devsy workspace up . --features '${features}'`
}
