<script lang="ts">
import type { Snippet } from "svelte"
import type { ComparePlan, CompareStartRequest } from "$shared/compare.js"

interface Props {
  request: CompareStartRequest
  candidateCount: number
  plan?: ComparePlan
  error?: string
  previewing: boolean
  children: Snippet
}

let { request, candidateCount, plan, error, previewing, children }: Props =
  $props()
let overrides = $derived(
  Object.values(request.candidateProviders ?? {}).filter(
    (name) => name !== request.provider,
  ).length,
)
let previewRegion = $state<HTMLDivElement>()

$effect(() => {
  if (
    (plan || error) &&
    previewRegion &&
    document.activeElement?.getAttribute("aria-controls") === previewRegion.id
  )
    previewRegion.scrollIntoView({ block: "nearest" })
})
</script>

<section class="space-y-2 rounded-lg border bg-muted/30 p-3" aria-labelledby="compare-launch-summary">
  <h2 class="text-sm font-semibold" id="compare-launch-summary">Launch summary</h2>
  <dl class="flex flex-wrap gap-x-5 gap-y-1 text-sm [overflow-wrap:anywhere]">
    <div><dt class="inline text-muted-foreground">Workspaces:</dt> <dd class="inline font-medium">{candidateCount}</dd></div>
    <div><dt class="inline text-muted-foreground">Provider:</dt> <dd class="inline font-medium">{request.provider || "Not selected"}{overrides ? ` (${overrides} reassigned)` : ""}</dd></div>
    <div><dt class="inline text-muted-foreground">Tests:</dt> <dd class="inline font-medium">{request.testCommand ? "On each candidate" : "None"}</dd></div>
    <div><dt class="inline text-muted-foreground">Profile:</dt> <dd class="inline font-medium">{request.context}</dd></div>
  </dl>
  <p class="text-xs text-muted-foreground">Preview is optional. It checks placement without starting workspaces or agents.</p>
  <div class="flex flex-wrap items-center gap-2">
    {@render children()}
  </div>
  <div bind:this={previewRegion} id="compare-workspace-preview" class="space-y-2 text-sm">
    <div role="status" class="empty:hidden">
      {#if previewing}
        Checking workspace placement…
      {:else if plan}
        <h3 class="font-semibold">Workspace preview</h3>
        <p class="text-muted-foreground">Up to {plan.parallel} at once. {plan.hasTests ? "Tests requested." : "No tests requested."}</p>
      {/if}
    </div>
    {#if error}
      <p role="alert" class="whitespace-pre-line font-medium text-destructive [overflow-wrap:anywhere]">{error}</p>
    {/if}
    {#if plan}
      <ul class="max-h-44 space-y-1 overflow-y-auto rounded-md border bg-background p-2 focus-visible:outline-ring" aria-label="Planned workspaces">
        {#each plan.candidates as target (target.id)}
          <li class="flex flex-wrap items-baseline gap-x-2 rounded bg-muted/30 px-2 py-1 [overflow-wrap:anywhere]">
            <strong>{target.id}</strong>
            <span class="text-muted-foreground">on {target.provider}</span>
            <code class="min-w-0 text-xs">{target.workspace}</code>
          </li>
        {/each}
      </ul>
    {/if}
  </div>
</section>
