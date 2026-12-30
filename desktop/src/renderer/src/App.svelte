<script lang="ts">
import "./app.css"
import Router, { push } from "svelte-spa-router"
import { onMount, onDestroy } from "svelte"
import { MediaQuery } from "svelte/reactivity"
import AppImageIntegrationPrompt from "$lib/components/layout/AppImageIntegrationPrompt.svelte"
import SecretUnlockDialog from "$lib/components/layout/SecretUnlockDialog.svelte"
import ExpiryDialog from "$lib/components/layout/ExpiryDialog.svelte"
import SettingsNav, {
  isSettingsPath,
} from "$lib/components/layout/SettingsNav.svelte"
import Sidebar from "$lib/components/layout/Sidebar.svelte"
import ThemeSwitcher from "$lib/components/layout/ThemeSwitcher.svelte"
import NotificationHistory from "$lib/components/layout/NotificationHistory.svelte"
import { Toaster } from "$lib/components/ui/sonner/index.js"
import CommandPalette from "$lib/components/layout/CommandPalette.svelte"
import Breadcrumbs from "$lib/components/layout/Breadcrumbs.svelte"
import * as SidebarUI from "$lib/components/ui/sidebar/index.js"
import { destroyWorkspaces, initWorkspaces } from "$lib/stores/workspaces.js"
import { initProviders, destroyProviders } from "$lib/stores/providers.js"
import { initMachines, destroyMachines } from "$lib/stores/machines.js"
import { initContexts, destroyContexts } from "$lib/stores/contexts.js"
import { initSecrets } from "$lib/stores/secrets.js"
import { destroyAgentTasks, initAgentTasks } from "$lib/stores/agent-tasks.js"
import { destroyComparisons, initComparisons } from "$lib/stores/comparisons.js"
import { initEnv } from "$lib/stores/env.js"
import { loadImageCatalog } from "$lib/stores/imageCatalog.js"
import {
  initDesktopSettingsListener,
  initSettings,
  syncDesktopSettingsFromMain,
  syncAutoUpdateFromMain,
  autoUpdate,
} from "$lib/stores/settings.js"
import { terminalCount } from "$lib/stores/terminals.js"
import { paletteOpen, togglePalette } from "$lib/stores/command-palette.js"
import { appShortcut } from "$lib/utils/app-shortcuts.js"
import { newWorkspaceRoute } from "$shared/app-route.js"
import { appReady, analyticsTrack } from "$lib/ipc/commands.js"
import { onAppNavigationRequest } from "$lib/ipc/events.js"
import { applyAppNavigationRequest } from "$lib/app-navigation.js"
import type { UnlistenFn } from "$lib/ipc/types.js"
import { initSessionTracking } from "$lib/analytics.js"
import { location } from "$lib/router.js"
import UpdateBadge from "$lib/components/update/UpdateBadge.svelte"
import UpdateDialog from "$lib/components/update/UpdateDialog.svelte"
import {
  initUpdateStore,
  disposeUpdateStore,
} from "$lib/stores/updates.svelte.js"
import {
  initUpdateToasts,
  bindDialogOpener,
} from "$lib/components/update/update-toasts.js"

import InboxPage from "./pages/InboxPage.svelte"
import { showPools } from "$lib/utils/pools.js"
import PoolsPage from "./pages/PoolsPage.svelte"
import WorkspacesPage from "./pages/WorkspacesPage.svelte"
import WorkspaceDetailPage from "./pages/WorkspaceDetailPage.svelte"
import ProvidersPage from "./pages/ProvidersPage.svelte"
import ProviderAddPage from "./pages/ProviderAddPage.svelte"
import MachinesPage from "./pages/MachinesPage.svelte"
import MachineDetailPage from "./pages/MachineDetailPage.svelte"
import ContextsPage from "./pages/ContextsPage.svelte"
import SecretsPage from "./pages/SecretsPage.svelte"
import EnvPage from "./pages/EnvPage.svelte"
import VariablesPage from "./pages/VariablesPage.svelte"
import SettingsPage from "./pages/SettingsPage.svelte"
import SshKeysPage from "./pages/SshKeysPage.svelte"
import TerminalsPage from "./pages/TerminalsPage.svelte"
import ComparePage from "./pages/ComparePage.svelte"
import EvidencePage from "./pages/EvidencePage.svelte"
import CompareDetailPage from "./pages/CompareDetailPage.svelte"
import NotFoundPage from "./pages/NotFoundPage.svelte"

