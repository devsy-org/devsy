import type { CliRunner } from "./cli.js"

const UNSUPPORTED_CODE = "provider_version_listing_unsupported"

export interface ProviderVersion {
  tag: string
  current?: boolean
}

export interface ProviderVersions {
  versions: ProviderVersion[]
  unsupported: boolean
  error?: string
}

export type UpdateInfo = {
  current: string
  latest: string
  updateAvailable: boolean
  unsupported: boolean
  error?: string
}

export async function listProviderVersions(
  cli: CliRunner,
  name: string,
  noCache: boolean,
): Promise<ProviderVersions> {
  const args = ["provider", "versions", name]
  if (noCache) args.push("--no-cache")
  try {
    const versions = await cli.run<ProviderVersion[]>(args)
    return { versions: versions ?? [], unsupported: false }
  } catch (error) {
    const { cliError } = error as { cliError?: { code?: string } }
    if (cliError?.code === UNSUPPORTED_CODE) {
      return { versions: [], unsupported: true }
    }
    return {
      versions: [],
      unsupported: false,
      error: error instanceof Error ? error.message : String(error),
    }
  }
}

export async function checkProviderUpdates(
  cli: CliRunner,
  providers: Array<{ name: string; version?: unknown }>,
): Promise<Record<string, UpdateInfo>> {
  const out: Record<string, UpdateInfo> = {}
  await Promise.all(
    providers.map(async (provider) => {
      const version =
        typeof provider.version === "string" ? provider.version : ""
      const listed = await listProviderVersions(cli, provider.name, true)
      if (listed.unsupported || listed.error !== undefined) {
        out[provider.name] = {
          current: version,
          latest: "",
          updateAvailable: false,
          unsupported: listed.unsupported,
          ...(listed.error === undefined ? {} : { error: listed.error }),
        }
        return
      }
      const current =
        listed.versions.find((entry) => entry.current)?.tag ?? version
      const latest = listed.versions[0]?.tag ?? ""
      out[provider.name] = {
        current,
        latest,
        updateAvailable: latest !== "" && latest !== current,
        unsupported: false,
      }
    }),
  )
  return out
}
