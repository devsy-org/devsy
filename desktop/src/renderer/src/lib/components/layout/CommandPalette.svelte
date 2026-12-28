<script lang="ts">
import {
  GitCompareArrows,
  LayoutDashboard,
  Box,
  Plug,
  Server,
  KeyRound,
  Lock,
  Braces,
  Layers,
  Plus,
  Settings,
  SquareTerminal,
  Monitor,
  Play,
  Square,
} from "@lucide/svelte"
import { goto } from "$lib/router.js"
import { paletteOpen } from "$lib/stores/command-palette.js"
import { workspaceJobs, workspaces } from "$lib/stores/workspaces.js"
import {
  availableActions,
  openWorkspaceEditor,
  openWorkspaceTerminal,
  startWorkspace,
  stopWorkspace,
  type WorkspaceActions,
} from "$lib/utils/workspaceActions.js"
import type { Workspace } from "$lib/types/index.js"
import { preferredSshHost, workspaceLabel } from "$lib/utils/workspaceLabel.js"
import { providers } from "$lib/stores/providers.js"
import { machines } from "$lib/stores/machines.js"
import { secrets } from "$lib/stores/secrets.js"
import { envVars } from "$lib/stores/env.js"
import type { PaletteItem } from "$lib/stores/command-palette.js"
import * as Command from "$lib/components/ui/command/index.js"
import { paletteFilter } from "$lib/utils/paletteFilter.js"

// Using typeof to match the lucide icon component type
const CATEGORY_ICONS: Record<string, typeof LayoutDashboard> = {
  Navigation: LayoutDashboard,
  Workspaces: Box,
  Providers: Plug,
  Machines: Server,
  Secrets: Lock,
  "Environment Variables": Braces,
  "SSH Keys": KeyRound,
}

const NAV_ICONS: Record<string, typeof LayoutDashboard> = {
  "nav-dashboard": LayoutDashboard,
  "nav-workspaces": Box,
  "nav-new-workspace": Plus,
  "nav-providers": Plug,
  "nav-add-provider": Plus,
  "nav-machines": Server,
  "nav-contexts": Layers,
  "nav-secrets": Lock,
  "nav-env": Braces,
  "nav-terminals": SquareTerminal,
  "nav-ssh-keys": KeyRound,
  "nav-compare": GitCompareArrows,
  "nav-settings": Settings,
}

const ACTIONS: {
  key: keyof WorkspaceActions
  label: (name: string) => string
  icon: typeof LayoutDashboard
  run: (workspace: Workspace) => Promise<void>
}[] = [
  {
    key: "editor",
    label: (name) => `Open ${name} in editor`,
    icon: Monitor,
    run: openWorkspaceEditor,
  },
  {
    key: "terminal",
    label: (name) => `Open terminal in ${name}`,
    icon: SquareTerminal,
    run: openWorkspaceTerminal,
  },
  {
    key: "start",
    label: (name) => `Start ${name}`,
    icon: Play,
    run: startWorkspace,
  },
  {
    key: "stop",
    label: (name) => `Stop ${name}`,
    icon: Square,
    run: stopWorkspace,
  },
]

let query = $state("")

$effect(() => {
  if (!$paletteOpen) query = ""
})

let actionItems = $derived(
  $workspaces.flatMap((ws) => {
    const can = availableActions(ws, $workspaceJobs[ws.id])
    return ACTIONS.filter((action) => can[action.key]).map(
      (action): PaletteItem => ({
        id: `act-${action.key}-${ws.id}`,
        label: action.label(workspaceLabel(ws)),
        keywords: [ws.id],
        category: "Actions",
        icon: action.icon,
        action: () => void action.run(ws),
      }),
    )
  }),
)

