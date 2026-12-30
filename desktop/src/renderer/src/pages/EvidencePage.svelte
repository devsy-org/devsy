<script lang="ts">
import { Button } from "$lib/components/ui/button/index.js"
import { Input } from "$lib/components/ui/input/index.js"
import { openDirectoryDialog } from "$lib/ipc/commands.js"
import { invoke } from "$lib/ipc/bridge.js"
import type { EvidenceRequest, EvidenceResult } from "$shared/evidence.js"

let repository = $state("")
let goalId = $state("")
let commit = $state("")
let result = $state<EvidenceResult | undefined>()
let error = $state(false)
let loading = $state(false)
let generation = 0

function clear() {
  generation++
  result = undefined
  error = false
  loading = false
}

async function chooseRepository() {
  const selected = await openDirectoryDialog()
  if (selected !== null) {
    repository = selected
    clear()
  }
}

async function verify() {
  clear()
  const current = generation
  const request: EvidenceRequest = { repository, goalId, commit }
  loading = true
  try {
    const reply = await invoke<EvidenceResult>("evidence_verify", {
      ...request,
    })
    if (generation === current) result = reply
  } catch {
    if (generation === current) error = true
  } finally {
    if (generation === current) loading = false
  }
}
</script>

<div class="mx-auto max-w-3xl space-y-6 p-6">
  <div><h1 class="text-2xl font-semibold">Verify delivery evidence</h1><p class="mt-2 text-sm text-muted-foreground">Check a local Git evidence ref without running project commands or fetching from a remote.</p></div>
  <section class="space-y-4 rounded-xl border p-5" aria-label="Evidence verification">
    <div class="space-y-2"><span class="text-sm font-medium">Repository</span><div class="flex items-center gap-3"><Button variant="outline" onclick={chooseRepository}>Choose repository</Button><span class="break-all text-sm">{repository || "No repository selected"}</span></div></div>
    <div class="space-y-2"><label for="evidence-goal" class="text-sm font-medium">Goal ID</label><Input id="evidence-goal" bind:value={goalId} oninput={clear} /></div>
    <div class="space-y-2"><label for="evidence-commit" class="text-sm font-medium">Required full commit (optional)</label><Input id="evidence-commit" bind:value={commit} oninput={clear} /></div>
    <Button onclick={verify} disabled={!repository || !goalId || loading}>{loading ? "Verifying…" : "Verify evidence"}</Button>
    {#if error}<p role="alert" class="text-sm text-destructive">Verification could not be completed. Check the inputs and CLI, then try again.</p>{/if}
    {#if result}
      <div aria-live="polite" class="space-y-2 rounded-lg border p-4 text-sm">
        {#if result.status === "delivered"}<p class="font-semibold">Evidence matches · Delivered</p>
        {:else if result.status === "unmet"}<p class="font-semibold">Evidence matches · Delivery requirement not met</p>
        {:else}<p class="font-semibold">Evidence mismatch · Not verified</p>{/if}
        <p>Recorded outcome: {result.outcome}</p>
        {#each result.problems as problem}<p>{problem}</p>{/each}
      </div>
    {/if}
  </section>
  <p class="text-xs text-muted-foreground">Matching evidence does not identify its author. Use refs from a source you trust.</p>
</div>
