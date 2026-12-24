export type ExpiryPromptKind = "expiring" | "expired" | "open-session"

export interface ExpiryPrompt {
  workspaceId: string
  expiresAt: string
  kind: ExpiryPromptKind
}

export type ExpiryChoice = "extend" | "delete" | "dismiss"
