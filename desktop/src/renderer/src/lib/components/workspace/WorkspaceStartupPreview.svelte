<script lang="ts">
import { Button } from "$lib/components/ui/button/index.js"
import { workspaceStartupPlan } from "$lib/ipc/commands.js"
import type { StartupPlan } from "$shared/startup-plan.js"

let {
  folder,
  config,
  available,
}: { folder: string; config?: string; available: boolean } = $props()
let plan = $state<StartupPlan | undefined>()
let loading = $state(false)
let error = $state(false)

async function preview() {
  loading = true
  error = false
  plan = undefined
  try {
    plan = await workspaceStartupPlan({ folder, config })
  } catch {
    error = true
  } finally {
    loading = false
  }
}
</script>

<section aria-label="Startup preview" class="rounded-xl border bg-muted/20 p-4 space-y-3">
  <div class="flex flex-wrap items-start justify-between gap-3">
    <div>
      <h3 class="text-sm font-semibold">Preview startup</h3>
      <p class="mt-1 text-xs text-muted-foreground">Review the local configuration before creating a workspace. No lifecycle commands run.</p>
    </div>
    <Button type="button" variant="outline" size="sm" onclick={preview} disabled={!available || loading}>
      {loading ? "Preparing preview…" : "Preview startup"}
    </Button>
  </div>
  {#if !available}
    <p class="text-xs text-muted-foreground">Choose a local folder and auto-detect or a config file path to preview.</p>
  {/if}
  {#if error}
    <p role="alert" class="text-sm text-destructive">Preview unavailable. Check the selected configuration or update your CLI. You can still create the workspace.</p>
  {/if}
  {#if plan}
    <div class="space-y-4 text-sm" aria-live="polite">
      <p class="text-xs text-muted-foreground">Declared configuration only. Features and image metadata may add startup behavior.</p>
      <div class="grid gap-3 sm:grid-cols-2">
        <div class="rounded-lg border bg-background p-3">
          <h4 class="font-medium">Source &amp; resources</h4>
          <p class="mt-1 text-muted-foreground">Source: {plan.source}</p>
          <p class="text-muted-foreground">CPU: {plan.hostRequirements.cpus ?? "Not specified"} · Memory: {plan.hostRequirements.memory ?? "Not specified"}</p>
          <p class="text-muted-foreground">Storage: {plan.hostRequirements.storage ?? "Not specified"} · GPU: {plan.hostRequirements.gpu ?? "Not specified"}</p>
        </div>
        <div class="rounded-lg border bg-background p-3">
          <h4 class="font-medium">Requested access</h4>
          <p class="mt-1 text-muted-foreground">Privileged: {plan.privileged ? "Yes" : "No"}</p>
          <p class="text-muted-foreground">Capabilities: {plan.capabilities.join(", ") || "None declared"}</p>
          <p class="text-muted-foreground">Mount types: {plan.mountKinds.join(", ") || "None declared"}</p>
          <p class="text-muted-foreground">Other access: {plan.otherAccessDeclared ? "Declared" : "None declared"}</p>
        </div>
      </div>
      <div>
        <h4 class="font-medium">Startup timeline</h4>
        <p class="mt-1 text-xs text-muted-foreground">Wait for: {plan.waitFor}. Command contents are not shown.</p>
        <div class="mt-2 grid gap-3 sm:grid-cols-2">
          {#each [{ label: "Before connection", before: true }, { label: "After connection", before: false }] as phase (phase.label)}
            <section class="rounded-lg border bg-background p-3" aria-label={phase.label}>
              <h5 class="text-xs font-semibold">{phase.label}</h5>
              <ol class="mt-2 divide-y">
                {#each plan.lifecycle.filter((step) => step.beforeConnection === phase.before) as step (step.name)}
                  <li class="py-2 text-xs">
                    <span class="font-medium">{step.name}</span>
                    <span class="block text-muted-foreground">{step.location} · {step.declared ? "Declared" : "Not declared"}</span>
                  </li>
                {/each}
              </ol>
            </section>
          {/each}
        </div>
      </div>
    </div>
  {/if}
</section>
