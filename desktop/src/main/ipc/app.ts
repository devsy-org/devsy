import { join } from "node:path"
import { app, dialog, ipcMain, shell } from "electron"
import { isAppNavigationRequest } from "../../shared/app-route.js"
import { rendererEvent, trackEvent } from "../analytics.js"
import { sanitizeAppSettingsPatch } from "../app-settings.js"
import { loadCatalog, resolveCatalogUrl } from "../image-catalog.js"
import type { SecretSession } from "../secret-session.js"
import { telemetryBlockedBy } from "../telemetry-env.js"
import {
  checkForUpdates,
  downloadUpdate,
  getAutoDownloadEnabled,
  getLastStatus,
  getReleaseChannel,
  installUpdate,
  type ReleaseChannel,
  setAutoDownloadEnabled,
  switchReleaseChannel,
} from "../updater.js"
import type { IpcDependencies } from "./dependencies.js"

function dockerArch(nodeArch: string): string {
  if (nodeArch === "x64") return "amd64"
  if (nodeArch === "arm") return "arm"
  return nodeArch
}

const IMAGE_CATALOG_URL = resolveCatalogUrl()
const IMAGE_CATALOG_TTL_MS = 24 * 60 * 60 * 1000

function imageCatalogPaths(): { cachePath: string; seedPath: string } {
  return {
    cachePath: join(app.getPath("userData"), "image-catalog.json"),
    seedPath: app.isPackaged
      ? join(process.resourcesPath, "image-catalog-seed.json")
      : join(app.getAppPath(), "resources", "image-catalog-seed.json"),
  }
}

export function registerAppIpc(
  deps: IpcDependencies,
  secretSession: SecretSession,
) {
  const { cli } = deps

  ipcMain.handle("image_catalog_get", async () => {
    const { cachePath, seedPath } = imageCatalogPaths()
    return loadCatalog({
      url: IMAGE_CATALOG_URL,
      cachePath,
      seedPath,
      ttlMs: IMAGE_CATALOG_TTL_MS,
      force: false,
    })
  })

  ipcMain.handle("image_catalog_refresh", async () => {
    const { cachePath, seedPath } = imageCatalogPaths()
    return loadCatalog({
      url: IMAGE_CATALOG_URL,
      cachePath,
      seedPath,
      ttlMs: IMAGE_CATALOG_TTL_MS,
      force: true,
    })
  })

  ipcMain.handle("dialog_open_directory", async () => {
    const win = deps.getMainWindow()
    const result = win
      ? await dialog.showOpenDialog(win, { properties: ["openDirectory"] })
      : await dialog.showOpenDialog({ properties: ["openDirectory"] })
    if (result.canceled || result.filePaths.length === 0) return null
    return result.filePaths[0]
  })

  // ── System ──
  ipcMain.handle("state_reload", async () => {
    await deps.reloadState?.()
  })

  ipcMain.handle("logs_open", async () => {
    const failure = await shell.openPath(app.getPath("logs"))
    if (failure) throw new Error(failure)
  })

  ipcMain.handle("devsy_version", async () => {
    return cli.runRaw(["--version"])
  })

  ipcMain.handle("devsy_upgrade", async (_event, args: { version: string }) => {
    return cli.runRaw(["feature", "upgrade", "--version", args.version])
  })

  ipcMain.handle(
    "devsy_upgrade_dry_run",
    async (_event, args: { version: string }) => {
      return cli.runRaw([
        "feature",
        "upgrade",
        "--version",
        args.version,
        "--dry-run",
      ])
    },
  )

  // ── Release Channel ──
  ipcMain.handle("get_release_channel", () => {
    return getReleaseChannel()
  })

  ipcMain.handle(
    "set_release_channel",
    async (_event, args: { channel: string }) => {
      if (args.channel !== "stable" && args.channel !== "beta") {
        throw new Error(`Invalid release channel: ${args.channel}`)
      }
      const channel: ReleaseChannel = args.channel
      await switchReleaseChannel(channel)
    },
  )

  ipcMain.handle("check_for_updates", async () => {
    await checkForUpdates()
  })

  // Deferred so the renderer's update-status listener (registered after this
  // call resolves) is attached before the replay arrives.
  ipcMain.handle("app_ready", (event) => {
    deps.onRendererReady?.(event.sender)
    setImmediate(() => {
      secretSession.notifyPending()
      if (!event.sender.isDestroyed()) {
        event.sender.send("update-status", getLastStatus())
      }
    })
  })

  ipcMain.handle("app_navigation_applied", (event, value: unknown) => {
    if (!isAppNavigationRequest(value)) return
    const win = deps.getMainWindow()
    if (!win || win.isDestroyed() || win.webContents !== event.sender) return
    deps.appNavigation?.navigationApplied(value)
  })

  ipcMain.handle("install_update", async () => {
    installUpdate()
  })

  ipcMain.handle("download_update", async () => {
    await downloadUpdate()
  })

  ipcMain.handle("get_app_version", () => {
    return app.getVersion()
  })

  ipcMain.handle("get_host_platform", () => {
    // Devcontainers always target Linux: Docker Desktop/Podman run containers
    // in a Linux VM, so the host process OS (darwin/win32) is never the
    // container target. Only the architecture varies by host.
    return `linux/${dockerArch(process.arch)}`
  })

  ipcMain.handle(
    "image_inspect_platforms",
    async (_event, args: { ref: string }) => {
      const result = await cli.run<{ platforms: string[] }>([
        "internal",
        "get-image-platforms",
        args.ref,
      ])
      return result.platforms
    },
  )

  ipcMain.handle("get_auto_download", () => {
    return getAutoDownloadEnabled()
  })

  ipcMain.handle(
    "set_auto_download",
    async (_event, args: { enabled: boolean }) => {
      if (typeof args?.enabled !== "boolean") {
        throw new Error("enabled must be boolean")
      }
      setAutoDownloadEnabled(args.enabled)
    },
  )

  ipcMain.handle("get_app_settings", () => {
    if (!deps.settingsService) throw new Error("Settings service unavailable")
    return deps.settingsService.status()
  })

  ipcMain.handle(
    "set_app_settings",
    async (_event, args: { patch?: Record<string, unknown> }) => {
      if (!deps.settingsService) throw new Error("Settings service unavailable")
      return deps.settingsService.update(sanitizeAppSettingsPatch(args?.patch))
    },
  )

  ipcMain.handle("usage_data_blocked_by", () => telemetryBlockedBy())

  ipcMain.handle("get_linux_desktop_integration", () => {
    if (!deps.linuxDesktopIntegration) {
      throw new Error("Linux desktop integration unavailable")
    }
    return deps.linuxDesktopIntegration.status()
  })

  ipcMain.handle("install_linux_desktop_integration", () => {
    if (!deps.linuxDesktopIntegration) {
      throw new Error("Linux desktop integration unavailable")
    }
    return deps.linuxDesktopIntegration.install()
  })

  ipcMain.handle("remove_linux_desktop_integration", () => {
    if (!deps.linuxDesktopIntegration) {
      throw new Error("Linux desktop integration unavailable")
    }
    return deps.linuxDesktopIntegration.remove()
  })

  // ── Analytics ──
  ipcMain.handle(
    "analytics_track",
    async (
      _event,
      args: { name: string; properties?: Record<string, unknown> },
    ) => {
      const event = rendererEvent(args?.name, args?.properties)
      if (event) trackEvent(event.name, event.properties)
    },
  )
}
