<script lang="ts">
import { Button } from "$lib/components/ui/button/index.js"
import { Input } from "$lib/components/ui/input/index.js"
import { openDirectoryDialog } from "$lib/ipc/commands.js"
import { invoke } from "$lib/ipc/bridge.js"
import {
  type EvidenceBundleResult,
  type EvidenceDiscovery,
  type EvidenceRequest,
  type EvidenceResult,
  isFullEvidenceCommit,
} from "$shared/evidence.js"
import { onDestroy } from "svelte"

type Discovery =
  | { status: "idle" | "loading" | "error" }
  | { status: "ready"; goalIds: string[] }

let repository = $state("")
let goalId = $state("")
let commit = $state("")
let result = $state<EvidenceResult | undefined>()
let error = $state(false)
let loading = $state(false)
let picking = $state(false)
let pickerError = $state(false)
let discovery = $state<Discovery>({ status: "idle" })
let saving = $state(false)
let bundlePath = $state("")
let bundleError = $state<"failed" | "shallow">()
let canSave = $derived(
  result?.status === "delivered" && isFullEvidenceCommit(commit),
)
let generation = 0
let repositoryGeneration = 0

onDestroy(() => {
  repositoryGeneration++
  invalidateVerification()
})

function invalidateVerification() {
  generation++
  void invoke("evidence_clear").catch(() => {})
}

function clear() {
  invalidateVerification()
  result = undefined
  error = false
  loading = false
  bundlePath = ""
  bundleError = undefined
}

async function saveBundle() {
  if (!canSave || saving || picking) return
  const current = generation
  saving = true
  bundlePath = ""
  bundleError = undefined
  try {
    const reply = await invoke<EvidenceBundleResult>("evidence_bundle", {
      repository,
      goalId,
      commit,
    })
    if (generation !== current) return
    if (reply.status === "saved") bundlePath = reply.path
    if (reply.status === "shallow") bundleError = "shallow"
  } catch {
    if (generation === current) bundleError = "failed"
  } finally {
    saving = false
  }
}

async function chooseRepository() {
  if (picking) return
  const before = repositoryGeneration
  picking = true
  pickerError = false
  const selected = await openDirectoryDialog().catch(() => {
    pickerError = true
    return null
  })
  picking = false
  if (selected === null || before !== repositoryGeneration) return

  const current = ++repositoryGeneration
  repository = selected
  goalId = ""
  commit = ""
  clear()
  discovery = { status: "loading" }
  try {
    const { goalIds } = await invoke<EvidenceDiscovery>("evidence_discover", {
      repository: selected,
    })
    if (current === repositoryGeneration)
      discovery = { status: "ready", goalIds }
  } catch {
    if (current === repositoryGeneration) discovery = { status: "error" }
  }
}

function selectGoal(event: Event & { currentTarget: HTMLSelectElement }) {
  goalId = event.currentTarget.value
  clear()
}

async function verify(event: SubmitEvent) {
  event.preventDefault()
  if (!repository || !goalId || loading) return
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

<div class="mx-auto w-full max-w-3xl space-y-4 p-4 sm:p-6">
  <header>
    <h1 class="text-2xl font-semibold">Verify delivery evidence</h1>
    <p class="mt-1 text-sm text-muted-foreground">Check saved evidence in a local Git repository without fetching or running project commands.</p>
  </header>
  <form class="space-y-4" aria-label="Evidence verification" onsubmit={verify}>
    <div class="space-y-3 rounded-lg border bg-muted/20 p-3">
      <div class="flex flex-wrap items-center gap-2">
        <Button type="button" variant="outline" class="h-8" aria-disabled={picking} onclick={chooseRepository}>Choose repository</Button>
        <p class="min-w-0 break-all text-sm text-muted-foreground">{repository || "No repository selected"}</p>
      </div>
      {#if pickerError}<p role="alert" class="text-sm text-destructive">Could not open the repository picker.</p>{/if}
      <div role="status" class="text-sm text-muted-foreground">
        {#if discovery.status === "loading"}Looking for local evidence&hellip;
        {:else if discovery.status === "error"}Could not list local evidence. You can still enter a goal ID.
        {:else if discovery.status === "ready"}
          {#if discovery.goalIds.length === 0}No saved evidence refs found. You can still enter a goal ID.
          {:else}{discovery.goalIds.length} {discovery.goalIds.length === 1 ? "goal" : "goals"} with saved evidence
          {/if}
        {/if}
      </div>
      {#if discovery.status === "ready" && discovery.goalIds.length}
        <label class="flex flex-wrap items-center gap-2 text-xs text-muted-foreground">
          Saved goal
          <select class="h-8 min-w-0 max-w-full rounded-md border bg-background px-2 text-sm text-foreground focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring" value={discovery.goalIds.includes(goalId) ? goalId : ""} onchange={selectGoal}>
            <option value="">Select a goal</option>
            {#each discovery.goalIds as id (id)}<option value={id}>{id}</option>{/each}
          </select>
        </label>
      {/if}
      <div class="grid gap-3 sm:grid-cols-2">
        <div class="space-y-1"><label for="evidence-goal" class="text-xs text-muted-foreground">Goal ID</label><Input id="evidence-goal" bind:value={goalId} oninput={clear} /></div>
        <div class="space-y-1"><label for="evidence-commit" class="text-xs text-muted-foreground">Required full commit (optional)</label><Input id="evidence-commit" bind:value={commit} oninput={clear} /></div>
      </div>
    </div>
    <Button type="submit" disabled={!repository || !goalId || loading}>{loading ? "Verifying…" : "Verify evidence"}</Button>
    <div aria-live="polite">
      {#if error}<p role="alert" class="text-sm text-destructive">Verification could not be completed. Check the inputs and CLI, then try again.</p>{/if}
      {#if result}
        <div class="space-y-2 break-words rounded-lg border bg-card p-3 text-sm">
          {#if result.status === "delivered"}<p class="font-semibold">Evidence matches · Delivered</p>
          {:else if result.status === "unmet"}<p class="font-semibold">Evidence matches · Delivery requirement not met</p>
          {:else}<p class="font-semibold">Evidence mismatch · Not verified</p>{/if}
          <p>Recorded outcome: {result.outcome}</p>
          {#each result.problems as problem}<p>{problem}</p>{/each}
          {#if canSave}
            <p id="bundle-privacy" class="text-muted-foreground">Git history, logs and images may be private. Check the bundle before sharing it.</p>
            <Button type="button" variant="outline" aria-describedby="bundle-privacy" disabled={saving || picking} onclick={saveBundle}>{saving ? "Saving…" : "Save private bundle"}</Button>
            {#if bundlePath}<p role="status" class="break-all">Saved private bundle to {bundlePath}</p>{/if}
            {#if bundleError === "shallow"}
              <p role="alert" class="text-destructive">This shallow clone lacks the history needed for a bundle. Run <code>git fetch --unshallow</code> in the repository, then try again.</p>
            {:else if bundleError}
              <p role="alert" class="text-destructive">Could not save the bundle. Verify the delivery again and choose a new file.</p>
            {/if}
          {/if}
        </div>
      {/if}
    </div>
  </form>
  <p class="text-xs text-muted-foreground">Matching evidence does not identify its author. Use refs from a source you trust.</p>
</div>
