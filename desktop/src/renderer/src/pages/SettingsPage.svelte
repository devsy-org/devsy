<script lang="ts">
import PageLayout from "$lib/components/layout/PageLayout.svelte"
import { appShortcutList } from "$lib/utils/app-shortcuts.js"
import {
  terminalShortcutLabel,
  type TerminalAction,
} from "$lib/utils/terminal-shortcuts.js"
import { highlightSetting } from "$lib/utils/highlight-setting.js"
import { querystring } from "$lib/router.js"
import SecretSecuritySheet from "$lib/components/variables/SecretSecuritySheet.svelte"
import {
  initSecretProtection,
  secretProtectionStatus,
  secretProtectionError,
} from "$lib/stores/secret-protection.js"
import {
  getSecretProtectionViewState,
  secretProtectionStateLabel,
  secretProtectionModeLabel,
} from "$lib/variables/secret-protection-state.js"
import { onMount } from "svelte"
import { Button } from "$lib/components/ui/button/index.js"
import { Input } from "$lib/components/ui/input/index.js"
import { Label } from "$lib/components/ui/label/index.js"
import { Separator } from "$lib/components/ui/separator/index.js"
import * as Command from "$lib/components/ui/command/index.js"
import * as Popover from "$lib/components/ui/popover/index.js"
import { Switch } from "$lib/components/ui/switch/index.js"
import {
  addToApplications,
  integrationBusy,
  integrationError,
  integrationStatus,
  refreshIntegrationStatus,
  removeFromApplications,
} from "$lib/stores/linux-desktop-integration.js"
import {
  theme,
  applyTheme,
  uiScale,
  applyUIScale,
  defaultIde,
  setDefaultIde,
  fixedIde,
  setFixedIde,
  localOptions as localOptionsStore,
  loadLocalOptions,
  saveLocalOption,
  runAtStartup,
  openToTrayOnStartup,
  trayNotifications,
  desktopLogLevel,
  cliCaptureLogLevel,
  sendUsageData,
  startupStatus,
  syncDesktopSettingsFromMain,
  updateDesktopSettings,
} from "$lib/stores/settings.js"
import type {
  Theme,
  UIScale,
  LocalOptions,
  OnBuildFailure,
} from "$lib/stores/settings.js"
import type { LogLevel, TrayNotificationLevel } from "$shared/app-settings.js"
import * as Select from "$lib/components/ui/select/index.js"
import UpdatesPanel from "$lib/components/update/UpdatesPanel.svelte"
import RemoteAccessSettings from "$lib/components/gateway/RemoteAccessSettings.svelte"
import WslSettings from "$lib/components/settings/WslSettings.svelte"
import WorkspaceAddressSettings from "$lib/components/settings/WorkspaceAddressSettings.svelte"
import { Skeleton } from "$lib/components/ui/skeleton/index.js"
import { trackEngagement } from "$lib/analytics.js"
import { usageDataBlockedBy } from "$lib/ipc/commands.js"

const SECTION_HEADERS: Record<string, { title: string; description: string }> =
  {
    general: {
      title: "General",
      description: "Build, startup and shortcut preferences for this app.",
    },
    appearance: {
      title: "Appearance",
      description: "Theme and size of the interface.",
    },
    notifications: {
      title: "Notifications",
      description: "Choose when Devsy sends system notifications.",
    },
    updates: {
      title: "Updates",
      description: "Check for new versions and choose how they install.",
    },
    "remote-access": {
      title: "Remote access",
      description: "Share workspaces with other computers over SSH.",
    },
    network: {
      title: "Network and proxy",
      description: "Proxy servers used to reach the network.",
    },
    diagnostics: {
      title: "Diagnostics",
      description: "Logging detail for troubleshooting.",
    },
    privacy: {
      title: "Privacy",
      description: "Secret encryption and usage data.",
    },
  }

const THEMES: { value: Theme; label: string }[] = [
  { value: "light", label: "Light" },
  { value: "dark", label: "Dark" },
  { value: "system", label: "System" },
]

function setTheme(value: Theme) {
  theme.set(value)
  applyTheme(value)
}

