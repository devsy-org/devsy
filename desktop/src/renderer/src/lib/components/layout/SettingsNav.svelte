<script lang="ts" module>
interface Entry {
  href: string
  label: string
  keywords: string
}

const GROUPS: { label: string; items: Entry[] }[] = [
  {
    label: "App",
    items: [
      {
        href: "/settings",
        label: "General",
        keywords:
          "startup login build failure signing shortcuts keyboard launcher",
      },
      {
        href: "/settings?section=appearance",
        label: "Appearance",
        keywords: "theme dark light scale zoom",
      },
      {
        href: "/settings?section=notifications",
        label: "Notifications",
        keywords: "alerts tray",
      },
      {
        href: "/settings?section=updates",
        label: "Updates",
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
        keywords: "http https no proxy",
      },
      {
        href: "/settings?section=diagnostics",
        label: "Diagnostics",
        keywords: "logging log level",
      },
      {
        href: "/settings?section=privacy",
        label: "Privacy",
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
import { Input } from "$lib/components/ui/input/index.js"
import { location, querystring } from "$lib/router.js"

let search = $state("")

let section = $derived(
  new URLSearchParams($querystring ?? "").get("section") ?? "general",
)
let groups = $derived.by(() => {
  const needle = search.trim().toLowerCase()
  return GROUPS.map((group) => ({
    ...group,
    items: group.items.filter((item) =>
      `${item.label} ${item.keywords}`.toLowerCase().includes(needle),
    ),
  })).filter((group) => group.items.length > 0)
})

function active(href: string): boolean {
  const [path, query] = href.split("?")
  if (path === "/variables" && ALIASES.includes($location)) return true
  if (path !== "/settings") return under($location, path)
  const wanted = new URLSearchParams(query).get("section") ?? "general"
  return $location === path && section === wanted
}
</script>

<nav aria-label="Settings" class="w-48 shrink-0 space-y-4 overflow-y-auto p-0.5">
  <Input type="search" aria-label="Search settings" placeholder="Search settings" bind:value={search} class="h-8 text-sm" />
  {#each groups as group (group.label)}
    <div class="space-y-0.5">
      <p class="px-2 pb-1 font-mono text-[11px] uppercase tracking-wider text-muted-foreground">{group.label}</p>
      {#each group.items as item (item.href)}
        <a
          href="#{item.href}"
          aria-current={active(item.href) ? "page" : undefined}
          class="block rounded-md px-2 py-1 text-sm outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50 {active(item.href) ? 'bg-muted font-medium' : 'text-muted-foreground hover:text-foreground'}"
        >
          {item.label}
        </a>
      {/each}
    </div>
  {:else}
    <p class="px-2 text-sm text-muted-foreground">No settings match.</p>
  {/each}
</nav>
