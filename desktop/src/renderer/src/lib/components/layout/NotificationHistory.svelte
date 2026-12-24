<script lang="ts">
import { Bell, CircleCheck, CircleX, Info, Trash2, X } from "@lucide/svelte"
import { Button } from "$lib/components/ui/button/index.js"
import * as DropdownMenu from "$lib/components/ui/dropdown-menu/index.js"
import { notificationHistory } from "$lib/stores/toasts.js"
import { timeAgoMs } from "$lib/utils/time.js"

const unreadCount = notificationHistory.unreadCount
</script>

<DropdownMenu.Root>
  <DropdownMenu.Trigger>
    {#snippet child({ props })}
      <Button
        variant="ghost"
        size="sm"
        class="relative"
        aria-label={$unreadCount > 0
          ? `Notifications (${$unreadCount} unread)`
          : "Notifications"}
        {...props}
      >
        <Bell class="h-4 w-4" />
        {#if $unreadCount > 0}
          <span class="absolute -top-0.5 -right-0.5 flex h-4 w-4 items-center justify-center rounded-full bg-destructive text-[10px] font-bold text-destructive-foreground" aria-hidden="true">
            {$unreadCount > 9 ? "9+" : $unreadCount}
          </span>
        {/if}
      </Button>
    {/snippet}
  </DropdownMenu.Trigger>

  <DropdownMenu.Content align="end" class="w-80">
    <div class="flex items-center justify-between px-2 py-1.5">
      <DropdownMenu.Label class="text-sm font-semibold">Notifications</DropdownMenu.Label>
      {#if $notificationHistory.length > 0}
        <Button variant="ghost" size="icon-xs" aria-label="Clear all notifications" title="Clear all" onclick={() => notificationHistory.clear()}>
          <Trash2 class="h-3 w-3" />
        </Button>
      {/if}
    </div>
    <DropdownMenu.Separator />

    {#if $notificationHistory.length === 0}
      <div class="px-3 py-6 text-center text-sm text-muted-foreground">
        No notifications yet
      </div>
    {:else}
      <div class="max-h-80 overflow-y-auto">
        {#each $notificationHistory as item (item.id)}
          <div class="group/item flex items-start gap-2 px-3 py-2.5">
            {#if item.variant === "success"}
              <CircleCheck class="mt-0.5 h-4 w-4 shrink-0 text-green-500" />
            {:else if item.variant === "error"}
              <CircleX class="mt-0.5 h-4 w-4 shrink-0 text-destructive" />
            {:else}
              <Info class="mt-0.5 h-4 w-4 shrink-0 text-muted-foreground" />
            {/if}
            <div class="min-w-0 flex-1">
              <p class="line-clamp-4 text-sm break-words {item.variant === 'error' ? 'text-destructive' : ''}" title={item.message}>{item.message}</p>
              <p class="text-xs text-muted-foreground">{timeAgoMs(item.timestamp)}</p>
            </div>
            <button
              type="button"
              class="mt-0.5 shrink-0 rounded p-0.5 opacity-0 transition-opacity hover:bg-muted group-hover/item:opacity-60 hover:!opacity-100 focus-visible:opacity-100"
              title="Dismiss"
              aria-label="Dismiss notification"
              onclick={() => notificationHistory.remove(item.id)}
            >
              <X class="h-3 w-3" />
            </button>
          </div>
        {/each}
      </div>
    {/if}
  </DropdownMenu.Content>
</DropdownMenu.Root>