const UI_SCALES: { value: UIScale; label: string }[] = [
  { value: "xs", label: "Extra Small" },
  { value: "sm", label: "Small" },
  { value: "md", label: "Default" },
  { value: "lg", label: "Large" },
  { value: "xl", label: "Extra Large" },
]

function setUIScale(value: UIScale) {
  uiScale.set(value)
  applyUIScale(value)
}

const IDE_OPTIONS = [
  { value: "none", label: "None" },
  { value: "vscode", label: "VS Code" },
  { value: "openvscode", label: "OpenVSCode Server" },
  { value: "vscode-web", label: "VS Code for the Web" },
  { value: "cursor", label: "Cursor" },
  { value: "zed", label: "Zed" },
  { value: "codium", label: "VSCodium" },
  { value: "windsurf", label: "Windsurf Editor" },
  { value: "antigravity", label: "Google Antigravity" },
  { value: "bob", label: "IBM Bob" },
  { value: "intellij", label: "IntelliJ IDEA" },
  { value: "pycharm", label: "PyCharm" },
  { value: "phpstorm", label: "PhpStorm" },
  { value: "rider", label: "Rider" },
  { value: "fleet", label: "Fleet" },
  { value: "goland", label: "GoLand" },
  { value: "webstorm", label: "WebStorm" },
  { value: "rustrover", label: "RustRover" },
  { value: "rubymine", label: "RubyMine" },
  { value: "clion", label: "CLion" },
  { value: "dataspell", label: "DataSpell" },
  { value: "jupyternotebook", label: "Jupyter Notebook" },
  { value: "vscode-insiders", label: "VS Code Insiders" },
  { value: "positron", label: "Positron" },
  { value: "rstudio", label: "RStudio Server" },
]

let securityOpen = $state(false)
let usageBlockedBy = $state<"environment" | "context" | null>(null)
let loading = $state(true)
let saving = $state(false)
let ideComboOpen = $state(false)
let ideSearch = $state("")

let filteredIdes = $derived(
  ideSearch
    ? IDE_OPTIONS.filter((i) =>
        i.label.toLowerCase().includes(ideSearch.toLowerCase()),
      )
    : IDE_OPTIONS,
)

let local = $state<LocalOptions>({
  sshKeyPath: "",
  httpProxy: "",
  httpsProxy: "",
  noProxy: "",
  additionalCliFlags: "",
  additionalEnvVars: "",
  experimentalMultiDevcontainer: false,
  onBuildFailure: "prompt",
})

const ON_BUILD_FAILURE_OPTIONS: { value: OnBuildFailure; label: string }[] = [
  { value: "prompt", label: "Prompt with recovery options" },
  { value: "auto-recovery", label: "Automatically open recovery container" },
  { value: "nothing", label: "Do nothing" },
]

const TERMINAL_ACTIONS: [TerminalAction, string][] = [
  ["find", "Find"],
  ["copy", "Copy"],
  ["paste", "Paste"],
  ["font-larger", "Larger text"],
  ["font-smaller", "Smaller text"],
  ["font-reset", "Reset text size"],
]

const shortcutGroups = [
  { title: "App", shortcuts: appShortcutList() },
  {
    title: "In a terminal",
    shortcuts: TERMINAL_ACTIONS.map(([id, action]) => ({
      action,
      keys: terminalShortcutLabel(id),
    })),
  },
]

const NOTIFICATION_OPTIONS: { value: TrayNotificationLevel; label: string }[] =
  [
    { value: "off", label: "Off" },
    { value: "failures", label: "Failures only" },
    { value: "all", label: "All terminal outcomes" },
  ]

const LOG_LEVEL_OPTIONS: { value: LogLevel; label: string }[] = [
  { value: "error", label: "Error" },
  { value: "warn", label: "Warn" },
  { value: "info", label: "Info" },
  { value: "debug", label: "Debug" },
  { value: "trace", label: "Trace" },
]

onMount(() => {
  void initSecretProtection()
  local = loadLocalOptions()
  localOptionsStore.set(local)
  loading = false
  void syncDesktopSettingsFromMain()
  void refreshIntegrationStatus()
  usageDataBlockedBy()
    .then((blockedBy) => {
      usageBlockedBy = blockedBy ?? null
    })
    .catch(() => {})
})

