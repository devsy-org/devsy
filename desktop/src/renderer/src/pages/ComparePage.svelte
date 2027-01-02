<script lang="ts">
import { onDestroy, onMount } from "svelte"
import { FolderOpen, GitCompareArrows, Plus, X } from "@lucide/svelte"
import { Button } from "$lib/components/ui/button/index.js"
import { Input } from "$lib/components/ui/input/index.js"
import { Switch } from "$lib/components/ui/switch/index.js"
import { Spinner } from "$lib/components/ui/spinner/index.js"
import { imageCatalog, loadImageCatalog } from "$lib/stores/imageCatalog.js"
import LoadError from "$lib/components/LoadError.svelte"
import CandidateState from "$lib/components/compare/CandidateState.svelte"
import CompareLaunchSummary from "$lib/components/compare/CompareLaunchSummary.svelte"
import {
  compareList,
  comparePickRepository,
  comparePlan,
  compareStart,
} from "$lib/ipc/commands.js"
import { goto, querystring } from "$lib/router.js"
import { activeContext } from "$lib/stores/contexts.js"
import { providers, providersLoading } from "$lib/stores/providers.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import { timeAgo } from "$lib/utils/time.js"
import {
  type Comparison,
  type ComparePlan,
  type CompareStartRequest,
  compareCandidateIds,
  comparisonNeedsReview,
  comparisonSummary,
  suggestCompareName,
  validateCompareName,
} from "$shared/compare.js"
import { shippedAgents } from "$shared/shipped-agents.js"

let builtIn = $derived(
  ($imageCatalog.agents.length > 0
    ? $imageCatalog.agents
    : shippedAgents
  ).flatMap((agent) =>
    agent.task ? [{ id: agent.task, label: agent.name }] : [],
  ),
)

let comparisons = $state<Comparison[]>([])
let loading = $state(true)
let loadError = $state("")
let timer: ReturnType<typeof setInterval> | undefined

let creating = $state(false)
let source = $state("")
let task = $state("")
let name = $state("")
let nameTouched = $state(false)
let picked = $state<string[]>([])
let custom = $state<{ name: string; command: string }[]>([])
let tries = $state(1)
let candidateProviders = $state<Record<string, string>>({})
let testCommand = $state("")
let includeUncommitted = $state(false)
let starting = $state(false)
let formError = $state("")
let preview = $state.raw<{ plan?: ComparePlan; error?: string }>()
let previewing = $state(false)
let previewSequence = 0

let effectiveName = $derived(
  nameTouched
    ? name
    : suggestCompareName(
        task,
        comparisons.map((c) => c.name),
      ),
)
let agentEntries = $derived([
  ...picked,
  ...custom
    .filter((entry) => entry.name.trim() && entry.command.trim())
    .map((entry) => `${entry.name.trim()}=${entry.command.trim()}`),
])
let candidateIds = $derived(compareCandidateIds(agentEntries, tries))
let candidateCount = $derived(candidateIds.length)
let readyProviders = $derived(
  $providers.filter((p) => p.state?.initialized === true),
)
let needsProvider = $derived(!$providersLoading && readyProviders.length === 0)
let chosenProvider = $state("")
let provider = $derived(
  chosenProvider ||
    (readyProviders.find((p) => p.isDefault)?.name ??
      (readyProviders.length === 1 ? readyProviders[0].name : "")),
)
let request = $derived<CompareStartRequest>({
  context: $activeContext || "default",
  name: effectiveName,
  source: source.trim(),
  task: task.trim(),
  agents: agentEntries,
  tries,
  provider: provider || undefined,
  candidateProviders: Object.fromEntries(
    candidateIds
      .filter((id) => candidateProviders[id])
      .map((id) => [id, candidateProviders[id]]),
  ),
  testCommand: testCommand.trim() || undefined,
  includeUncommitted,
})
let previewKey = $derived(
  JSON.stringify([
    creating,
    request,
    source,
    task,
    name,
    testCommand,
    custom.map(({ name, command }) => [name, command]),
    $providersLoading,
    readyProviders.map((p) => p.name).sort(),
  ]),
)

function clearPreview() {
  previewSequence++
  preview = undefined
  previewing = false
}

$effect.pre(() => {
  previewKey
  clearPreview()
})

async function load() {
  try {
    comparisons = await compareList()
    loadError = ""
  } catch (error) {
    loadError = extractErrorMessage(error)
  } finally {
    loading = false
  }
}

function openForm(prefill = "") {
  creating = true
  formError = ""
  if (prefill) source = prefill
}

function togglePick(id: string) {
  picked = picked.includes(id)
    ? picked.filter((entry) => entry !== id)
    : [...picked, id]
}

async function chooseFolder() {
  const folder = await comparePickRepository()
  if (folder) source = folder
}

