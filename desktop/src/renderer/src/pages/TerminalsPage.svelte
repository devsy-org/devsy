<script lang="ts">
import {
  Plus,
  Terminal as TerminalIcon,
  Monitor,
  X,
  Search,
  AArrowDown,
  AArrowUp,
} from "@lucide/svelte"
import { terminalClose } from "$lib/ipc/terminal.js"
import {
  terminals,
  removeTerminal,
  renameTerminal,
  requestedTerminal,
} from "$lib/stores/terminals.js"
import {
  destroyTerminalInstance,
  getTerminalInstance,
} from "$lib/stores/terminal-instances.js"
import {
  changeTerminalFontSize,
  MAX_TERMINAL_FONT_SIZE,
  MIN_TERMINAL_FONT_SIZE,
  terminalFontSize,
} from "$lib/stores/terminal-font.js"
import { terminalShortcutLabel } from "$lib/utils/terminal-shortcuts.js"
import {
  launchTerminal,
  terminalLaunching,
} from "$lib/stores/terminal-destinations.js"
import type { WorkspaceDestination } from "$shared/terminal-destination.js"
import TerminalComponent from "$lib/components/terminal/Terminal.svelte"
import TerminalDestinations from "$lib/components/terminal/TerminalDestinations.svelte"
import { Button } from "$lib/components/ui/button/index.js"
import * as Dialog from "$lib/components/ui/dialog/index.js"
import { Separator } from "$lib/components/ui/separator/index.js"
import { toasts } from "$lib/stores/toasts.js"
import { onMount } from "svelte"

let activeSessionId: string | undefined = $state()
let renamingId: string | undefined = $state()
let renameValue = $state("")
let chooserOpen = $state(false)
let launchedFromChooser = false
const activeSession = $derived(
  $terminals.find(({ id }) => id === activeSessionId),
)

function startRename(id: string, currentLabel: string) {
  renamingId = id
  renameValue = currentLabel
}

function commitRename() {
  if (renamingId && renameValue.trim()) {
    renameTerminal(renamingId, renameValue.trim())
  }
  renamingId = undefined
}

onMount(() => {
  if (!activeSessionId && $terminals.length > 0) {
    activeSessionId = $terminals.at(-1)?.id
  }
})

$effect(() => {
  if (!$requestedTerminal) return
  activeSessionId = $requestedTerminal
  requestedTerminal.set(undefined)
})

async function openDestination(destination?: WorkspaceDestination) {
  const previous = activeSessionId
  const id = await launchTerminal(destination)
  if (!id) return
  launchedFromChooser = chooserOpen
  chooserOpen = false
  if (previous === activeSessionId) activeSessionId = id
}

async function closeSession(id: string) {
  const idx = $terminals.findIndex((t) => t.id === id)
  try {
    await terminalClose(id)
  } catch {
    // session may already be gone
  }
  destroyTerminalInstance(id)
  removeTerminal(id)
  if (activeSessionId === id) {
    const remaining = $terminals
    activeSessionId =
      remaining.length > 0
        ? remaining[Math.min(idx, remaining.length - 1)].id
        : undefined
  }
}

function resizeText(delta: number) {
  changeTerminalFontSize(delta)
  if (activeSessionId) getTerminalInstance(activeSessionId)?.term.focus()
}

function handleExit(id: string, exitCode?: number) {
  if (exitCode === -1)
    toasts.error(
      "The connection failed. The workspace may not be running or its SSH server is not available.",
    )
  const idx = $terminals.findIndex((t) => t.id === id)
  if (idx === -1) return
  destroyTerminalInstance(id)
  removeTerminal(id)
  if (activeSessionId === id) {
    const remaining = $terminals
    activeSessionId =
      remaining.length > 0
        ? remaining[Math.min(idx, remaining.length - 1)].id
        : undefined
  }
}
</script>

