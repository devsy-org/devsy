import type { BrowserWindow } from "electron"
import type { ExpiryPrompt } from "../../shared/expiry.js"
import type { AppNavigationController } from "../app-navigation.js"
import type { CliRunner } from "../cli.js"
import type { GatewayService } from "../gateway.js"
import type { LinuxDesktopIntegration } from "../linux-desktop-integration.js"
import type { LogStore } from "../log-store.js"
import type { MachineDiagnosticsManager } from "../machine-diagnostics-manager.js"
import type { MachineDiagnosticsStore } from "../machine-diagnostics-store.js"
import type { ProviderJobs } from "../provider-jobs.js"
import type { PtyManager } from "../pty.js"
import type { SettingsService } from "../settings-service.js"
import type { DaemonState } from "../state.js"
import type { WorkspaceSnapshot } from "../watcher.js"
import type { WorkspaceJobs } from "../workspace-jobs.js"

export interface IpcDependencies {
  cli: CliRunner
  state: DaemonState
  logStore: LogStore
  machineDiagnosticsStore?: MachineDiagnosticsStore
  machineDiagnosticsManager?: MachineDiagnosticsManager
  pty: PtyManager
  getMainWindow: () => BrowserWindow | null
  providerJobs: ProviderJobs
  workspaceJobs: WorkspaceJobs
  workspaceSnapshot?: () => WorkspaceSnapshot | undefined
  refreshWorkspaces?: () => Promise<void>
  reloadState?: () => Promise<void>
  onRendererReady?: (sender: Electron.WebContents) => void
  appNavigation?: AppNavigationController
  settingsService?: SettingsService
  linuxDesktopIntegration?: LinuxDesktopIntegration
  secretSessionTimeoutMs?: number
  gateway?: GatewayService
  announceExpiry?: (prompt: ExpiryPrompt) => boolean
}
