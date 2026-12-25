import type { CliRunner } from "./cli.js"

const UNSUPPORTED_CODE = "provider_version_listing_unsupported"

export interface ProviderVersion {
  tag: string
  current?: boolean
  requires?: string
  compatible?: boolean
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
  blocked?: string
  blockedRequires?: string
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

function isNewer(
  versions: ProviderVersion[],
  candidate: string,
  current: string,
): boolean {
  if (candidate === "" || candidate === current) return false
  const installedAt = versions.findIndex((entry) => entry.tag === current)
  if (installedAt < 0) return true
  return versions.findIndex((entry) => entry.tag === candidate) < installedAt
}

function compareVersions(
  versions: ProviderVersion[],
  installed: string,
): UpdateInfo {
  const fits = (entry: ProviderVersion) => entry.compatible !== false
  const current = versions.find((entry) => entry.current)?.tag ?? installed
  const latest = versions.find(fits)?.tag ?? ""
  const info: UpdateInfo = {
    current,
    latest,
    updateAvailable: isNewer(versions, latest, current),
    unsupported: false,
  }
  const newest = versions[0]
  if (newest === undefined || newest.tag === current || fits(newest)) {
    return info
  }
  info.blocked = newest.tag
  if (newest.requires !== undefined) info.blockedRequires = newest.requires
  return info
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
      out[provider.name] = compareVersions(listed.versions, version)
    }),
  )
  return out
}
