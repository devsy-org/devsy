<script lang="ts">
import type { Snippet } from "svelte"

let {
  title,
  description,
  width = "wide",
  actions,
  children,
}: {
  title: string
  description?: string
  width?: "form" | "wide"
  actions?: Snippet
  children: Snippet
} = $props()
</script>

<div data-slot="page-layout" class="min-h-0 w-full flex-1 overflow-y-auto p-0.5">
  <div class="space-y-6 {width === 'form' ? 'max-w-3xl' : 'max-w-6xl'}">
    <header class="flex flex-wrap items-start justify-between gap-3">
      <div class="space-y-1">
        <h1 class="text-2xl font-bold tracking-tight">{title}</h1>
        {#if description}
          <p class="text-sm text-muted-foreground">{description}</p>
        {/if}
      </div>
      {@render actions?.()}
    </header>
    {@render children()}
  </div>
</div>
