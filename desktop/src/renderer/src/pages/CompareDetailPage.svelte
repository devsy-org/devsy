<script lang="ts">
import { onDestroy } from "svelte"
import {
  ArrowLeft,
  Check,
  GitBranch,
  Play,
  Square,
  Trash2,
  TriangleAlert,
} from "@lucide/svelte"
import { Button } from "$lib/components/ui/button/index.js"
import { Input } from "$lib/components/ui/input/index.js"
import { Spinner } from "$lib/components/ui/spinner/index.js"
import ConfirmDialog from "$lib/components/layout/ConfirmDialog.svelte"
import LoadError from "$lib/components/LoadError.svelte"
import CandidateState from "$lib/components/compare/CandidateState.svelte"
import DiffView from "$lib/components/compare/DiffView.svelte"
import {
  compareAnswer,
  compareCancel,
  compareCheck,
  compareDelete,
  compareDiff,
  compareKeep,
  compareLog,
  compareMatrix,
  compareResume,
  compareStatus,
} from "$lib/ipc/commands.js"
import { goto } from "$lib/router.js"
import { activeContext } from "$lib/stores/contexts.js"
import { providers } from "$lib/stores/providers.js"
import { toasts } from "$lib/stores/toasts.js"
import { workspaces as allWorkspaces } from "$lib/stores/workspaces.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import {
  type CompareCandidate,
  type CompareCheckResult,
  type CompareMatrixResult,
  type Comparison,
  MAX_COMPARE_PROVIDERS,
  candidateFinished,
  candidateResumable,
  comparisonSummary,
  presentCandidate,
} from "$shared/compare.js"

let { params = {} }: { params?: Record<string, string> } = $props()

let name = $derived(params.name ?? "")
let comparison = $state<Comparison>()
let loadError = $state("")
let timer: ReturnType<typeof setInterval> | undefined

let selected = $state("")
let against = $state("")
let diff = $state("")
let diffLoading = $state(false)
let diffError = $state("")
let diffSeq = 0
let loadSeq = 0
let reviewed = $state<{ candidate: string; tree: string }>()
let checkProvider = $state("")
let matrixMode = $state(false)
let matrixProviders = $state<string[]>([])
let checkCommand = $state("")
let checkResult = $state<CompareCheckResult | CompareMatrixResult>()
let checkError = $state("")
let checking = $state(false)
let checkingStatus = false
let checkSeq = 0
let initializedProviders = $derived(
  $providers.filter((provider) => provider.state?.initialized === true),
)
let checkReady = $derived(
  !checking &&
    !!checkCommand.trim() &&
    (matrixMode
      ? !!$activeContext && matrixProviders.length > 0
      : !!checkProvider),
)

let busy = $state("")
let stopping = $state(false)
let output = $state("")
let outputOpen = $state(false)
let answers = $state<Record<string, string>>({})
let confirmDeleteOpen = $state(false)
let confirmKeep = $state("")
let confirmKeepOpen = $state(false)
let confirmTree = $state("")

let kept = $derived(comparison?.candidates.find((c) => c.branch))
let unfinished = $derived(
  comparison?.candidates.filter((c) => !candidateFinished(c)).length ?? 0,
)
let resumable = $derived(
  comparison?.candidates.some(candidateResumable) ?? false,
)
let hasChanges = $derived(
  comparison?.candidates.some((c) => c.state === "changed") ?? false,
)
let withChanges = $derived(
  comparison?.candidates.filter((c) => (c.files ?? 0) > 0) ?? [],
)

function review(id: string) {
  return comparison?.review?.find((entry) => entry.id === id)
}

function duration(seconds: number | undefined): string {
  if (!seconds) return ""
  if (seconds < 1) return "under 1s"
  if (seconds < 60) return `${Math.round(seconds)}s`
  return `${Math.floor(seconds / 60)}m ${Math.round(seconds % 60)}s`
}

