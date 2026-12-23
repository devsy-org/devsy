import type { CatalogAgent } from "./catalog-schema"

export function agentCommand(agent: CatalogAgent): string {
  return `devsy workspace up . --features '${JSON.stringify(agent.features)}'`
}
