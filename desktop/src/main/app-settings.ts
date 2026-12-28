import { readFileSync, renameSync, writeFileSync } from "node:fs"
import type {
  AppSettings,
  LogLevel,
  TrayNotificationLevel,
} from "../shared/app-settings.js"

export type { AppSettings, LogLevel, TrayNotificationLevel }

export const DEFAULT_APP_SETTINGS: AppSettings = {
  runAtStartup: false,
  openToTrayOnStartup: false,
  trayNotifications: "failures",
  desktopLogLevel: "info",
  cliCaptureLogLevel: "info",
  appImageIntegrationPromptDismissed: false,
  sendUsageData: true,
  showWslWorkspaces: false,
  wslDistribution: "",
  wslDevsyPath: "",
}

const LEVELS: readonly TrayNotificationLevel[] = ["off", "failures", "all"]
const LOG_LEVELS: readonly LogLevel[] = [
  "error",
  "warn",
  "info",
  "debug",
  "trace",
]

const MAX_WSL_VALUE_LENGTH = 256

function isWslValue(value: unknown): value is string {
  return (
    typeof value === "string" &&
    value.length <= MAX_WSL_VALUE_LENGTH &&
    !value.startsWith("-") &&
    ![...value].some((char) => char < " ")
  )
}

export function normalizeAppSettings(raw: unknown): AppSettings {
  const input = (typeof raw === "object" && raw !== null ? raw : {}) as Record<
    string,
    unknown
  >
  const runAtStartup = input.runAtStartup === true
  const openToTrayOnStartup = runAtStartup && input.openToTrayOnStartup === true
  const trayNotifications = LEVELS.includes(
    input.trayNotifications as TrayNotificationLevel,
  )
    ? (input.trayNotifications as TrayNotificationLevel)
    : DEFAULT_APP_SETTINGS.trayNotifications
  const legacy = LOG_LEVELS.includes(input.logLevel as LogLevel)
    ? (input.logLevel as LogLevel)
    : undefined
  const desktopLogLevel = LOG_LEVELS.includes(input.desktopLogLevel as LogLevel)
    ? (input.desktopLogLevel as LogLevel)
    : (legacy ?? DEFAULT_APP_SETTINGS.desktopLogLevel)
  const cliCaptureLogLevel = LOG_LEVELS.includes(
    input.cliCaptureLogLevel as LogLevel,
  )
    ? (input.cliCaptureLogLevel as LogLevel)
    : (legacy ?? DEFAULT_APP_SETTINGS.cliCaptureLogLevel)
  return {
    runAtStartup,
    openToTrayOnStartup,
    trayNotifications,
    desktopLogLevel,
    cliCaptureLogLevel,
    appImageIntegrationPromptDismissed:
      input.appImageIntegrationPromptDismissed === true,
    sendUsageData: input.sendUsageData !== false,
    showWslWorkspaces: input.showWslWorkspaces === true,
    wslDistribution: isWslValue(input.wslDistribution)
      ? input.wslDistribution.trim()
      : "",
    wslDevsyPath: isWslValue(input.wslDevsyPath)
      ? input.wslDevsyPath.trim()
      : "",
  }
}

export function patchAppSettings(
  current: AppSettings,
  patch: Partial<AppSettings>,
): AppSettings {
  return normalizeAppSettings({ ...current, ...patch })
}

// Throws on a mistyped value so a renderer bug cannot silently persist a
// corrupt preference.
export function sanitizeAppSettingsPatch(raw: unknown): Partial<AppSettings> {
  if (!raw || typeof raw !== "object") return {}
  const input = raw as Record<string, unknown>
  const patch: Partial<AppSettings> = {}
  if ("runAtStartup" in input) {
    if (typeof input.runAtStartup !== "boolean")
      throw new Error("runAtStartup must be boolean")
    patch.runAtStartup = input.runAtStartup
  }
  if ("openToTrayOnStartup" in input) {
    if (typeof input.openToTrayOnStartup !== "boolean")
      throw new Error("openToTrayOnStartup must be boolean")
    patch.openToTrayOnStartup = input.openToTrayOnStartup
  }
  if ("appImageIntegrationPromptDismissed" in input) {
    if (typeof input.appImageIntegrationPromptDismissed !== "boolean")
      throw new Error("appImageIntegrationPromptDismissed must be boolean")
    patch.appImageIntegrationPromptDismissed =
      input.appImageIntegrationPromptDismissed
  }
  if ("sendUsageData" in input) {
    if (typeof input.sendUsageData !== "boolean")
      throw new Error("sendUsageData must be boolean")
    patch.sendUsageData = input.sendUsageData
  }
  if ("showWslWorkspaces" in input) {
    if (typeof input.showWslWorkspaces !== "boolean")
      throw new Error("showWslWorkspaces must be boolean")
    patch.showWslWorkspaces = input.showWslWorkspaces
  }
  for (const key of ["wslDistribution", "wslDevsyPath"] as const) {
    if (key in input) {
      const value = input[key]
      if (!isWslValue(value)) throw new Error(`${key} is not a valid value`)
      patch[key] = value
    }
  }
  if ("trayNotifications" in input) {
    if (!LEVELS.includes(input.trayNotifications as TrayNotificationLevel))
      throw new Error("trayNotifications must be off, failures, or all")
    patch.trayNotifications = input.trayNotifications as TrayNotificationLevel
  }
  for (const key of [
    "desktopLogLevel",
    "cliCaptureLogLevel",
    "logLevel",
  ] as const) {
    if (key in input) {
      if (!LOG_LEVELS.includes(input[key] as LogLevel))
        throw new Error(`${key} must be error, warn, info, debug, or trace`)
      if (key === "logLevel") {
        patch.desktopLogLevel = input[key] as LogLevel
        patch.cliCaptureLogLevel = input[key] as LogLevel
      } else patch[key] = input[key] as LogLevel
    }
  }
  return patch
}

export class AppSettingsStore {
  private settings: AppSettings
  private listeners = new Set<() => void>()

  constructor(private readonly filePath: string) {
    this.settings = DEFAULT_APP_SETTINGS
  }

  load(): AppSettings {
    let raw: unknown = {}
    try {
      raw = JSON.parse(readFileSync(this.filePath, "utf-8"))
    } catch {
      raw = {}
    }
    this.settings = normalizeAppSettings(raw)
    return this.settings
  }

  get(): AppSettings {
    return this.settings
  }

  save(next: AppSettings): void {
    const normalized = normalizeAppSettings(next)
    const tmp = `${this.filePath}.tmp`
    writeFileSync(tmp, JSON.stringify(normalized, null, 2))
    renameSync(tmp, this.filePath)
    this.settings = normalized
    for (const listener of this.listeners) listener()
  }

  onChange(listener: () => void): () => void {
    this.listeners.add(listener)
    return () => this.listeners.delete(listener)
  }
}