function testsTone(tests: string | undefined): string {
  if (tests === "passed") return "text-emerald-700 dark:text-emerald-300"
  if (tests === "failed") return "text-destructive"
  return "text-muted-foreground"
}

function matchesSaved(candidate: string, tree: string): boolean {
  const entry = comparison?.candidates.find((item) => item.id === candidate)
  return (
    !!tree &&
    entry?.state === "changed" &&
    !entry.unsaved &&
    entry.tree === tree &&
    !kept &&
    !comparison?.running
  )
}

async function load() {
  const seq = ++loadSeq
  if (!name) return
  try {
    const next = await compareStatus(name)
    if (seq !== loadSeq) return
    comparison = next
    if (reviewed && !matchesSaved(reviewed.candidate, reviewed.tree)) {
      reviewed = undefined
      invalidateCheck()
    }
    if (!comparison.running) stopping = false
    loadError = ""
  } catch (error) {
    if (seq !== loadSeq) return
    reviewed = undefined
    invalidateCheck()
    loadError = extractErrorMessage(error)
  }
}

function canKeep(candidate: string, tree: string): boolean {
  return (
    matchesSaved(candidate, tree) &&
    reviewed?.candidate === candidate &&
    reviewed.tree === tree &&
    selected === candidate &&
    !against &&
    !diffLoading &&
    !diffError &&
    !loadError
  )
}

function invalidateCheck() {
  checkSeq++
  checkResult = undefined
  checkError = ""
}

function toggleMatrixProvider(provider: string, checked: boolean) {
  if (checked && matrixProviders.length >= MAX_COMPARE_PROVIDERS) return
  matrixProviders = checked
    ? [...matrixProviders, provider]
    : matrixProviders.filter((entry) => entry !== provider)
  invalidateCheck()
}

async function runCheck() {
  const candidate = selected
  const tree = reviewed?.tree ?? ""
  if (!canKeep(candidate, tree) || !checkReady) return
  const context = $activeContext
  const request = { name, candidate, tree, command: checkCommand }
  const provider = checkProvider
  const seq = ++checkSeq
  checkResult = undefined
  checkError = ""
  checking = true
  try {
    const result = matrixMode
      ? await compareMatrix({
          ...request,
          context,
          providers: [...matrixProviders],
        })
      : await compareCheck({ ...request, provider })
    if (seq !== checkSeq || context !== $activeContext) return
    checkingStatus = true
    const statusSeq = ++loadSeq
    const current = await compareStatus(request.name)
    if (seq !== checkSeq || statusSeq !== loadSeq || context !== $activeContext)
      return
    comparison = current
    if (
      !canKeep(candidate, tree) ||
      name !== request.name ||
      result.comparison !== request.name ||
      result.candidate !== candidate ||
      result.tree !== tree ||
      typeof result.passed !== "boolean" ||
      ("provider" in result && result.provider !== provider)
    ) {
      invalidateCheck()
      checkError =
        "The change or check result no longer matches. Review it again."
      return
    }
    checkResult = result
  } catch (error) {
    if (seq === checkSeq) checkError = extractErrorMessage(error)
  } finally {
    checkingStatus = false
    checking = false
  }
}

async function readChange(candidate: string, other: string, tree?: string) {
  const runName = name
  try {
    const text = await compareDiff(runName, candidate, other || undefined, tree)
    return { text, tree }
  } catch (error) {
    if (!tree || !extractErrorMessage(error).includes("unknown flag"))
      throw error
    return {
      text: await compareDiff(runName, candidate, undefined),
      tree: undefined,
    }
  }
}