function saveLocal(key: keyof LocalOptions, value: string | boolean) {
  saveLocalOption(key, value)
  ;(local as unknown as Record<string, string | boolean>)[key] = value
  trackEngagement("settings_changed", { setting: key })
}

let section = $derived(
  new URLSearchParams($querystring ?? "").get("section") ?? "general",
)
let header = $derived(
  SECTION_HEADERS[section] ?? { title: "Settings", description: "" },
)
let focus = $derived(new URLSearchParams($querystring ?? "").get("focus"))
let content = $state<HTMLElement>()

$effect(() => {
  if (!content || !focus) return
  return highlightSetting(content, focus)
})
</script>

<PageLayout title={header.title} description={header.description} width="form">
  <div bind:this={content} class="min-w-0 space-y-6">
      {#if section === "general"}
      <section id="general" aria-labelledby="general-heading" class="scroll-mt-6 rounded-lg border p-4 sm:p-6">
        <h2 id="general-heading" class="text-lg font-semibold">Workspaces and Git</h2>
      {#if loading}
        <div class="mt-4 space-y-6">
          <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
            <div class="space-y-1.5">
              <Skeleton class="h-4 w-32" />
              <Skeleton class="h-3 w-48" />
            </div>
            <Skeleton class="h-5 w-10 rounded-full" />
          </div>
          <div class="space-y-2">
            <Skeleton class="h-4 w-40" />
            <Skeleton class="h-3 w-56" />
            <Skeleton class="h-9 w-full" />
          </div>

          <Separator />
          <Skeleton class="h-5 w-40" />
          <div class="space-y-2">
            <Skeleton class="h-4 w-24" />
            <Skeleton class="h-9 w-full" />
          </div>
          <div class="space-y-2">
            <Skeleton class="h-4 w-28" />
            <Skeleton class="h-9 w-full" />
          </div>
        </div>
      {:else}
      <div class="mt-4 space-y-6">
        <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <div>
            <Label for="setting-on-build-failure">On build failure</Label>
            <p class="text-xs text-muted-foreground">What to do when a dev container build fails</p>
          </div>
          <Select.Root
            type="single"
            value={local.onBuildFailure}
            onValueChange={(v) => {
              if (v) {
                local.onBuildFailure = v as OnBuildFailure
                saveLocal("onBuildFailure", v)
              }
            }}
          >
            <Select.Trigger id="setting-on-build-failure" class="h-9 w-full sm:w-[280px]">
              <span>{ON_BUILD_FAILURE_OPTIONS.find((o) => o.value === local.onBuildFailure)?.label ?? "Prompt with recovery options"}</span>
            </Select.Trigger>
            <Select.Content>
              {#each ON_BUILD_FAILURE_OPTIONS as o (o.value)}
                <Select.Item value={o.value} label={o.label} />
              {/each}
            </Select.Content>
          </Select.Root>
        </div>

        <div class="space-y-2">
          <Label for="setting-ssh-key-for-git-commit-signing">SSH key for Git commit signing</Label>
          <p class="text-xs text-muted-foreground">Path to SSH key for signing Git commits</p>
          <Input id="setting-ssh-key-for-git-commit-signing"
            value={local.sshKeyPath}
            placeholder="~/.ssh/id_ed25519"
            oninput={(e) => (local.sshKeyPath = e.currentTarget.value)}
            onblur={() => saveLocal("sshKeyPath", local.sshKeyPath)}
            disabled={loading || saving}
          />
        </div>

      </div>
      {/if}
      </section>

      <section id="shortcuts" aria-labelledby="setting-shortcuts" class="rounded-lg border p-4 sm:p-6">
          <h2 id="setting-shortcuts" class="text-lg font-semibold">Keyboard shortcuts</h2>
          {#each shortcutGroups as group}
            <h3 class="mt-4 text-sm font-medium">{group.title}</h3>
            <div class="mt-2 rounded-md border divide-y">
              {#each group.shortcuts as shortcut}
                <div class="flex items-center justify-between gap-4 px-4 py-2 text-sm">
                  <span class="text-muted-foreground">{shortcut.action}</span>
                  <kbd class="rounded border bg-muted px-2 py-0.5 text-xs font-mono">{shortcut.keys}</kbd>
                </div>
              {/each}
            </div>
          {/each}
      </section>

      <section id="startup" aria-labelledby="startup-heading" class="scroll-mt-6 rounded-lg border p-4 sm:p-6">
        <h2 id="startup-heading" class="text-lg font-semibold">Startup</h2>
        <div class="mt-4 space-y-6">
          <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
            <div>
              <Label>Run at startup</Label>
              <p class="text-xs text-muted-foreground">Launch Devsy automatically after you sign in</p>
            </div>
            <Switch aria-label="Run at startup"
              checked={$runAtStartup}
              onCheckedChange={(v) => updateDesktopSettings({ runAtStartup: v })}
              disabled={loading}
            />
          </div>

          {#if $startupStatus?.status === "denied" || $startupStatus?.status === "error"}
            <p class="text-xs text-yellow-700 dark:text-yellow-400">{$startupStatus.detail}</p>
          {/if}

          <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
            <div>
              <Label>Open to tray on startup</Label>
              <p class="text-xs text-muted-foreground">Start in the system tray without opening a window. Applies only when Devsy starts automatically; clicking Devsy yourself always opens the window.</p>
            </div>
            <Switch aria-label="Open to tray on startup"
              checked={$openToTrayOnStartup}
              onCheckedChange={(v) => updateDesktopSettings({ openToTrayOnStartup: v })}
              disabled={loading || !$runAtStartup}
            />
          </div>
        </div>
      </section>

      <WslSettings />

      {#if $integrationStatus?.supported}
        <section id="desktop-launcher" aria-labelledby="desktop-launcher-heading" class="scroll-mt-6 rounded-lg border p-4 sm:p-6">
          <h2 id="desktop-launcher-heading" class="text-lg font-semibold">Applications menu</h2>
          <div class="mt-4 space-y-3">
            <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
              <div>
                <Label>Devsy launcher</Label>
                <p class="text-xs text-muted-foreground" data-testid="launcher-state">
                  {#if $integrationStatus.problem}
                    {$integrationStatus.problem}
                  {:else if $integrationStatus.conflict}
                    {$integrationStatus.conflict} Devsy leaves it unchanged.
                  {:else if $integrationStatus.installed && $integrationStatus.needsUpdate}
                    The launcher points to an older AppImage location.
                  {:else if $integrationStatus.installed}
                    Devsy appears in your applications menu and opens devsy:// links.
                  {:else}
                    This AppImage has no launcher or icon in your applications menu.
                  {/if}
                </p>
              </div>
              <div class="flex gap-2">
                {#if $integrationStatus.installed}
                  {#if $integrationStatus.needsUpdate}
                    <Button variant="outline" onclick={addToApplications} disabled={$integrationBusy || !!$integrationStatus.conflict}>Update launcher</Button>
                  {/if}
                  <Button variant="outline" onclick={removeFromApplications} disabled={$integrationBusy}>Remove</Button>
                {:else}
                  <Button variant="outline" onclick={addToApplications} disabled={$integrationBusy || !!$integrationStatus.conflict || !!$integrationStatus.problem}>Add to applications</Button>
                {/if}
              </div>
            </div>
            {#if $integrationError}
              <p role="alert" class="text-xs text-yellow-700 dark:text-yellow-400">{$integrationError}</p>
            {/if}
          </div>
        </section>
      {/if}
      {/if}

      {#if section === "notifications"}
      <section id="notifications" aria-label="Notifications" class="scroll-mt-6 rounded-lg border p-4 sm:p-6">
        <div class="space-y-6">
          <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
            <div>
              <Label for="setting-workspace-notifications">Workspace notifications</Label>
              <p class="text-xs text-muted-foreground">System notifications when workspace start and stop operations finish</p>
            </div>
            <Select.Root
              type="single"
              value={$trayNotifications}
              onValueChange={(v) => {
                if (v) updateDesktopSettings({ trayNotifications: v as TrayNotificationLevel })
              }}
            >
              <Select.Trigger id="setting-workspace-notifications" class="h-9 w-full sm:w-[280px]">
                <span>{NOTIFICATION_OPTIONS.find((o) => o.value === $trayNotifications)?.label ?? "Failures only"}</span>
              </Select.Trigger>
              <Select.Content>
                {#each NOTIFICATION_OPTIONS as o (o.value)}
                  <Select.Item value={o.value} label={o.label} />
                {/each}
              </Select.Content>
            </Select.Root>
          </div>
        </div>
      </section>
      {/if}

      {#if section === "remote-access"}
      <RemoteAccessSettings />
      {/if}

      {#if section === "appearance"}
      <section id="appearance" aria-label="Appearance" class="scroll-mt-6 rounded-lg border p-4 sm:p-6">
        <div class="space-y-6">
        <div class="space-y-2">
          <h2 id="setting-theme" class="text-lg font-semibold">Theme</h2>
          <div class="flex flex-wrap gap-2">
            {#each THEMES as t (t.value)}
              <Button
                variant={$theme === t.value ? "default" : "outline"}
                onclick={() => setTheme(t.value)}
              >
                {t.label}
              </Button>
            {/each}
          </div>
        </div>

        <Separator />


        <div class="space-y-2">
          <h2 id="setting-ui-scale" class="text-lg font-semibold">UI scale</h2>
          <p class="text-xs text-muted-foreground">Adjust the overall size of text and interface elements</p>
          <div class="flex flex-wrap gap-2">
            {#each UI_SCALES as s (s.value)}
              <Button
                variant={$uiScale === s.value ? "default" : "outline"}
                onclick={() => setUIScale(s.value)}
              >
                {s.label}
              </Button>
            {/each}
          </div>
        </div>

      </div>
      </section>
      {/if}

      {#if section === "privacy"}
      <section id="secret-security" aria-labelledby="secret-security-heading" class="space-y-3 rounded-lg border p-4 sm:p-6">
        <h2 id="secret-security-heading" class="text-lg font-semibold">Secret security</h2>
        <p class="text-sm text-muted-foreground">Control file-backed secret encryption and device access.</p>
        <dl class="flex flex-wrap gap-x-8 gap-y-2 text-sm">
          <div><dt class="text-muted-foreground">Status</dt><dd>{secretProtectionStateLabel(getSecretProtectionViewState($secretProtectionStatus))}</dd></div>
          <div><dt class="text-muted-foreground">Protection</dt><dd>{secretProtectionModeLabel($secretProtectionStatus)}</dd></div>
        </dl>
        {#if $secretProtectionError}<p class="text-sm text-muted-foreground">Security status could not be loaded. Open security to retry.</p>{/if}
        <Button variant="outline" onclick={() => (securityOpen = true)}>Manage secret security</Button>
      </section>
      {/if}

      <SecretSecuritySheet bind:open={securityOpen} />

      {#if section === "privacy"}
      <section id="privacy" aria-labelledby="privacy-heading" class="scroll-mt-6 rounded-lg border p-4 sm:p-6">
        <h2 id="privacy-heading" class="text-lg font-semibold">Usage data</h2>
        <div class="mt-4 flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <div>
            <Label>Send usage data</Label>
            <p class="text-xs text-muted-foreground">Which features and providers are used and which errors happen. Covers this app and the commands it runs.</p>
            {#if usageBlockedBy === "environment"}
              <p class="text-xs text-muted-foreground">Off because DO_NOT_TRACK or DEVSY_DISABLE_TELEMETRY is set.</p>
            {:else if usageBlockedBy === "context"}
              <p class="text-xs text-muted-foreground">Off because the current context sets TELEMETRY=false.</p>
            {/if}
          </div>
          <Switch
            aria-label="Send usage data"
            checked={usageBlockedBy === null && $sendUsageData}
            onCheckedChange={(v) => updateDesktopSettings({ sendUsageData: v })}
            disabled={loading || usageBlockedBy !== null}
          />
        </div>
      </section>
      {/if}

      {#if section === "updates"}
      <section id="updates" aria-label="Updates" class="scroll-mt-6 rounded-lg border p-4 sm:p-6">
        <div>
          <UpdatesPanel />
        </div>
      </section>
      {/if}
      {#if section === "network"}
      <WorkspaceAddressSettings />
      <section id="network" aria-label="Network and proxy" class="rounded-lg border p-4 sm:p-6">
        <div class="space-y-6">
        <div class="space-y-4">
          <div class="space-y-2">
            <Label for="setting-http-proxy">HTTP proxy</Label>
            <Input id="setting-http-proxy"
              value={local.httpProxy}
              placeholder="http://proxy:8080"
              oninput={(e) => (local.httpProxy = e.currentTarget.value)}
              onblur={() => saveLocal("httpProxy", local.httpProxy)}
              disabled={loading || saving}
            />
          </div>
          <div class="space-y-2">
            <Label for="setting-https-proxy">HTTPS proxy</Label>
            <Input id="setting-https-proxy"
              value={local.httpsProxy}
              placeholder="https://proxy:8443"
              oninput={(e) => (local.httpsProxy = e.currentTarget.value)}
              onblur={() => saveLocal("httpsProxy", local.httpsProxy)}
              disabled={loading || saving}
            />
          </div>
          <div class="space-y-2">
            <Label for="setting-no-proxy">No proxy</Label>
            <Input id="setting-no-proxy"
              value={local.noProxy}
              placeholder="localhost,127.0.0.1,.internal"
              oninput={(e) => (local.noProxy = e.currentTarget.value)}
              onblur={() => saveLocal("noProxy", local.noProxy)}
              disabled={loading || saving}
            />
          </div>
        </div>
        </div>
      </section>
      {/if}
      {#if section === "diagnostics"}
      <section id="diagnostics" aria-label="Diagnostics" class="rounded-lg border p-4 sm:p-6">
        <div class="space-y-6">
        <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <div>
            <Label for="setting-desktop-application-logging">Desktop application logging</Label>
            <p class="text-xs text-muted-foreground">Controls diagnostic detail emitted by the desktop application</p>
          </div>
          <Select.Root
            type="single"
            value={$desktopLogLevel}
            onValueChange={(v) => { if (v) updateDesktopSettings({ desktopLogLevel: v as LogLevel }) }}
          >
            <Select.Trigger id="setting-desktop-application-logging" class="h-9 w-full sm:w-[280px]"><span>{LOG_LEVEL_OPTIONS.find((o) => o.value === $desktopLogLevel)?.label ?? "Info"}</span></Select.Trigger>
            <Select.Content>
              {#each LOG_LEVEL_OPTIONS as o (o.value)}
                <Select.Item value={o.value} label={o.label} />
              {/each}
            </Select.Content>
          </Select.Root>
        </div>

        <div class="flex flex-col gap-3 sm:flex-row sm:items-center sm:justify-between">
          <div>
            <Label for="setting-cli-capture-logging">CLI capture logging</Label>
            <p class="text-xs text-muted-foreground">Controls diagnostic detail captured from CLI commands launched by the desktop</p>
          </div>
          <Select.Root type="single" value={$cliCaptureLogLevel} onValueChange={(v) => { if (v) updateDesktopSettings({ cliCaptureLogLevel: v as LogLevel }) }}>
            <Select.Trigger id="setting-cli-capture-logging" class="h-9 w-full sm:w-[280px]"><span>{LOG_LEVEL_OPTIONS.find((o) => o.value === $cliCaptureLogLevel)?.label ?? "Info"}</span></Select.Trigger>
            <Select.Content>{#each LOG_LEVEL_OPTIONS as o (o.value)}<Select.Item value={o.value} label={o.label} />{/each}</Select.Content>
          </Select.Root>
        </div>
        <p class="text-xs text-muted-foreground">Direct terminal CLI commands use their own context default, which is Warn unless overridden.</p>
        <p class="text-xs text-muted-foreground">These levels only affect diagnostic files. Build and lifecycle output is retained separately and shown under Output > Setup and build history, whatever level is set here.</p>
        </div>
      </section>
      {/if}
  </div>
</PageLayout>
