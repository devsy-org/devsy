import type { CatalogAgent } from "$shared/image-catalog-types.js"

export interface LaunchableAgent {
  id: string
  name: string
  command: string
  task?: string
  signIn: string
}

export function launchableAgents(agents: CatalogAgent[]): LaunchableAgent[] {
  return agents.flatMap(({ id, name, command, task, signIn }) =>
    command ? [{ id, name, command, task, signIn: signIn ?? "" }] : [],
  )
}

export function installedAgents(
  savedFeatures: string | undefined,
  agents: CatalogAgent[],
): LaunchableAgent[] {
  if (!savedFeatures) return []
  let saved: Record<string, Record<string, unknown> | undefined>
  try {
    saved = JSON.parse(savedFeatures) ?? {}
  } catch {
    return []
  }
  return launchableAgents(
    agents.filter((agent) =>
      Object.entries(agent.features).every(
        ([feature, options]) =>
          Object.entries(options).every(
            ([key, value]) => saved[feature]?.[key] === value,
          ) && Object.hasOwn(saved, feature),
      ),
    ),
  )
}
