<script lang="ts" module>
interface Entry {
  href: string
  label: string
  keywords: string
  settings?: Setting[]
}

interface Setting {
  id: string
  label: string
  keywords: string
}

function setting(id: string, label: string, keywords = ""): Setting {
  return { id, label, keywords }
}

const GROUPS: { label: string; items: Entry[] }[] = [
  {
    label: "App",
    items: [
      {
        href: "/settings",
        label: "General",
        settings: [
          setting("setting-on-build-failure", "On Build Failure", "rebuild"),
          setting(
            "setting-ssh-key-for-git-commit-signing",
            "SSH Key for Git Commit Signing",
          ),
          setting("setting-shortcuts", "Keyboard Shortcuts"),
          setting("startup", "Run at Startup", "login open to tray"),
          setting("desktop-launcher", "Applications menu", "launcher"),
        ],
        keywords:
          "startup login build failure signing shortcuts keyboard launcher",
      },
      {
        href: "/settings?section=appearance",
        label: "Appearance",
        settings: [
          setting("setting-theme", "Theme", "dark light"),
          setting("setting-ui-scale", "UI Scale", "zoom size"),
        ],
        keywords: "theme dark light scale zoom",
      },
      {
        href: "/settings?section=notifications",
        label: "Notifications",
        settings: [
          setting(
            "setting-workspace-notifications",
            "Workspace Notifications",
            "alerts",
          ),
        ],
        keywords: "alerts tray",
      },
      {
        href: "/settings?section=updates",
        label: "Updates",
        settings: [
          setting("setting-release-channel", "Release channel", "beta stable"),
          setting("auto-download-updates", "Automatically download updates"),
        ],
        keywords: "version release channel beta what's new",
      },
    ],
  },
  {
    label: "Workspaces",
    items: [
      { href: "/providers", label: "Providers", keywords: "docker cloud" },
      { href: "/machines", label: "Machines", keywords: "servers" },
      {
        href: "/variables",
        label: "Secrets and variables",
        keywords: "environment tokens passwords",
      },
      { href: "/ssh-keys", label: "SSH keys", keywords: "public private" },
      {
        href: "/settings?section=remote-access",
        label: "Remote access",
        keywords: "expose gateway",
      },
    ],
  },
  {
    label: "Advanced",
    items: [
      { href: "/contexts", label: "Contexts", keywords: "profiles" },
      {
        href: "/settings?section=network",
        label: "Network and proxy",
        settings: [
          setting("setting-http-proxy", "HTTP Proxy"),
          setting("setting-https-proxy", "HTTPS Proxy"),
          setting("setting-no-proxy", "No Proxy"),
        ],
        keywords: "http https no proxy",
      },
      {
        href: "/settings?section=diagnostics",
        label: "Diagnostics",
        settings: [
          setting(
            "setting-desktop-application-logging",
            "Desktop Application Logging",
            "log level",
          ),
          setting(
            "setting-cli-capture-logging",
            "CLI Capture Logging",
            "log level",
          ),
        ],
        keywords: "logging log level",
      },
      {
        href: "/settings?section=privacy",
        label: "Privacy",
        settings: [
          setting("secret-security", "Secret security", "encryption"),
          setting("privacy", "Send usage data", "analytics"),
        ],
        keywords: "usage data analytics secret security encryption",
      },
    ],
  },
]

const ALIASES = ["/secrets", "/env"]
const PAGES = [
  "/settings",
  "/providers",
  "/machines",
  "/variables",
  "/ssh-keys",
  "/contexts",
  ...ALIASES,
]

function under(path: string, href: string): boolean {
  return path === href || path.startsWith(`${href}/`)
}

export function isSettingsPath(path: string): boolean {
  return PAGES.some((page) => under(path, page))
}
</script>

<script lang="ts">
import { onMount } from "svelte"
import { Input } from "$lib/components/ui/input/index.js"
import { location, querystring } from "$lib/router.js"
import {
  integrationStatus,
  refreshIntegrationStatus,
} from "$lib/stores/linux-desktop-integration.js"

let search = $state("")

onMount(() => {
  void refreshIntegrationStatus()
})

let section = $derived(
  new URLSearchParams($querystring ?? "").get("section") ?? "general",
)
let groups = $derived.by(() => {
  const needle = search.trim().toLowerCase()
  return GROUPS.map((group) => ({
    ...group,
    items: group.items.flatMap((item) => {
      const found = needle
        ? (item.settings ?? []).filter(
            (entry) =>
              available(entry.id) &&
              matches(`${entry.label} ${entry.keywords}`, needle),
          )
        : []
      return found.length || matches(`${item.label} ${item.keywords}`, needle)
        ? [{ ...item, found }]
        : []
    }),
  })).filter((group) => group.items.length > 0)
})

function available(id: string): boolean {
  return id !== "desktop-launcher" || !!$integrationStatus?.supported
}

function matches(text: string, needle: string): boolean {
  return text.toLowerCase().includes(needle)
}

function focusHref(href: string, id: string): string {
  return `${href}${href.includes("?") ? "&" : "?"}focus=${id}`
}

function active(href: string): boolean {
  const [path, query] = href.split("?")
  if (path === "/variables" && ALIASES.includes($location)) return true
  if (path !== "/settings") return under($location, path)
  const wanted = new URLSearchParams(query).get("section") ?? "general"
  return $location === path && section === wanted
}
</script>

<nav aria-label="Settings" class="w-36 shrink-0 md:w-48 space-y-4 overflow-y-auto p-0.5">
  <Input type="search" aria-label="Search settings" placeholder="Search settings" bind:value={search} class="h-8 text-sm" />
  {#each groups as group (group.label)}
    <div class="space-y-0.5">
      <p class="px-2 pb-1 font-mono text-[11px] uppercase tracking-wider text-muted-foreground">{group.label}</p>
      {#each group.items as item (item.href)}
        <a
          href="#{item.found[0] ? focusHref(item.href, item.found[0].id) : item.href}"
          aria-current={active(item.href) ? "page" : undefined}
          class="block rounded-md px-2 py-1 text-sm outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50 {active(item.href) ? 'bg-muted font-medium' : 'text-muted-foreground hover:text-foreground'}"
        >
          {item.label}
        </a>
        {#each item.found as entry (entry.id)}
          <a href="#{focusHref(item.href, entry.id)}" class="block rounded-md py-1 pr-2 pl-5 text-xs text-muted-foreground outline-none hover:text-foreground focus-visible:ring-[3px] focus-visible:ring-ring/50">{entry.label}</a>
        {/each}
      {/each}
    </div>
  {:else}
    <p class="px-2 text-sm text-muted-foreground">No settings match.</p>
  {/each}
</nav>