// Build items list from navigation + dynamic resources
let allItems = $derived.by(() => {
  const items: PaletteItem[] = []

  for (const ws of $workspaces) {
    items.push({
      id: `ws-${ws.id}`,
      label: workspaceLabel(ws),
      description: [ws.provider?.name, ws.displayName ? ws.id : ""]
        .filter(Boolean)
        .join(" - "),
      keywords: [ws.id, preferredSshHost(ws)],
      category: "Workspaces",
      href: `/workspaces/${ws.id}`,
    })
  }

  if (query.trim()) items.push(...actionItems)

  items.push(
    {
      id: "nav-dashboard",
      label: "Inbox",
      description: "What needs you",
      category: "Navigation",
      href: "/",
    },
    {
      id: "nav-workspaces",
      label: "Workspaces",
      description: "View all workspaces",
      category: "Navigation",
      href: "/workspaces",
    },
    {
      id: "nav-new-workspace",
      label: "New Workspace",
      description: "Create a workspace",
      category: "Navigation",
      href: "/workspaces?create=true",
    },
    {
      id: "nav-providers",
      label: "Providers",
      description: "View all providers",
      category: "Navigation",
      href: "/providers",
    },
    {
      id: "nav-add-provider",
      label: "Add Provider",
      description: "Add a new provider",
      category: "Navigation",
      href: "/providers/add",
    },
    {
      id: "nav-machines",
      label: "Machines",
      description: "View all machines",
      category: "Navigation",
      href: "/machines",
    },
    {
      id: "nav-contexts",
      label: "Contexts",
      description: "Manage contexts",
      category: "Navigation",
      href: "/contexts",
    },
    {
      id: "nav-secrets",
      label: "Secrets",
      description: "Manage secrets",
      category: "Navigation",
      href: "/variables?tab=secrets",
    },
    {
      id: "nav-env",
      label: "Environment Variables",
      description: "Manage environment variables",
      category: "Navigation",
      href: "/variables?tab=env",
    },
    {
      id: "nav-terminals",
      label: "Terminals",
      description: "Terminal sessions",
      category: "Navigation",
      href: "/terminals",
    },
    {
      id: "nav-compare",
      label: "Compare agents",
      description: "Run several agents on one task",
      category: "Navigation",
      href: "/compare",
    },
    {
      id: "nav-ssh-keys",
      label: "SSH Keys",
      description: "Manage SSH keys",
      category: "Navigation",
      href: "/ssh-keys",
    },
    {
      id: "nav-settings",
      label: "Settings",
      description: "App settings",
      category: "Navigation",
      href: "/settings",
    },
  )

  for (const p of $providers) {
    items.push({
      id: `prov-${p.name}`,
      label: p.name,
      description: p.version ?? "",
      category: "Providers",
      href: `/providers/${p.name}`,
    })
  }

  for (const m of $machines) {
    items.push({
      id: `mach-${m.id}`,
      label: m.id,
      description: m.provider?.name ?? "",
      category: "Machines",
      href: `/machines/${m.id}`,
    })
  }

  for (const s of $secrets) {
    items.push({
      id: `secret-${s.context}-${s.name}`,
      label: s.name,
      description: "Secret",
      category: "Secrets",
      href: "/variables?tab=secrets",
    })
  }

  for (const e of $envVars) {
    items.push({
      id: `env-${e.context}-${e.name}`,
      label: e.name,
      description: "Environment variable",
      category: "Environment Variables",
      href: "/variables?tab=env",
    })
  }

  return items
})

// Group items by category
let grouped = $derived.by(() => {
  const groups: { category: string; items: PaletteItem[] }[] = []
  const seen = new Set<string>()
  for (const item of allItems) {
    const cat = item.category ?? ""
    if (!seen.has(cat)) {
      seen.add(cat)
      groups.push({ category: cat, items: [] })
    }
    const group = groups.find((g) => g.category === cat)
    if (group) group.items.push(item)
  }
  return groups
})

function selectItem(item: PaletteItem) {
  if (item.href) goto(item.href)
  if (item.action) item.action()
  paletteOpen.set(false)
}
</script>

<Command.Dialog bind:open={$paletteOpen} title="Command Palette" description="Search for a command to run..." filter={paletteFilter}>
  <Command.Input bind:value={query} placeholder="Search or run an action..." />
  <Command.List>
    <Command.Empty>No results found.</Command.Empty>
    {#each grouped as group}
      <Command.Group heading={group.category}>
        {#each group.items as item (item.id)}
          {@const Icon = item.icon ?? NAV_ICONS[item.id] ?? CATEGORY_ICONS[item.category ?? ""]}
          <Command.Item
            value="{item.label} {item.description ?? ''} {(item.keywords ?? []).join(' ')}"
            onSelect={() => selectItem(item)}
          >
            {#if Icon}
              <Icon class="h-4 w-4 shrink-0 text-muted-foreground" />
            {/if}
            <span class="min-w-0 flex-1 truncate font-medium">{item.label}</span>
            {#if item.description}
              <span class="max-w-56 truncate text-xs text-muted-foreground">{item.description}</span>
            {/if}
          </Command.Item>
        {/each}
      </Command.Group>
    {/each}
  </Command.List>
</Command.Dialog>