function validateForm(): string {
  const invalidName = validateCompareName(effectiveName)
  if (invalidName) return invalidName
  if (!source.trim()) return "Choose the repository to work on."
  if (!task.trim()) return "Describe the task."
  if (agentEntries.length === 0) return "Pick at least one agent."
  if (!candidateIds.length) return "Choose between 1 and 8 tries per agent."
  if (new Set(candidateIds).size !== candidateIds.length)
    return "Agent names must produce unique candidates."
  if ($providersLoading || !readyProviders.length)
    return "Add a provider first."
  if (!provider) return "Choose a provider."
  if (!readyProviders.some((p) => p.name === provider))
    return "Choose an available provider."
  if (
    candidateIds.some(
      (id) =>
        candidateProviders[id] &&
        !readyProviders.some((p) => p.name === candidateProviders[id]),
    )
  )
    return "Choose an available provider for each candidate."
  return ""
}

async function previewWorkspaces() {
  if (previewing || starting) return
  clearPreview()
  const error = validateForm()
  formError = ""
  if (error) {
    preview = { error }
    return
  }
  const key = previewKey
  const sequence = previewSequence
  previewing = true
  try {
    const plan = await comparePlan(request)
    if (sequence === previewSequence && key === previewKey) preview = { plan }
  } catch (error) {
    if (sequence === previewSequence && key === previewKey)
      preview = { error: extractErrorMessage(error) }
  } finally {
    if (sequence === previewSequence) previewing = false
  }
}

async function start() {
  if (starting) return
  formError = validateForm()
  if (formError) return
  const launch = request
  clearPreview()
  name = launch.name
  nameTouched = true
  starting = true
  try {
    await compareStart(launch)
    if (launch.context === request.context) goto(`/compare/${launch.name}`)
  } catch (error) {
    formError = extractErrorMessage(error)
  } finally {
    starting = false
  }
}

onMount(() => {
  void loadImageCatalog()
  const params = new URLSearchParams($querystring)
  const prefill = params.get("source")
  if (prefill) {
    openForm(prefill)
    task = params.get("task") ?? ""
  }
  load()
  timer = setInterval(load, 4000)
})

onDestroy(() => {
  clearInterval(timer)
  previewSequence++
})
</script>

