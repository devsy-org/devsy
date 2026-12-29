<script lang="ts">
import {
  Box,
  Boxes,
  Inbox,
  Search,
  Settings,
  SquareTerminal,
} from "@lucide/svelte"
import { showPools } from "$lib/utils/pools.js"
import AppLogo from "$lib/components/layout/AppLogo.svelte"
import { location } from "$lib/router.js"
import * as Sidebar from "$lib/components/ui/sidebar/index.js"
import { userWorkspaces as workspaces } from "$lib/stores/comparisons.js"
import { inboxCount } from "$lib/stores/inbox.js"
import { isSettingsPath } from "$lib/components/layout/SettingsNav.svelte"
import { togglePalette } from "$lib/stores/command-palette.js"
import { routeShortcutLabel, shortcutLabel } from "$lib/utils/app-shortcuts.js"
import { type Component, untrack } from "svelte"

let { terminalCount = 0 }: { terminalCount?: number } = $props()

const sidebar = Sidebar.useSidebar()

$effect(() => {
  void $location
  untrack(() => sidebar.setOpenMobile(false))
})

function openSearch() {
  sidebar.setOpenMobile(false)
  togglePalette()
}

interface NavItem {
  href: string
  label: string
  icon: Component
  badge?: number
}

let nav: NavItem[] = $derived([
  {
    href: "/",
    label: "Inbox",
    icon: Inbox,
    badge: $inboxCount,
  },
  {
    href: "/workspaces",
    label: "Workspaces",
    icon: Box,
    badge: $workspaces.length,
  },
  {
    href: "/terminals",
    label: "Terminals",
    icon: SquareTerminal,
    badge: terminalCount,
  },
  ...(showPools ? [{ href: "/pools", label: "Pools", icon: Boxes }] : []),
])

function isActive(href: string): boolean {
  return href === "/" ? $location === "/" : $location.startsWith(href)
}
</script>

<Sidebar.Root collapsible="icon">
  <Sidebar.Header>
    <Sidebar.Menu>
      <Sidebar.MenuItem>
        <Sidebar.MenuButton size="lg" class="pointer-events-none">
          <div class="flex aspect-square size-8 items-center justify-center overflow-hidden rounded-lg">
            <AppLogo class="size-full" />
          </div>
          <div class="grid flex-1 text-left text-sm leading-tight">
            <span class="truncate font-semibold">Devsy</span>
            <span class="truncate text-xs text-muted-foreground">Desktop</span>
          </div>
        </Sidebar.MenuButton>
      </Sidebar.MenuItem>
    </Sidebar.Menu>
  </Sidebar.Header>

  <Sidebar.Content>
    <nav aria-label="Main">
    <Sidebar.Group>
      <Sidebar.GroupContent>
        <Sidebar.Menu>
          {#each nav as item (item.href)}
            {@const Icon = item.icon}
            <Sidebar.MenuItem>
              <Sidebar.MenuButton isActive={isActive(item.href)} tooltipContent={item.label}>
                {#snippet child({ props })}
                  <a href="#/{item.href === '/' ? '' : item.href.slice(1)}" {...props} aria-current={isActive(item.href) ? "page" : undefined}>
                    <Icon />
                    <span>{item.label}</span>
                    {#if item.badge != null && item.badge > 0}
                      <span data-sidebar="menu-badge" class="ml-auto rounded-md bg-sidebar-accent px-1.5 text-xs font-medium tabular-nums text-sidebar-accent-foreground group-data-[collapsible=icon]:hidden">{item.badge}</span>
                    {/if}
                    {#if routeShortcutLabel(item.href)}
                      <kbd class="{item.badge ? '' : 'ml-auto '}text-[10px] text-muted-foreground font-mono group-data-[collapsible=icon]:hidden">{routeShortcutLabel(item.href)}</kbd>
                    {/if}
                  </a>
                {/snippet}
              </Sidebar.MenuButton>
            </Sidebar.MenuItem>
          {/each}
        </Sidebar.Menu>
      </Sidebar.GroupContent>
    </Sidebar.Group>
    </nav>
  </Sidebar.Content>

  <Sidebar.Footer>
    <nav aria-label="App">
    <Sidebar.Menu>
      <Sidebar.MenuItem>
        <Sidebar.MenuButton isActive={isSettingsPath($location)} tooltipContent="Settings">
          {#snippet child({ props })}
            <a href="#/settings" {...props} aria-current={isSettingsPath($location) ? "page" : undefined}>
              <Settings />
              <span>Settings</span>
              <kbd class="ml-auto text-[10px] text-muted-foreground font-mono group-data-[collapsible=icon]:hidden">{routeShortcutLabel("/settings")}</kbd>
            </a>
          {/snippet}
        </Sidebar.MenuButton>
      </Sidebar.MenuItem>
      <Sidebar.MenuItem>
        <Sidebar.MenuButton tooltipContent="Search ({shortcutLabel("k")})" onclick={openSearch}>
          <Search />
          <span>Search</span>
          <kbd class="ml-auto rounded border bg-muted px-1.5 py-0.5 text-xs font-mono group-data-[collapsible=icon]:hidden">{shortcutLabel("k")}</kbd>
        </Sidebar.MenuButton>
      </Sidebar.MenuItem>
    </Sidebar.Menu>
    </nav>
  </Sidebar.Footer>

  <Sidebar.Rail />
</Sidebar.Root>