async function showDiff(candidate: string, other = "") {
  invalidateCheck()
  selected = candidate
  against = other
  reviewed = undefined
  const saved = comparison?.candidates.find((entry) => entry.id === candidate)
  const tree =
    !other &&
    !saved?.unsaved &&
    /^(?:[0-9a-f]{40}|[0-9a-f]{64})$/.test(saved?.tree ?? "")
      ? saved?.tree
      : undefined
  const seq = ++diffSeq
  diffLoading = true
  diffError = ""
  try {
    const result = await readChange(candidate, other, tree)
    if (seq !== diffSeq) return
    diff = result.text
    if (result.tree && !loadError && matchesSaved(candidate, result.tree)) {
      reviewed = { candidate, tree: result.tree }
    }
  } catch (error) {
    if (seq !== diffSeq) return
    diff = ""
    diffError = extractErrorMessage(error)
  } finally {
    if (seq === diffSeq) diffLoading = false
  }
}

async function act(label: string, work: () => Promise<void>, done?: string) {
  busy = label
  try {
    await work()
    if (done) toasts.success(done)
    await load()
  } catch (error) {
    toasts.error(extractErrorMessage(error))
  } finally {
    busy = ""
  }
}

function stop() {
  stopping = true
  act("stop", async () => {
    try {
      await compareCancel(name)
    } catch (error) {
      stopping = false
      throw error
    }
  })
}

async function showOutput() {
  outputOpen = !outputOpen
  if (!outputOpen) return
  try {
    output = await compareLog(name)
  } catch (error) {
    output = extractErrorMessage(error)
  }
}

function lastWords(candidate: CompareCandidate): string {
  const text = candidate.lastOutput?.trim() ?? ""
  return text.startsWith("{") ? "" : text
}

function keep(candidate: CompareCandidate) {
  if (!candidate.tree || !canKeep(candidate.id, candidate.tree)) return
  confirmKeep = candidate.id
  confirmTree = candidate.tree
  confirmKeepOpen = true
}

function confirmReviewedKeep() {
  confirmKeepOpen = false
  if (!canKeep(confirmKeep, confirmTree)) return
  const candidate = confirmKeep
  const tree = confirmTree
  act(
    `keep-${candidate}`,
    async () => {
      try {
        await compareKeep(name, candidate, tree)
      } catch (error) {
        reviewed = undefined
        await load()
        throw error
      }
    },
    `Kept ${candidate} as a branch`,
  )
}

$effect(() => {
  name
  $activeContext
  comparison = undefined
  selected = ""
  diff = ""
  reviewed = undefined
  invalidateCheck()
  checkProvider = ""
  matrixMode = false
  matrixProviders = []
  checkCommand = ""
  diffSeq++
  stopping = false
  output = ""
  outputOpen = false
  confirmKeepOpen = false
  confirmDeleteOpen = false
  load()
  clearInterval(timer)
  timer = setInterval(() => {
    if (!checkingStatus) void load()
  }, 3000)
  return () => clearInterval(timer)
})

$effect(() => {
  const available = new Set(
    initializedProviders.map((provider) => provider.name),
  )
  if (checkProvider && !available.has(checkProvider)) {
    checkProvider = ""
    invalidateCheck()
  }
  const remaining = matrixProviders.filter((provider) =>
    available.has(provider),
  )
  if (remaining.length !== matrixProviders.length) {
    matrixProviders = remaining
    invalidateCheck()
  }
})

$effect(() => {
  if (selected || !comparison) return
  const first = comparison.candidates.find((c) => (c.files ?? 0) > 0)
  if (first) showDiff(first.id)
})

onDestroy(() => {
  invalidateCheck()
  clearInterval(timer)
})
</script>

