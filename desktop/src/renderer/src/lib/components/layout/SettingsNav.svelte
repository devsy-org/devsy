<script lang="ts" module>
const GROUPS = [
  { label: "App", items: [{ href: "/settings", label: "General" }] },
  {
    label: "Workspaces",
    items: [
      { href: "/providers", label: "Providers" },
      { href: "/machines", label: "Machines" },
      { href: "/variables", label: "Secrets and variables" },
      { href: "/ssh-keys", label: "SSH keys" },
    ],
  },
  { label: "Advanced", items: [{ href: "/contexts", label: "Contexts" }] },
]

const ALIASES = ["/secrets", "/env"]

function under(path: string, href: string): boolean {
  return path === href || path.startsWith(`${href}/`)
}

export function isSettingsPath(path: string): boolean {
  return [
    ...GROUPS.flatMap((group) => group.items.map((item) => item.href)),
    ...ALIASES,
  ].some((href) => under(path, href))
}
</script>

<script lang="ts">
import { location } from "$lib/router.js"

function active(href: string): boolean {
  if (href === "/variables" && ALIASES.includes($location)) return true
  return under($location, href)
}
</script>

<nav aria-label="Settings" class="w-44 shrink-0 space-y-4 overflow-y-auto">
  {#each GROUPS as group (group.label)}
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
  {/each}
</nav>