<div class="mx-auto flex w-full min-h-0 max-w-6xl flex-1 flex-col gap-5 overflow-y-auto">
  <div class="flex flex-wrap items-start justify-between gap-3">
    <div class="space-y-1">
      <h1 class="text-2xl font-bold">Compare agents</h1>
      <p class="max-w-2xl text-sm text-muted-foreground">
        Give several coding agents the same task on copies of one repository, look at what each changed, and keep one result as a branch. Experimental.
      </p>
    </div>
    {#if !creating && (loading || comparisons.length > 0 || loadError)}
      <Button onclick={() => openForm()}>
        <Plus class="size-4" aria-hidden="true" />
        New comparison
      </Button>
    {/if}
  </div>

  {#if creating}
    <form
      aria-label="New comparison"
      data-slot="compare-form"
      class="min-w-0 space-y-4 rounded-xl border bg-card p-4"
      onsubmit={(event) => { event.preventDefault(); start() }}
    >
      <div class="grid grid-cols-[repeat(auto-fit,minmax(min(100%,16rem),1fr))] gap-4">
        <div class="space-y-1.5">
          <label for="compare-source" class="text-sm font-medium">Repository</label>
          <div class="flex gap-2">
            <Input id="compare-source" bind:value={source} placeholder="/path/to/your/repository" class="font-mono text-sm" autocomplete="off" spellcheck={false} />
            <Button type="button" variant="outline" onclick={chooseFolder}>
              <FolderOpen class="size-4" aria-hidden="true" />
              Choose
            </Button>
          </div>
          <p class="text-xs leading-5 text-muted-foreground">A git repository on this computer. Agents work on copies, so your folder is not touched.</p>
        </div>
        <div class="space-y-1.5">
          <label for="compare-name" class="text-sm font-medium">Name</label>
          <Input
            id="compare-name"
            value={effectiveName}
            oninput={(event) => { name = event.currentTarget.value; nameTouched = true }}
            class="font-mono text-sm"
            autocomplete="off"
            spellcheck={false}
          />
          <p class="break-all text-xs leading-5 text-muted-foreground">The kept result becomes the branch compare/{effectiveName}-agent.</p>
        </div>
      </div>

      <div class="space-y-1.5">
        <label for="compare-task" class="text-sm font-medium">Task</label>
        <textarea
          id="compare-task"
          bind:value={task}
          rows="2"
          placeholder="What should every agent do?"
          class="w-full rounded-md border bg-transparent px-3 py-2 text-sm shadow-xs outline-none placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50"
        ></textarea>
      </div>

      <fieldset class="space-y-2">
        <legend class="text-sm font-medium">Agents</legend>
        <div class="flex flex-wrap gap-2">
          {#each builtIn as agent (agent.id)}
            <button
              type="button"
              aria-pressed={picked.includes(agent.id)}
              onclick={() => togglePick(agent.id)}
              class="rounded-md border px-3 py-1.5 text-sm outline-none transition-colors focus-visible:ring-[3px] focus-visible:ring-ring/50 {picked.includes(agent.id) ? 'border-primary bg-primary text-primary-foreground' : 'bg-background hover:bg-muted'}"
            >
              {agent.label}
            </button>
          {/each}
          <Button type="button" variant="ghost" size="sm" onclick={() => (custom = [...custom, { name: "", command: "" }])}>
            <Plus class="size-4" aria-hidden="true" />
            Own command
          </Button>
        </div>
        {#each custom as entry, index (index)}
          <div class="flex gap-2">
            <Input aria-label="Agent name" bind:value={entry.name} placeholder="name" class="w-1/3 min-w-0 max-w-40 font-mono text-sm" autocomplete="off" spellcheck={false} />
            <Input aria-label="Agent command" bind:value={entry.command} placeholder={'my-agent --task "$DEVSY_TASK"'} class="min-w-0 flex-1 font-mono text-sm" autocomplete="off" spellcheck={false} />
            <Button type="button" variant="ghost" size="icon-sm" onclick={() => (custom = custom.filter((_, i) => i !== index))}>
              <X class="size-4" />
              <span class="sr-only">Remove this command</span>
            </Button>
          </div>
        {/each}
        <p class="text-xs leading-5 text-muted-foreground">Each agent must already be able to sign in inside the workspace, for example through a stored secret. An agent that is not signed in is reported, not skipped silently.</p>
      </fieldset>

      <div class="grid grid-cols-[repeat(auto-fit,minmax(min(100%,10rem),1fr))] gap-4">
        <div class="space-y-1.5">
          <label for="compare-tries" class="block text-sm font-medium">Tries per agent</label>
          <Input id="compare-tries" type="number" min="1" max="8" bind:value={tries} class="w-24" />
        </div>
        <div class="space-y-1.5">
          <label for="compare-test" class="text-sm font-medium">Test command (optional)</label>
          <Input id="compare-test" bind:value={testCommand} placeholder="npm test" class="font-mono text-sm" autocomplete="off" spellcheck={false} />
          <p class="text-xs leading-5 text-muted-foreground">Runs on every candidate's change.</p>
        </div>
        <div class="space-y-1.5">
          <label for="compare-uncommitted" class="text-sm font-medium">Start from</label>
          <div class="flex h-9 items-center gap-2">
            <Switch id="compare-uncommitted" bind:checked={includeUncommitted} />
            <span class="text-sm">{includeUncommitted ? "Your folder as it is now" : "The last commit"}</span>
          </div>
        </div>
      </div>

      {#if readyProviders.length > 1 || (chosenProvider && chosenProvider !== readyProviders[0]?.name)}
        <fieldset class="space-y-2">
          <legend class="text-sm font-medium">Provider</legend>
          <div class="flex flex-wrap gap-2">
            {#each readyProviders as option (option.name)}
              <button
                type="button"
                aria-pressed={provider === option.name}
                onclick={() => (chosenProvider = option.name)}
                class="rounded-md border px-3 py-1.5 text-sm outline-none transition-colors focus-visible:ring-[3px] focus-visible:ring-ring/50 {provider === option.name ? 'border-primary bg-primary text-primary-foreground' : 'bg-background hover:bg-muted'}"
              >
                {option.name}{option.isDefault ? " (default)" : ""}
              </button>
            {/each}
          </div>
        </fieldset>
      {/if}

      {#if candidateIds.length > 0 && (readyProviders.length > 1 || candidateIds.some((id) => candidateProviders[id]))}
        <fieldset class="space-y-3 rounded-lg border bg-muted/20 p-4">
          <legend class="px-1 text-sm font-medium">Candidate providers</legend>
          <p class="text-xs leading-5 text-muted-foreground">Each candidate uses the comparison provider unless you choose another.</p>
          <div class="grid gap-3 sm:grid-cols-2 lg:grid-cols-3">
            {#each candidateIds as candidate, index (`${candidate}-${index}`)}
              <label class="flex min-w-0 flex-col gap-1.5 text-sm">
                <span class="truncate font-mono font-medium">{candidate}</span>
                <select aria-label="Provider for {candidate}" value={candidateProviders[candidate] ?? ""} onchange={(event) => (candidateProviders[candidate] = event.currentTarget.value)} class="h-9 w-full rounded-md border bg-background px-2 text-sm outline-none focus-visible:ring-[3px] focus-visible:ring-ring/50">
                  <option value="">Comparison provider{provider ? ` (${provider})` : ""}</option>
                  {#each readyProviders as option (option.name)}
                    <option value={option.name}>{option.name}{option.isDefault ? " (default)" : ""}</option>
                  {/each}
                  {#if candidateProviders[candidate] && !readyProviders.some((p) => p.name === candidateProviders[candidate])}
                    <option value={candidateProviders[candidate]}>{candidateProviders[candidate]} (unavailable)</option>
                  {/if}
                </select>
              </label>
            {/each}
          </div>
        </fieldset>
      {/if}

      {#if needsProvider}
        <p class="text-sm" data-slot="compare-needs-provider">Each candidate runs in its own workspace, so add a provider first. <a class="font-medium underline underline-offset-2" href="#/providers">Go to Providers</a></p>
      {/if}

      {#if formError}
        <p class="text-sm font-medium text-destructive [overflow-wrap:anywhere]" role="alert">{formError}</p>
      {/if}

      <CompareLaunchSummary
        {request}
        {candidateCount}
        plan={preview?.plan}
        error={preview?.error}
        {previewing}
      >
        <Button type="submit" disabled={starting || needsProvider || $providersLoading}>
          {#if starting}<Spinner />{/if}
          Start comparison
        </Button>
        <Button type="button" variant="outline" aria-controls="compare-workspace-preview" aria-disabled={previewing} disabled={starting || needsProvider || $providersLoading} onclick={previewWorkspaces}>
          Preview workspaces
        </Button>
        <Button type="button" variant="ghost" onclick={() => (creating = false)} disabled={starting}>Cancel</Button>
      </CompareLaunchSummary>
    </form>
  {/if}

  {#if loading}
    <p class="text-sm text-muted-foreground" role="status">Loading comparisons...</p>
  {:else if loadError && comparisons.length === 0}
    <LoadError title="Could not load comparisons" message={loadError} onRetry={load} />
  {:else if comparisons.length === 0 && !creating}
    <div class="flex flex-col items-center gap-3 rounded-xl border border-dashed p-10 text-center">
      <GitCompareArrows class="size-8 text-muted-foreground/60" aria-hidden="true" />
      <p class="font-medium">No comparisons yet</p>
      <p class="max-w-md text-sm text-muted-foreground">Run the same task with several agents, review their changes, and keep one as a branch. Comparisons started in a terminal also appear here.</p>
      <Button onclick={() => openForm()}>New comparison</Button>
    </div>
  {:else}
    <ul class="space-y-3" aria-label="Comparisons">
      {#each comparisons as comparison (comparison.name)}
        <li>
          <a
            href="#/compare/{comparison.name}"
            data-slot="compare-row"
            class="block rounded-xl border bg-card p-4 outline-none transition-colors hover:bg-muted/40 focus-visible:ring-[3px] focus-visible:ring-ring/50"
          >
            <div class="flex flex-wrap items-start justify-between gap-3">
              <div class="min-w-0 space-y-1">
                <p class="flex flex-wrap items-center gap-2 font-semibold">
                  <span class="[overflow-wrap:anywhere]">{comparison.name}</span>
                  {#if comparison.running}
                    <span class="inline-flex items-center gap-1.5 rounded-md border border-blue-500/40 bg-blue-500/10 px-2 py-0.5 text-xs font-medium text-blue-700 dark:text-blue-300"><Spinner class="size-3" />Running</span>
                  {:else if comparisonNeedsReview(comparison)}
                    <span class="rounded-md border border-amber-500/40 bg-amber-500/10 px-2 py-0.5 text-xs font-medium text-amber-800 dark:text-amber-300">Ready to review</span>
                  {/if}
                </p>
                <p class="line-clamp-2 text-sm text-muted-foreground [overflow-wrap:anywhere]">{comparison.options.task}</p>
                <p class="font-mono text-xs text-muted-foreground [overflow-wrap:anywhere]">{comparison.options.source}</p>
              </div>
              <div class="shrink-0 space-y-1 text-right text-xs text-muted-foreground">
                <p class="text-sm text-foreground">{comparisonSummary(comparison)}</p>
                <p>{timeAgo(comparison.created)}</p>
              </div>
            </div>
            <div class="mt-3 flex flex-wrap gap-2">
              {#each comparison.candidates as candidate (candidate.id)}
                <span class="inline-flex items-center gap-1.5 text-xs">
                  <span class="font-mono">{candidate.id}</span>
                  <CandidateState {candidate} />
                </span>
              {/each}
            </div>
          </a>
        </li>
      {/each}
    </ul>
  {/if}
</div>