const routes = {
  "/": InboxPage,
  "/workspaces": WorkspacesPage,
  "/workspaces/:id": WorkspaceDetailPage,
  "/providers": ProvidersPage,
  "/providers/add": ProviderAddPage,
  "/providers/:id": ProvidersPage,
  "/machines": MachinesPage,
  "/machines/:id": MachineDetailPage,
  "/contexts": ContextsPage,
  "/variables": VariablesPage,
  "/secrets": SecretsPage,
  "/env": EnvPage,
  "/settings": SettingsPage,
  "/ssh-keys": SshKeysPage,
  "/terminals": TerminalsPage,
  ...(showPools ? { "/pools": PoolsPage } : {}),
  "/compare": ComparePage,
  "/evidence": EvidencePage,
  "/compare/:name": CompareDetailPage,
  "*": NotFoundPage,
}

let destroySettings: (() => void) | undefined
let unsubDesktopSettings: (() => void) | undefined

const compactWindow = new MediaQuery("max-width: 1023px")
let sidebarPreference = true
let sidebarOpen = $state(true)

$effect(() => {
  sidebarOpen = compactWindow.current ? false : sidebarPreference
})

function rememberSidebar(open: boolean) {
  if (!compactWindow.current) sidebarPreference = open
}

let updateDialogOpen = $state(false)
let unsubscribeToasts: (() => void) | null = null

function dialogOpen(): boolean {
  return !!document.querySelector(
    '[role="dialog"][data-state="open"], [role="alertdialog"][data-state="open"]',
  )
}

function handleKeydown(e: KeyboardEvent) {
  const shortcut = appShortcut(e)
  if (!shortcut) return
  e.preventDefault()
  if (shortcut.type === "palette") {
    togglePalette()
    return
  }
  if (shortcut.route === newWorkspaceRoute() && !$paletteOpen && dialogOpen())
    return
  paletteOpen.set(false)
  push(shortcut.route)
}

let unsubLocation: (() => void) | undefined
let unsubNavigate: UnlistenFn | undefined
let stopSessionTracking: (() => void) | undefined
let destroyed = false

function normalizeAnalyticsPath(path: string): string {
  if (/^\/workspaces\/[^/]+$/.test(path)) return "/workspaces/:id"
  if (path !== "/providers/add" && /^\/providers\/[^/]+$/.test(path))
    return "/providers/:id"
  if (/^\/machines\/[^/]+$/.test(path)) return "/machines/:id"
  if (/^\/compare\/[^/]+$/.test(path)) return "/compare/:name"
  return path
}

function screenName(path: string): string {
  const names: Record<string, string> = {
    "/": "dashboard",
    "/workspaces": "workspaces",
    "/workspaces/:id": "workspace_detail",
    "/providers": "providers",
    "/providers/add": "provider_add",
    "/providers/:id": "provider_detail",
    "/machines": "machines",
    "/machines/:id": "machine_detail",
    "/contexts": "contexts",
    "/variables": "workspace_variables",
    "/secrets": "secrets",
    "/env": "env",
    "/settings": "settings",
    "/ssh-keys": "ssh_keys",
    "/terminals": "terminals",
    "/pools": "pools",
    "/compare": "compare",
    "/compare/:name": "compare_detail",
  }
  return names[path] ?? path
}

