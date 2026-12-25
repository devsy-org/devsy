<script lang="ts">
import type { FriendlyError } from "$shared/friendly-error.js"

let { error }: { error: FriendlyError } = $props()
</script>

<div data-slot="error-summary" class="min-w-0 max-w-full space-y-1 text-sm [overflow-wrap:anywhere]">
  <p class="font-medium text-destructive">{error.summary}</p>
  {#if error.next}<p class="text-foreground">{error.next}</p>{/if}
  {#if error.details}
    <details class="text-muted-foreground">
      <summary class="w-fit cursor-pointer text-xs underline-offset-2 hover:underline">Details</summary>
      <p class="mt-1 max-h-40 overflow-auto whitespace-pre-wrap rounded-md border bg-muted/40 p-2 font-mono text-xs">{error.details}</p>
    </details>
  {/if}
</div>