<div class="mx-auto flex w-full min-h-0 max-w-6xl flex-1 flex-col gap-5 overflow-y-auto">
  <Button variant="ghost" size="sm" class="w-fit" onclick={() => goto("/compare")}>
    <ArrowLeft class="size-4" aria-hidden="true" />
    Compare agents
  </Button>

  {#if !comparison && loadError}
    <LoadError title="Could not load this comparison" message={loadError} onRetry={load} />
  {:else if !comparison}
    <p class="text-sm text-muted-foreground" role="status">Loading comparison...</p>
  {:else}
    <section aria-label="Comparison" class="space-y-4 rounded-xl border bg-card p-5">
      <div class="flex flex-wrap items-start justify-between gap-4">
        <div class="min-w-0 space-y-2">
          <div class="flex flex-wrap items-center gap-3">
            <h1 class="text-2xl font-semibold tracking-tight [overflow-wrap:anywhere]">{comparison.name}</h1>
            {#if comparison.running}
              <span class="inline-flex items-center gap-1.5 rounded-md border border-blue-500/40 bg-blue-500/10 px-2 py-0.5 text-xs font-medium text-blue-700 dark:text-blue-300"><Spinner class="size-3" />Running</span>
            {/if}
            <span class="text-sm text-muted-foreground" data-slot="compare-summary">{comparisonSummary(comparison)}</span>
          </div>
          <p class="max-w-3xl text-sm leading-6 [overflow-wrap:anywhere]">{comparison.options.task}</p>
          <div class="flex flex-wrap items-center gap-x-4 gap-y-1 text-sm text-muted-foreground [overflow-wrap:anywhere]">
            <span>Repository <span class="font-mono text-foreground">{comparison.options.source}</span></span>
            {#if comparison.baseBranch}<span>From <span class="font-mono text-foreground">{comparison.baseBranch}</span></span>{/if}
            {#if comparison.options.testCommand}<span>Tests <span class="font-mono text-foreground">{comparison.options.testCommand}</span></span>{/if}
          </div>
        </div>
        <div class="flex shrink-0 items-center gap-2">
          {#if comparison.running}
            <Button variant="outline" size="sm" disabled={busy !== "" || stopping} onclick={stop}>
              {#if stopping}<Spinner />{:else}<Square class="size-4" />{/if}
              {stopping ? "Stopping" : "Stop"}
            </Button>
          {:else if resumable}
            <Button size="sm" disabled={busy !== ""} onclick={() => act("resume", () => compareResume(name), "Running the unfinished candidates")}>
              {#if busy === "resume"}<Spinner />{:else}<Play class="size-4" />{/if}
              Finish the rest
            </Button>
          {/if}
          <Button variant="outline" size="sm" disabled={busy !== "" || comparison.running} onclick={() => (confirmDeleteOpen = true)}>
            <Trash2 class="size-4" />
            Delete
          </Button>
        </div>
      </div>

      {#if comparison.warning}
        <p class="flex items-start gap-2 text-sm text-amber-700 dark:text-amber-300"><TriangleAlert class="mt-0.5 size-4 shrink-0" aria-hidden="true" />{comparison.warning}</p>
      {/if}
      {#if kept}
        <p class="flex flex-wrap items-center gap-2 rounded-lg border border-emerald-500/40 bg-emerald-500/10 p-3 text-sm" data-slot="compare-kept">
          <GitBranch class="size-4 text-emerald-700 dark:text-emerald-300" aria-hidden="true" />
          <span>Kept <span class="font-mono">{kept.id}</span> as branch <span class="select-text font-mono">{kept.branch}</span> in your repository. Merge it when you are ready.</span>
        </p>
      {/if}
    </section>

    {#snippet candidateDetails(run: Comparison)}
    <section aria-label="Candidate details" class="grid gap-4 md:grid-cols-2 xl:grid-cols-3">
      {#each run.candidates as candidate (candidate.id)}
        {@const shown = presentCandidate(candidate)}
        {@const files = review(candidate.id)}
        <article
          data-slot="candidate"
          data-candidate={candidate.id}
          class="flex min-w-0 flex-col gap-3 rounded-xl border bg-card p-4 {selected === candidate.id ? 'ring-2 ring-ring/60' : ''}"
        >
          <div class="flex items-start justify-between gap-2">
            <div class="min-w-0">
              <h2 class="font-mono font-semibold [overflow-wrap:anywhere]">{candidate.id}</h2>
              {#if candidate.id !== candidate.agent}<p class="text-xs text-muted-foreground">{candidate.agent}, try {candidate.try}</p>{/if}
              {#if candidate.provider || run.options.provider}<p class="text-xs text-muted-foreground">Provider <span class="font-medium text-foreground">{candidate.provider || run.options.provider}</span></p>{/if}
            </div>
            <CandidateState {candidate} />
          </div>

          {#if candidate.state === "running" && candidate.step}
            <p class="text-sm text-muted-foreground">{candidate.step}</p>
          {/if}
          {#if candidate.error}
            <p class="text-sm text-destructive [overflow-wrap:anywhere]">{candidate.error}</p>
          {:else if shown.hint}
            <p class="text-sm text-muted-foreground">{shown.hint}</p>
          {/if}
          {#if lastWords(candidate) && (candidate.state === "waiting" || candidate.state === "unchanged")}
            <p class="rounded-md bg-muted/50 p-2 font-mono text-xs [overflow-wrap:anywhere]">{lastWords(candidate)}</p>
          {/if}
          {#if candidate.unsaved}
            <p class="text-sm text-amber-700 dark:text-amber-300">Its change is not saved yet. {candidate.outcomeError ?? ""}</p>
          {/if}

          {#if (candidate.files ?? 0) > 0}
            <dl class="grid grid-cols-3 gap-2 text-sm">
              <div><dt class="text-xs text-muted-foreground">Files</dt><dd class="font-medium">{candidate.files}</dd></div>
              <div><dt class="text-xs text-muted-foreground">Lines</dt><dd class="font-mono"><span class="text-emerald-700 dark:text-emerald-300">+{candidate.insertions ?? 0}</span> <span class="text-red-700 dark:text-red-300">-{candidate.deletions ?? 0}</span></dd></div>
              <div><dt class="text-xs text-muted-foreground">Tests</dt><dd class="font-medium {testsTone(candidate.tests)}">{candidate.tests || "Not run"}</dd></div>
            </dl>
          {/if}
          {#if candidate.workspace && $allWorkspaces.some((ws) => ws.id === candidate.workspace)}
            <p class="text-xs text-muted-foreground">
              Its workspace is kept out of the Workspaces list.
              <a class="font-medium text-foreground underline underline-offset-2" href="#/workspaces/{candidate.workspace}">Open it</a>
            </p>
          {/if}
          {#if candidate.agentSeconds}
            <p class="text-xs text-muted-foreground">Agent time {duration(candidate.agentSeconds)}</p>
          {/if}

          {#if files?.watch?.length}
            <div class="rounded-md border border-amber-500/40 bg-amber-500/10 p-2 text-xs">
              <p class="font-medium text-amber-700 dark:text-amber-300">Look at</p>
              <ul class="mt-1 list-inside list-disc text-foreground/90">
                {#each files.watch as item (item)}<li>{item}</li>{/each}
              </ul>
            </div>
          {/if}

          {#if files?.files.length}
            <ul class="space-y-1 text-xs" aria-label="Files changed by {candidate.id}">
              {#each files.files.slice(0, 6) as file (file.path)}
                <li class="flex items-baseline justify-between gap-2">
                  <span class="min-w-0 truncate font-mono" title={file.path}>{file.path}</span>
                  <span class="shrink-0 font-mono text-muted-foreground">
                    {#if file.only}<span class="mr-1 rounded bg-muted px-1 font-sans">only here</span>{/if}
                    {#if file.status === "deleted"}deleted{:else}+{file.added} -{file.removed}{/if}
                  </span>
                </li>
              {/each}
              {#if files.files.length > 6}<li class="text-muted-foreground">and {files.files.length - 6} more</li>{/if}
            </ul>
          {/if}

          {#if candidate.state === "waiting"}
            <form class="flex gap-2" onsubmit={(event) => { event.preventDefault(); const text = (answers[candidate.id] ?? "").trim(); if (text) act(`answer-${candidate.id}`, () => compareAnswer(name, candidate.id, text), "Answer sent") }}>
              <Input aria-label="Answer for {candidate.id}" value={answers[candidate.id] ?? ""} oninput={(event) => (answers = { ...answers, [candidate.id]: event.currentTarget.value })} placeholder="Your answer" class="h-8 text-sm" />
              <Button type="submit" size="sm" variant="outline" disabled={busy !== "" || run.running}>Send</Button>
            </form>
          {/if}

          <div class="mt-auto flex flex-wrap items-center gap-2 pt-1">
            {#if (candidate.files ?? 0) > 0}
              <Button size="sm" variant={selected === candidate.id ? "secondary" : "outline"} onclick={() => showDiff(candidate.id)}>View change</Button>
            {/if}
            {#if candidate.branch}
              <span class="inline-flex items-center gap-1 text-sm font-medium text-emerald-700 dark:text-emerald-300"><Check class="size-4" aria-hidden="true" />Kept</span>
            {/if}
          </div>
        </article>
      {/each}
    </section>

    {/snippet}
    {@const needsInput = comparison.running || comparison.candidates.some((entry) => entry.state === "waiting")}
    {#if needsInput}{@render candidateDetails(comparison)}{/if}

    {#if comparison.running && (hasChanges || comparison.candidates.some((c) => c.state === "waiting"))}
      <p class="text-sm text-muted-foreground" data-slot="compare-wait">You can keep or answer once the other candidates finish, or after you stop the run.</p>
    {/if}

    {#if comparison.candidates.some((c) => c.state === "failed" || c.state === "no_login")}
      <div class="space-y-2">
        <Button variant="link" size="sm" class="h-auto px-0" aria-expanded={outputOpen} onclick={showOutput}>{outputOpen ? "Hide run output" : "Show run output"}</Button>
        {#if outputOpen}
          <pre data-slot="compare-output" class="max-h-72 overflow-auto rounded-lg border bg-muted/30 p-3 font-mono text-xs leading-5 whitespace-pre-wrap select-text [overflow-wrap:anywhere]">{output || "This comparison was not started from the app, so there is no saved output."}</pre>
        {/if}
      </div>
    {/if}

    {#if !hasChanges && !comparison.running && unfinished === 0 && !comparison.candidates.some((c) => c.state === "waiting")}
      <p class="text-sm text-muted-foreground">No candidate produced a change to keep.</p>
    {/if}

    {#if withChanges.length}
      <section aria-label="Select candidate" class="space-y-2">
        <h2 class="text-sm font-semibold">Candidates</h2>
        <div class="flex flex-wrap gap-2">
          {#each withChanges as candidate (candidate.id)}
            <button type="button" aria-pressed={selected === candidate.id} onclick={() => showDiff(candidate.id)} class="rounded-lg border px-3 py-2 text-left text-sm focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-ring {selected === candidate.id ? 'border-primary bg-primary/10' : 'bg-card hover:bg-muted'}">
              <span class="block font-mono font-semibold">{candidate.id}</span>
              <span class="text-xs text-muted-foreground">{candidate.provider || comparison.options.provider || 'Provider unknown'} · Tests {candidate.tests || 'not run'}</span>
            </button>
          {/each}
        </div>
      </section>
    {/if}

    {#if selected}
      {@const selectedCandidate = comparison.candidates.find((candidate) => candidate.id === selected)}
      <section aria-label="Change" class="flex flex-col gap-3">
        <div class="flex flex-wrap items-center justify-between gap-3">
          <h2 class="font-semibold">
            {against ? `${selected} compared with ${against}` : `What ${selected} changed`}
          </h2>
          {#if withChanges.length > 1}
            <div class="flex flex-wrap items-center gap-1 text-sm">
              <span class="mr-1 text-muted-foreground">Compare with</span>
              <Button size="sm" variant={against === "" ? "secondary" : "ghost"} onclick={() => showDiff(selected)}>Your code</Button>
              {#each withChanges.filter((c) => c.id !== selected) as other (other.id)}
                <Button size="sm" variant={against === other.id ? "secondary" : "ghost"} onclick={() => showDiff(selected, other.id)}>{other.id}</Button>
              {/each}
            </div>
          {/if}
        </div>
        {#if selectedCandidate}
          <div class="flex flex-wrap items-center justify-between gap-3 rounded-lg border bg-card p-3">
            <p class="text-sm"><span class="font-mono font-semibold">{selectedCandidate.id}</span> · Provider {selectedCandidate.provider || comparison.options.provider || "unknown"} · <span class={testsTone(selectedCandidate.tests)}>Tests {selectedCandidate.tests || "not run"}</span></p>
            {#if selectedCandidate.state === "changed" && !kept}
              <Button size="sm" disabled={busy !== "" || !canKeep(selectedCandidate.id, selectedCandidate.tree ?? "")} onclick={() => keep(selectedCandidate)}>
                {#if busy === `keep-${selectedCandidate.id}`}<Spinner />{/if}
                Keep this one
              </Button>
            {/if}
          </div>
        {/if}
        {#if against}<p class="text-sm text-muted-foreground">A comparison between candidates cannot be kept. Select Your code to review a candidate's saved change.</p>{/if}
        {#if !against && !diffLoading && !diffError && !kept && !comparison.running && !canKeep(selected, selectedCandidate?.tree ?? "")}
          <p class="text-sm text-muted-foreground">To keep this change, view the saved candidate again with a CLI that supports tree checks.</p>
        {/if}
        {#if diffLoading}
          <p class="text-sm text-muted-foreground" role="status">Loading change...</p>
        {:else if diffError}
          <p class="text-sm text-destructive [overflow-wrap:anywhere]" role="alert">{diffError}</p>
        {:else if diff.trim()}
          <DiffView {diff} />
        {:else}
          <p class="text-sm text-muted-foreground">These two are identical.</p>
        {/if}
        {#if !against && canKeep(selected, selectedCandidate?.tree ?? "")}
          <form aria-label="Recheck candidate" class="space-y-3 rounded-lg border p-4" onsubmit={(event) => { event.preventDefault(); runCheck() }}>
            <h3 class="font-semibold">Recheck a saved change (optional)</h3>
            <p class="text-sm text-muted-foreground">Run your test in a fresh workspace on each selected provider. This does not keep the change or rerun the agent.</p>
            <label class="flex w-fit items-center gap-2 text-sm">
              <input type="checkbox" checked={matrixMode} onchange={(event) => { matrixMode = event.currentTarget.checked; invalidateCheck() }} />
              Check across providers
            </label>
            {#if matrixMode}
              <fieldset class="min-w-0 space-y-2 rounded-md border p-3">
                <legend class="px-1 text-sm">Providers ({matrixProviders.length} of {MAX_COMPARE_PROVIDERS} selected)</legend>
                <div class="flex flex-wrap gap-x-5 gap-y-2">
                  {#each initializedProviders as provider (provider.name)}
                    {@const chosen = matrixProviders.includes(provider.name)}
                    <label class="flex min-w-0 items-center gap-2 text-sm [overflow-wrap:anywhere]">
                      <input type="checkbox" class="shrink-0" checked={chosen} disabled={!chosen && matrixProviders.length >= MAX_COMPARE_PROVIDERS} onchange={(event) => toggleMatrixProvider(provider.name, event.currentTarget.checked)} />
                      {provider.name}
                    </label>
                  {:else}
                    <p class="text-sm text-muted-foreground">No initialized providers in this profile.</p>
                  {/each}
                </div>
              </fieldset>
            {:else}
              <label class="block text-sm" for="check-provider">Provider</label>
              <select id="check-provider" class="w-full rounded-md border bg-background p-2 text-sm" value={checkProvider} onchange={(event) => { checkProvider = event.currentTarget.value; invalidateCheck() }}>
                <option value="">Choose a provider</option>
                {#each initializedProviders as provider (provider.name)}
                  <option value={provider.name}>{provider.name}</option>
                {/each}
              </select>
            {/if}
            <label class="block text-sm" for="check-command">Test command</label>
            <Input id="check-command" value={checkCommand} oninput={(event) => { checkCommand = event.currentTarget.value; invalidateCheck() }} placeholder="e.g. npm test" />
            <Button type="submit" size="sm" disabled={!checkReady}>{checking ? "Checking..." : "Run recheck"}</Button>
            {#if checking}<Button type="button" size="sm" variant="outline" onclick={invalidateCheck}>Discard result</Button><span class="ml-2 text-xs text-muted-foreground">The running check will continue.</span>{/if}
            {#if checkResult && "targets" in checkResult}
              <div role="status" class="space-y-2 text-sm [overflow-wrap:anywhere]">
                <p>Recheck {checkResult.passed ? "passed" : "did not pass"} for {checkResult.candidate} (tree <span class="font-mono">{checkResult.tree}</span>).</p>
                <ol aria-label="Provider results" class="divide-y rounded-md border">
                  {#each checkResult.targets as target (target.provider)}
                    {@const verdict = !target.ran ? "Not run" : target.passed || target.outcome === "passed" ? "Passed" : "Failed"}
                    <li class="flex flex-wrap justify-between gap-x-4 gap-y-1 px-3 py-2">
                      <span class="min-w-0 font-medium">{target.provider}</span>
                      <span class={testsTone(verdict.toLowerCase())}>{verdict}</span>
                      {#if target.reason === "preparation_failed"}
                        <p class="w-full text-muted-foreground">Preparation failed. For setup output, rerun <code>devsy agent compare check</code> with this provider and the same tree and test command. This starts a new workspace.</p>
                      {:else if target.reason === "timed_out" || target.reason === "canceled"}
                        <p class="w-full text-muted-foreground">{target.reason === "timed_out" ? "Timed out" : "Canceled"} during {target.ran ? "the check" : "preparation"}.</p>
                      {/if}
                      {#if target.cleanup_failed}
                        <p class="w-full text-destructive">Workspace cleanup failed. Check this provider for a leftover workspace.</p>
                      {/if}
                    </li>
                  {/each}
                </ol>
              </div>
            {:else if checkResult}
              <p role="status" class="text-sm [overflow-wrap:anywhere]">{checkResult.passed ? "Passed" : "Failed"} on {checkResult.provider} for {checkResult.candidate} (tree {checkResult.tree}).</p>
            {/if}
          </form>
        {/if}
        {#if checkError}<p role="alert" class="text-sm text-destructive">{checkError}</p>{/if}
      </section>
    {/if}
    {#if !needsInput}{@render candidateDetails(comparison)}{/if}
  {/if}
</div>

<ConfirmDialog
  bind:open={confirmKeepOpen}
  title="Keep {confirmKeep}"
  description="This adds the branch compare/{name}-{confirmKeep} to your repository with this candidate's change as one commit. Nothing is checked out or merged, and your uncommitted work is not touched."
  confirmLabel="Keep"
  variant="default"
  onconfirm={confirmReviewedKeep}
/>

<ConfirmDialog
  bind:open={confirmDeleteOpen}
  title="Delete comparison"
  description={kept || !hasChanges ? `This removes the copies and saved changes of '${name}'. Branches you kept stay in your repository.` : `No candidate of '${name}' was kept. Deleting removes every candidate's change for good.`}
  confirmLabel="Delete"
  onconfirm={async () => { confirmDeleteOpen = false; try { await compareDelete(name, true); goto("/compare") } catch (error) { toasts.error(extractErrorMessage(error)) } }}
/>