onMount(async () => {
  initWorkspaces()
  initProviders()
  initMachines()
  initContexts()
  initSecrets()
  initEnv()
  void loadImageCatalog()
  initComparisons()
  void initAgentTasks()
  destroySettings = initSettings()

  stopSessionTracking = initSessionTracking()

  unsubLocation = location.subscribe((path) => {
    const normalized = normalizeAnalyticsPath(path)
    analyticsTrack("page_view", {
      path: normalized,
      screen: screenName(normalized),
    })
  })

  const navigateUnlisten = await onAppNavigationRequest(
    applyAppNavigationRequest,
  )
  if (destroyed) navigateUnlisten()
  else unsubNavigate = navigateUnlisten

  // Signal the backend that the frontend is ready
  appReady().catch((err) => {
    console.warn("[Devsy] appReady failed:", err)
  })

  await initUpdateStore()
  await syncAutoUpdateFromMain()
  const desktopSettingsUnlisten = await initDesktopSettingsListener()
  await syncDesktopSettingsFromMain()
  if (destroyed) desktopSettingsUnlisten()
  else unsubDesktopSettings = desktopSettingsUnlisten
  unsubscribeToasts = initUpdateToasts(() => {
    let value = true
    autoUpdate.subscribe((v) => (value = v))()
    return value
  })
  bindDialogOpener(() => (updateDialogOpen = true))
})

onDestroy(() => {
  destroyed = true
  unsubDesktopSettings?.()
  unsubscribeToasts?.()
  disposeUpdateStore()
  stopSessionTracking?.()
  unsubLocation?.()
  unsubNavigate?.()
  destroyComparisons()
  destroyAgentTasks()
  destroyWorkspaces()
  destroyProviders()
  destroyMachines()
  destroyContexts()
  destroySettings?.()
})
let mainContent: HTMLElement | undefined = $state()
</script>

<svelte:window onkeydown={handleKeydown} onpointerdown={() => window.focus()} />

<SidebarUI.Provider class="h-svh overflow-hidden" bind:open={sidebarOpen} onOpenChange={rememberSidebar}>
  <button
    type="button"
    class="sr-only rounded-lg border bg-popover text-sm font-medium text-popover-foreground focus:not-sr-only focus:fixed focus:top-2 focus:left-2 focus:z-50 focus:px-3 focus:py-2 focus-visible:ring-3 focus-visible:ring-ring"
    onclick={() => mainContent?.focus()}
  >
    Skip to content
  </button>
  <Sidebar terminalCount={$terminalCount} />

  <SidebarUI.Inset class="min-h-0 min-w-0 overflow-hidden">
    <header class="flex h-12 shrink-0 items-center justify-between gap-2 border-b px-4">
      <div class="flex min-w-0 items-center gap-2 overflow-hidden whitespace-nowrap">
        <SidebarUI.Trigger class="-ml-1" />
        <Breadcrumbs />
      </div>
      <div class="ml-auto flex items-center gap-1">
        <UpdateBadge onclick={() => (updateDialogOpen = true)} />
        <NotificationHistory />
        <ThemeSwitcher />
      </div>
    </header>

    <main bind:this={mainContent} tabindex="-1" class="flex min-h-0 flex-1 flex-col overflow-hidden p-4 outline-none md:p-6">
      <div class="flex min-h-0 flex-1 gap-4 md:gap-8">
        {#if isSettingsPath($location)}
          <SettingsNav />
        {/if}
        <div class="flex min-h-0 min-w-0 flex-1 flex-col overflow-y-auto">
          <Router {routes} />
        </div>
      </div>
    </main>
  </SidebarUI.Inset>

  <Toaster richColors closeButton position="bottom-right" />
  <UpdateDialog bind:open={updateDialogOpen} autoDownloadEnabled={$autoUpdate} />
  <CommandPalette />
  <SecretUnlockDialog />
  <ExpiryDialog />
  <AppImageIntegrationPrompt />
</SidebarUI.Provider>
