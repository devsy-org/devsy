import type { CatalogAgent } from "$shared/image-catalog-types.js"

export interface LaunchableAgent {
  id: string
  name: string
  command: string
  signIn: string
}

const LAUNCH: Record<string, { command: string; signIn: string }> = {
  "claude-code": {
    command: "claude",
    signIn:
      "First time: open the link it prints, sign in, and paste the code back.",
  },
  "copilot-cli": {
    command: "copilot",
    signIn: "First time: type /login and follow the link.",
  },
  codex: {
    command: "codex",
    signIn:
      "First time: if browser sign-in does not finish, run codex login --device-auth.",
  },
  "gemini-cli": {
    command: "gemini",
    signIn: "First time: choose a sign-in option, or set GEMINI_API_KEY.",
  },
  grok: {
    command: "grok",
    signIn: "First time: run grok login --device-auth, or set XAI_API_KEY.",
  },
  opencode: {
    command: "opencode",
    signIn: "First time: run opencode auth login to pick a model provider.",
  },
}

export function launchableAgents(agents: CatalogAgent[]): LaunchableAgent[] {
  return agents
    .filter((agent) => Object.hasOwn(LAUNCH, agent.id))
    .map((agent) => ({ id: agent.id, name: agent.name, ...LAUNCH[agent.id] }))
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
