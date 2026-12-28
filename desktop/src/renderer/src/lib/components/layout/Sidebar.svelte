<script lang="ts">
import { Box, Inbox, Search, Settings, SquareTerminal } from "@lucide/svelte"
import AppLogo from "$lib/components/layout/AppLogo.svelte"
import { location } from "$lib/router.js"
import * as Sidebar from "$lib/components/ui/sidebar/index.js"
import { userWorkspaces as workspaces } from "$lib/stores/comparisons.js"
import { inboxCount } from "$lib/stores/inbox.js"
import { isSettingsPath } from "$lib/components/layout/SettingsNav.svelte"
import { togglePalette } from "$lib/stores/command-palette.js"
import { type Component, untrack } from "svelte"

let { terminalCount = 0 }: { terminalCount?: number } = $props()

// Matches NAV_KEYS in App.svelte - maps shortcut number to route
const SHORTCUT_BY_HREF: Record<string, string> = {
  "/": "1",
  "/workspaces": "2",
  "/terminals": "3",
  "/settings": "0",
}

const sidebar = Sidebar.useSidebar()

$effect(() => {
  void $location
  untrack(() => sidebar.setOpenMobile(false))
})

function openSearch() {
  sidebar.setOpenMobile(false)
  togglePalette()
}

const isMac =
  typeof navigator !== "undefined" &&
  /Mac|iPod|iPhone|iPad/.test(navigator.platform)
const modKey = isMac ? "⌘" : "Ctrl+"

interface NavItem {
  href: string
  label: string
  icon: Component
  badge?: number
  shortcut?: string
}

let nav: NavItem[] = $derived([
  {
    href: "/",
    label: "Inbox",
    icon: Inbox,
    badge: $inboxCount,
    shortcut: SHORTCUT_BY_HREF["/"],
  },
  {
    href: "/workspaces",
    label: "Workspaces",
    icon: Box,
    badge: $workspaces.length,
    shortcut: SHORTCUT_BY_HREF["/workspaces"],
  },
  {
    href: "/terminals",
    label: "Terminals",
    icon: SquareTerminal,
    badge: terminalCount,
    shortcut: SHORTCUT_BY_HREF["/terminals"],
  },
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
                    {#if item.shortcut}
                      <kbd class="{item.badge ? '' : 'ml-auto '}text-[10px] text-muted-foreground font-mono group-data-[collapsible=icon]:hidden">{modKey}{item.shortcut}</kbd>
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
              <kbd class="ml-auto text-[10px] text-muted-foreground font-mono group-data-[collapsible=icon]:hidden">{modKey}{SHORTCUT_BY_HREF["/settings"]}</kbd>
            </a>
          {/snippet}
        </Sidebar.MenuButton>
      </Sidebar.MenuItem>
      <Sidebar.MenuItem>
        <Sidebar.MenuButton tooltipContent="Search ({modKey}K)" onclick={openSearch}>
          <Search />
          <span>Search</span>
          <kbd class="ml-auto rounded border bg-muted px-1.5 py-0.5 text-xs font-mono group-data-[collapsible=icon]:hidden">{modKey}K</kbd>
        </Sidebar.MenuButton>
      </Sidebar.MenuItem>
    </Sidebar.Menu>
    </nav>
  </Sidebar.Footer>

  <Sidebar.Rail />
</Sidebar.Root>
