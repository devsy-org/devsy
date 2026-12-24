import { PostHog } from "posthog-node"

export interface AnalyticsEvent {
  distinctId: string
  name: string
  properties: Record<string, unknown>
}

export interface AnalyticsBackend {
  send(event: AnalyticsEvent): void
  shutdown(): Promise<void>
}

export function createAnalyticsBackend(key: string): AnalyticsBackend {
  const client = new PostHog(key, {
    host: "https://us.i.posthog.com",
    flushAt: 20,
    flushInterval: 30_000,
    disableGeoip: false,
    isServer: false,
  })
  return {
    send({ distinctId, name, properties }) {
      client.capture({ distinctId, event: name, properties })
    },
    async shutdown() {
      await client.shutdown()
    },
  }
}