<div class="flex min-h-0 flex-1 flex-col">
  {#if $terminals.length > 0}
  <h1 class="sr-only">Terminals</h1>
  <!-- Tab bar -->
  <div class="flex items-center gap-1 border-b bg-muted/30 px-2">
    <!-- Tabs -->
    <div class="flex min-w-0 flex-1 items-center gap-0.5 overflow-x-auto py-1.5">
      {#each $terminals as session (session.id)}
        <!-- svelte-ignore a11y_no_static_element_interactions -->
        <div
          class="group/tab flex max-w-48 cursor-pointer items-center gap-1.5 rounded-md px-3 py-1.5 text-sm transition-colors {activeSessionId === session.id
            ? 'bg-background text-foreground shadow-sm border'
            : 'text-muted-foreground hover:bg-background/60 hover:text-foreground'}"
          role="tab"
          tabindex="0"
          aria-selected={activeSessionId === session.id}
          onclick={() => (activeSessionId = session.id)}
          ondblclick={() => startRename(session.id, session.label)}
          onkeydown={(e) => { if (e.key === "Enter" || e.key === " ") activeSessionId = session.id }}
        >
          {#if session.type === "ssh"}
            <Monitor class="h-3.5 w-3.5 shrink-0" />
          {:else}
            <TerminalIcon class="h-3.5 w-3.5 shrink-0" />
          {/if}

          {#if renamingId === session.id}
            <!-- svelte-ignore a11y_autofocus -->
            <input
              class="w-20 rounded border bg-background px-1 text-xs"
              bind:value={renameValue}
              autofocus
              onblur={commitRename}
              onkeydown={(e) => {
                if (e.key === "Enter") commitRename()
                if (e.key === "Escape") { renamingId = undefined }
              }}
              onclick={(e) => e.stopPropagation()}
            />
          {:else}
            <span class="truncate">{session.label}</span>
          {/if}

          <button
            type="button"
            class="ml-auto shrink-0 rounded p-0.5 opacity-0 transition-opacity hover:bg-muted group-hover/tab:opacity-60 hover:!opacity-100 focus-visible:!opacity-100"
            title="Close"
            aria-label="Close {session.label}"
            onclick={(e) => { e.stopPropagation(); closeSession(session.id) }}
          >
            <X class="h-3 w-3" />
          </button>
        </div>
      {/each}
    </div>

    <Separator orientation="vertical" class="mx-1 h-5" />

    <!-- Actions -->
    <div class="flex shrink-0 items-center gap-0.5">
      {#if $terminals.length > 0}
        <Button variant="ghost" size="icon-sm" onclick={() => activeSessionId && getTerminalInstance(activeSessionId)?.openSearch?.()} title="Find in output ({terminalShortcutLabel('find')})" aria-label="Find in output">
          <Search class="h-4 w-4" />
        </Button>
        <Button variant="ghost" size="icon-sm" onclick={() => resizeText(-1)} disabled={$terminalFontSize <= MIN_TERMINAL_FONT_SIZE} title="Smaller text ({terminalShortcutLabel('font-smaller')})" aria-label="Smaller text">
          <AArrowDown class="h-4 w-4" />
        </Button>
        <Button variant="ghost" size="icon-sm" onclick={() => resizeText(1)} disabled={$terminalFontSize >= MAX_TERMINAL_FONT_SIZE} title="Larger text ({terminalShortcutLabel('font-larger')})" aria-label="Larger text">
          <AArrowUp class="h-4 w-4" />
        </Button>
        <Separator orientation="vertical" class="mx-1 h-5" />
      {/if}

      <Dialog.Root bind:open={chooserOpen} onOpenChange={(open) => { if (open) launchedFromChooser = false }}>
        <Dialog.Trigger>
          {#snippet child({ props })}
            <Button {...props} variant="ghost" size="icon-sm" title="New terminal" aria-label="New terminal" disabled={$terminalLaunching}>
              <Plus class="h-4 w-4" />
            </Button>
          {/snippet}
        </Dialog.Trigger>
        <Dialog.Content class="flex max-h-[85vh] flex-col overflow-y-auto sm:max-w-md" onCloseAutoFocus={(event) => { if (launchedFromChooser) event.preventDefault() }}>
          <Dialog.Title>New terminal</Dialog.Title>
          <Dialog.Description>Choose where to open a terminal.</Dialog.Description>
          <TerminalDestinations onLaunch={openDestination} />
        </Dialog.Content>
      </Dialog.Root>
    </div>
  </div>

    {#if activeSession}
      <div class="wrap-anywhere px-3 pt-2 text-xs text-muted-foreground" role="group" aria-label="Active destination">
        {#if activeSession.type === "shell"}
          Local shell · This computer
        {:else}
          Workspace: {activeSession.destination?.label ?? activeSession.workspaceId}{#if activeSession.destination}{" · "}{activeSession.destination.id} · {activeSession.destination.provider ?? "Unknown provider"} · {activeSession.destination.context}{/if}
        {/if}
      </div>
    {/if}
    <div class="relative min-h-0 flex-1 m-2 rounded-lg border border-border overflow-hidden">
      {#each $terminals as session (session.id)}
        <div class="absolute inset-0" class:hidden={session.id !== activeSessionId}>
          <TerminalComponent sessionId={session.id} active={session.id === activeSessionId} onExit={(exitCode) => handleExit(session.id, exitCode)} onGpgForwardFailed={(reason) => toasts.error(`GPG agent forwarding is unavailable for ${session.label}: ${reason}. The terminal will continue without GPG signing.`)} />
        </div>
      {/each}
    </div>
  {:else}
    <div class="min-h-0 flex-1 overflow-y-auto px-4 py-6 sm:px-8">
      <div class="mx-auto grid w-full max-w-lg gap-4">
        <div>
          <h1 class="text-xl font-semibold">Terminals</h1>
          <p class="mt-1 text-sm text-muted-foreground">No active terminals. Choose where to open one.</p>
        </div>
        <TerminalDestinations onLaunch={openDestination} />
      </div>
    </div>
  {/if}
</div>
