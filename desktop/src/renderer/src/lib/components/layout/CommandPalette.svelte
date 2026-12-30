<script lang="ts">
import {
  GitCompareArrows,
  ClipboardCheck,
  LayoutDashboard,
  Box,
  Boxes,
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
import { showPools } from "$lib/utils/pools.js"
import { paletteOpen } from "$lib/stores/command-palette.js"
import { agentTasks } from "$lib/stores/agent-tasks.js"
import { activeContext } from "$lib/stores/contexts.js"
import { inboxItems } from "$lib/stores/inbox.js"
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
import { routeShortcutLabel } from "$lib/utils/app-shortcuts.js"
import { newWorkspaceRoute } from "$shared/app-route.js"
import { DECISION_CATEGORY, paletteDecisions } from "./paletteDecisions.js"

const CATEGORY_ICONS: Record<string, typeof LayoutDashboard> = {
  [DECISION_CATEGORY]: ClipboardCheck,
  Workspaces: Box,
  Providers: Plug,
  Machines: Server,
  Secrets: Lock,
  "Environment variables": Braces,
  "SSH keys": KeyRound,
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
  "nav-pools": Boxes,
  "nav-ssh-keys": KeyRound,
  "nav-compare": GitCompareArrows,
  "nav-evidence": ClipboardCheck,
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

const RECENT_LIMIT = 5

function page(
  id: string,
  label: string,
  description: string,
  href: string,
  category = "Go to",
): PaletteItem {
  return { id: `nav-${id}`, label, description, href, category }
}

const CREATE_ITEMS = [
  page("new-workspace", "New workspace", "", newWorkspaceRoute(), "Create"),
  page("add-provider", "Add provider", "", "/providers/add", "Create"),
]

const PAGE_ITEMS = [
  page("dashboard", "Inbox", "What needs you", "/"),
  page(
    "evidence",
    "Verify",
    "Verify delivery evidence from a local Git ref",
    "/evidence",
  ),
  page("workspaces", "Workspaces", "", "/workspaces"),
  page("terminals", "Terminals", "", "/terminals"),
  ...(showPools
    ? [page("pools", "Pools", "Inspect local agent sessions", "/pools")]
    : []),
  page("compare", "Compare", "Compare agents working on one task", "/compare"),
  page("providers", "Providers", "", "/providers"),
  page("machines", "Machines", "", "/machines"),
  page("contexts", "Contexts", "", "/contexts"),
  page("secrets", "Secrets", "", "/variables?tab=secrets"),
  page("env", "Environment variables", "", "/variables?tab=env"),
  page("ssh-keys", "SSH keys", "", "/ssh-keys"),
  page("settings", "Settings", "", "/settings"),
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

let decisions = $derived(
  $paletteOpen
    ? paletteDecisions(
        $inboxItems,
        { active: $activeContext, tasks: $agentTasks.context },
        query,
      )
    : [],
)

let allItems = $derived.by(() => {
  const items: PaletteItem[] = [...decisions]

  const recent = [...$workspaces].sort(
    (a, b) => Date.parse(b.lastUsed ?? "") - Date.parse(a.lastUsed ?? "") || 0,
  )
  for (const ws of query.trim() ? recent : recent.slice(0, RECENT_LIMIT)) {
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

  items.push(...CREATE_ITEMS, ...PAGE_ITEMS)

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
      category: "Environment variables",
      href: "/variables?tab=env",
    })
  }

  return items
})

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
  if (item.category === DECISION_CATEGORY && !decisions.includes(item)) return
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
            <span class="min-w-0 flex-1 truncate font-medium" title={item.label}>{item.label}</span>
            {#if item.description}
              <span class="max-w-[45%] truncate text-xs text-muted-foreground" title={item.description}>{item.description}</span>
            {/if}
            {#if item.href && routeShortcutLabel(item.href)}
              <Command.Shortcut>{routeShortcutLabel(item.href)}</Command.Shortcut>
            {/if}
          </Command.Item>
        {/each}
      </Command.Group>
    {/each}
  </Command.List>
</Command.Dialog>
