<script lang="ts">
import { ArrowLeft, Moon, Plus, Square, Trash2 } from "@lucide/svelte"
import { tick, untrack } from "svelte"
import DiffView from "$lib/components/compare/DiffView.svelte"
import StateBadge from "$lib/components/compare/StateBadge.svelte"
import { Button } from "$lib/components/ui/button/index.js"
import * as Dialog from "$lib/components/ui/dialog/index.js"
import { Input } from "$lib/components/ui/input/index.js"
import { Spinner } from "$lib/components/ui/spinner/index.js"
import {
  agentTaskAnswer,
  agentTaskReview,
  agentTaskRefresh,
  agentTaskResume,
  agentTaskKeep,
  agentTaskStart,
  agentTaskStop,
  agentTaskDiscard,
} from "$lib/ipc/commands.js"
import { agentTasks } from "$lib/stores/agent-tasks.js"
import { activeContext } from "$lib/stores/contexts.js"
import { toasts } from "$lib/stores/toasts.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import type { LaunchableAgent } from "$lib/utils/agents.js"
import { timeAgo } from "$lib/utils/time.js"
import {
  agentOptionLabel,
  completeAgentReview,
  type AgentTask,
  type AgentTaskStartRequest,
  needsReview,
  OWN_WAITING_EXIT,
  presentAgentTask,
} from "$shared/agent-tasks.js"
import { suggestCompareName } from "$shared/compare.js"
import SetupRunPicker, { type SetupRunSelection } from "./SetupRunPicker.svelte"

let {
  workspaceId,
  workspaceUid,
  operationPending = false,
  operationKey,
  linkedTask,
  running,
  agents,
  context,
  compareSource = "",
}: {
  compareSource?: string
  context?: string
  workspaceId: string
  workspaceUid?: string
  operationPending?: boolean
  operationKey?: string
  linkedTask?: string
  running: boolean
  agents: LaunchableAgent[]
} = $props()

const COMMANDS: Record<string, string> = {
  "claude-code": "claude",
  "copilot-cli": "copilot",
  codex: "codex",
  "gemini-cli": "gemini",
  opencode: "opencode",
  grok: "grok",
}
const OWN = "own"
const HISTORY_LIMIT = 3

type OpenReview = { key: string; scope: string; id: string; diff: string }

let tasks = $derived(
  $agentTasks.context === context
    ? $agentTasks.tasks
        .filter((task) => task.workspace === workspaceId)
        .sort((a, b) => Date.parse(b.started) - Date.parse(a.started))
    : [],
)
let busyTask = $derived(tasks.some((task) => task.status === "running"))
let choices = $derived(
  agents
    .filter((agent) => COMMANDS[agent.id])
    .map((agent) => ({ value: COMMANDS[agent.id], label: agent.name })),
)

let creating = $state(false)
let text = $state("")
let choice = $state("")
let ownCommand = $state("")
let formError = $state("")
let busy = $state("")
let showAll = $state(false)
let answers = $state<Record<string, string>>({})
let review = $state.raw<OpenReview>()
let discarding = $state.raw<OpenReview>()
let discardOpen = $state(false)
let followUp = $state("")
let currentHeading: HTMLHeadingElement | undefined = $state()
let reviewPanel: HTMLElement | undefined = $state()
let reviewButton: HTMLButtonElement | null = $state(null)
let discardButton: HTMLButtonElement | null = $state(null)
let askButton: HTMLButtonElement | null = $state(null)
let changeInput: HTMLInputElement | null = $state(null)
const reviewHeadingId = $props.id()

$effect(() => {
  if (followUp) changeInput?.focus()
})

let selected = $derived(choice || (choices[0]?.value ?? OWN))
let requireSetup = $state(false)
let setupPicker: SetupRunSelection | undefined = $state()
let setupContext = $derived(context ?? "default")
let scope = $derived(
  JSON.stringify([workspaceId, workspaceUid, setupContext, $activeContext]),
)
let scopeAtOpen = $state("")
let currentContext = $derived(
  !$activeContext || $activeContext === setupContext,
)
let continuationBlocked = $derived(
  busy !== "" || !running || busyTask || !currentContext,
)
let setupScope = $derived(JSON.stringify([scope, operationKey]))
let setupAvailable = $derived(
  workspaceUid &&
    $activeContext === setupContext &&
    running &&
    !operationPending,
)
let runId = $derived(
  setupAvailable ? setupPicker?.selectedRunId(setupScope) : undefined,
)
let setupGuard = $derived(
  requireSetup && runId && workspaceUid
    ? { context: setupContext, workspaceUid, runId }
    : undefined,
)
let startBlocked = $derived(
  continuationBlocked ||
    operationPending ||
    !currentContext ||
    scopeAtOpen !== scope ||
    (requireSetup && !setupGuard),
)

let actionId = 0
let busyIdentity = ""
let currentKeys = $derived(
  new Set(tasks.filter((task) => !task.stale).map(identity)),
)
let newest = $derived(tasks[0])
let history = $derived(tasks.slice(1))
let visibleHistory = $derived(
  showAll
    ? history
    : history.filter(
        (task, index) =>
          index < HISTORY_LIMIT ||
          task.status === "waiting" ||
          task.status === "running" ||
          task.name === linkedTask,
      ),
)
let reviewKey = $derived(
  running &&
    currentContext &&
    !busyTask &&
    newest &&
    !newest.stale &&
    newest.files > 0 &&
    !newest.discarded
    ? identity(newest)
    : "",
)
let activeReview = $derived(
  review && review.key === reviewKey && review.scope === scope
    ? review
    : undefined,
)

function identity(task: AgentTask): string {
  return JSON.stringify([
    context,
    task.workspace,
    task.name,
    task.turn,
    task.started,
    task.status,
    task.questionId,
    task.question,
    task.kept,
    task.discarded,
  ])
}

function isCurrent(task: AgentTask): boolean {
  return currentContext && !task.stale && currentKeys.has(identity(task))
}

$effect(() => {
  void scope
  creating = false
  text = ""
  choice = ""
  ownCommand = ""
  requireSetup = false
  formError = ""
  review = undefined
  followUp = ""
  showAll = false
  discardOpen = false
  discarding = undefined
  answers = {}
  busy = ""
  busyIdentity = ""
  actionId++
  agentTaskRefresh().catch(() => {})
})

function focusTask(element: HTMLElement) {
  element.focus({ preventScroll: true })
  element.scrollIntoView?.({ block: "nearest" })
}

async function focusDecision(
  target: "review" | "discard" | "ask",
  previousScope = scope,
) {
  await tick()
  if (scope !== previousScope) return
  const button = {
    review: reviewButton,
    discard: discardButton,
    ask: askButton,
  }[target]
  const element =
    button?.isConnected && !button.disabled ? button : currentHeading
  if (element?.isConnected) focusTask(element)
}

function clearOldDrafts(current: ReadonlySet<string>) {
  for (const key of Object.keys(answers)) {
    if (!current.has(key)) delete answers[key]
  }
}

$effect(() => {
  const current = currentKeys
  const key = reviewKey
  const active = running && currentContext
  const newestKey = active && newest && !newest.stale ? identity(newest) : ""
  untrack(() => {
    if (
      busyIdentity &&
      (!active ||
        !current.has(busyIdentity) ||
        (busy.startsWith("diff-") && busyIdentity !== key))
    ) {
      busy = ""
      busyIdentity = ""
      actionId++
    }
    clearOldDrafts(current)
    if (followUp && followUp !== newestKey) {
      delete answers[followUp]
      followUp = ""
    }
    if (review && review.key !== key) {
      const returnFocus =
        !discardOpen && reviewPanel?.contains(document.activeElement)
      review = undefined
      discardOpen = false
      discarding = undefined
      if (returnFocus) void focusDecision("review")
    }
  })
})

function changed(task: AgentTask): string {
  if (task.discarded || task.status === "running") return ""
  if (!task.files) return "No files changed"
  return `${task.files} ${task.files === 1 ? "file" : "files"} changed · +${task.added} -${task.removed}${task.kept ? ", kept" : ""}`
}

async function act(
  label: string,
  work: (id: number) => Promise<unknown>,
  task: AgentTask,
) {
  if (!running || busy || !isCurrent(task)) return
  const id = ++actionId
  busyIdentity = identity(task)
  busy = label
  try {
    await work(id)
  } catch (error) {
    if (id === actionId) toasts.error(extractErrorMessage(error))
  } finally {
    if (id === actionId) {
      busy = ""
      busyIdentity = ""
    }
  }
}

function openNewTask() {
  scopeAtOpen = scope
  requireSetup = false
  formError = ""
  creating = true
}

function startRequest(): AgentTaskStartRequest | undefined {
  const task = text.trim()
  const command = ownCommand.trim()
  if (!task) {
    formError = "Describe the task."
    return
  }
  if (selected === OWN && !command) {
    formError = "Enter the command that runs your agent."
    return
  }
  return {
    workspace: workspaceId,
    task,
    agent: selected === OWN ? `custom=${command}` : selected,
    ...(setupGuard ? { setup: setupGuard } : {}),
    name: suggestCompareName(
      task,
      tasks.map((entry) => entry.name),
    ),
  }
}

async function start(event: SubmitEvent) {
  event.preventDefault()
  if (!creating || startBlocked) return
  const request = startRequest()
  if (!request) return
  const submittedScope = scope
  formError = ""
  const id = ++actionId
  busy = "start"
  try {
    await agentTaskStart(request)
    if (id === actionId && scope === submittedScope) {
      creating = false
      text = ""
    }
  } catch (error) {
    if (id === actionId && scope === submittedScope)
      formError = extractErrorMessage(error)
  } finally {
    if (id === actionId) busy = ""
  }
}

function send(event: SubmitEvent, task: AgentTask) {
  event.preventDefault()
  const key = identity(task)
  const answer = (answers[key] ?? "").trim()
  if (!answer || continuationBlocked || !isCurrent(task)) return
  if (
    task.status === "done" &&
    (!newest || identity(newest) !== key || followUp !== key)
  )
    return
  review = undefined
  act(
    `answer-${task.name}`,
    async (id) => {
      await agentTaskAnswer(task.workspace, task.name, answer, task.questionId)
      if (id === actionId && isCurrent(task)) {
        delete answers[key]
        if (followUp === key) {
          followUp = ""
          void focusDecision("ask")
        }
      }
    },
    task,
  )
}

async function showDiff(task: AgentTask) {
  const key = identity(task)
  const openedScope = scope
  if (key !== reviewKey) return
  await act(
    `diff-${task.name}`,
    async (id) => {
      const next = await agentTaskReview(task.workspace, task.name)
      if (id !== actionId || key !== reviewKey || openedScope !== scope) return
      if (!completeAgentReview(next, task) || !next.id)
        throw new Error(
          "A complete review is unavailable. Update Devsy or review the changes outside Desktop.",
        )
      followUp = ""
      delete answers[key]
      review = { key, scope: openedScope, diff: next.diff, id: next.id }
    },
    task,
  )
}

function closeReview() {
  review = undefined
  void focusDecision("review")
}

function closeFollowUp(key: string) {
  followUp = ""
  delete answers[key]
  void focusDecision("ask")
}

async function decide(
  snapshot: OpenReview | undefined,
  decision: "keep" | "discard",
) {
  const task = newest
  if (!snapshot || snapshot !== activeReview || !task || task.kept || busy)
    return
  if (decision === "keep" && !needsReview(task)) return
  review = undefined
  const work = decision === "keep" ? agentTaskKeep : agentTaskDiscard
  await act(
    `${decision}-${task.name}`,
    () => work(task.workspace, task.name, snapshot.id),
    task,
  )
  if (document.activeElement === document.body)
    await focusDecision("review", snapshot.scope)
}

function confirmDiscard() {
  const snapshot = discarding
  discardOpen = false
  discarding = undefined
  void decide(snapshot, "discard")
}
</script>

<section aria-label="Background agents" data-slot="background-agents" class="space-y-4 rounded-lg border bg-card p-4">
  <div class="flex flex-wrap items-start justify-between gap-3">
    <div class="space-y-1">
      <h2 class="flex items-center gap-2 text-sm font-medium">
        <Moon class="h-4 w-4 text-muted-foreground" aria-hidden="true" />
        Background agents
        <span class="rounded-md border px-1.5 py-0.5 text-[11px] font-normal text-muted-foreground">Experimental</span>
      </h2>
      <p class="text-xs text-muted-foreground">Give an agent a task and close the app. It keeps working while this workspace is running.</p>
    </div>
    {#if !creating}
      <Button size="sm" variant="outline" disabled={continuationBlocked || operationPending || !currentContext} onclick={openNewTask}>
        <Plus class="size-4" aria-hidden="true" />
        New task
      </Button>
    {/if}
  </div>

  {#if creating && scopeAtOpen === scope}
    <form class="space-y-3 border-t pt-3" aria-label="New background task" onsubmit={start}>
      <fieldset disabled={busy === "start"} class="min-w-0 space-y-3">
      <label class="block space-y-1.5">
        <span class="text-sm font-medium">Task</span>
        <textarea
          bind:value={text}
          rows="3"
          placeholder="What should the agent do?"
          class="w-full rounded-md border bg-transparent px-3 py-2 text-sm shadow-xs outline-none placeholder:text-muted-foreground focus-visible:border-ring focus-visible:ring-[3px] focus-visible:ring-ring/50"
        ></textarea>
      </label>
      <div class="flex flex-wrap items-center gap-2" role="group" aria-label="Agent">
        {#each [...choices, { value: OWN, label: "Own command" }] as option (option.value)}
          <button
            type="button"
            aria-pressed={selected === option.value}
            onclick={() => (choice = option.value)}
            class="rounded-md border px-3 py-1.5 text-sm outline-none transition-colors focus-visible:ring-[3px] focus-visible:ring-ring/50 {selected === option.value ? 'border-primary bg-primary text-primary-foreground' : 'bg-background hover:bg-muted'}"
          >
            {option.label}
          </button>
        {/each}
      </div>
      {#if selected === OWN}
        <Input aria-label="Agent command" bind:value={ownCommand} placeholder={'my-agent --task "$DEVSY_TASK"'} class="font-mono text-sm" autocomplete="off" spellcheck={false} />
        <p class="text-xs text-muted-foreground">To ask you something, the command prints the question and exits with status {OWN_WAITING_EXIT}. It runs again with your answer in DEVSY_ANSWER.</p>
      {:else}
        <p class="text-xs text-muted-foreground">The agent must already be signed in inside this workspace. Open it in the terminal once to sign in.</p>
      {/if}
      <div class="space-y-2">
        <label class="flex w-fit items-start gap-2 text-sm font-medium">
          <input type="checkbox" class="mt-0.5 size-4 accent-primary" bind:checked={requireSetup} />
          Require a successful setup run
        </label>
        {#if requireSetup}
          {#if setupAvailable && workspaceUid}
            {#key setupScope}
              <SetupRunPicker bind:this={setupPicker} {setupScope} context={setupContext} {workspaceId} {workspaceUid} />
            {/key}
          {:else}
            <p class="text-xs text-muted-foreground" role="status">
              {operationPending ? "Wait for the workspace operation to finish before choosing a run." : "Setup history needs a running workspace with a known UID in the active context."}
            </p>
          {/if}
        {/if}
      </div>
      </fieldset>
      {#if formError}
        <p class="text-sm font-medium text-destructive [overflow-wrap:anywhere]" role="alert">{formError}</p>
      {/if}
      <div class="flex flex-wrap gap-2">
        <Button type="submit" size="sm" disabled={startBlocked}>
          {#if busy === "start"}<Spinner />{/if}
          Start task
        </Button>
        <Button type="button" size="sm" variant="ghost" disabled={busy === "start"} onclick={() => (creating = false)}>Cancel</Button>
        {#if compareSource && !requireSetup && busy !== "start"}
          <Button variant="link" size="sm" class="ml-auto" href="#/compare?{new URLSearchParams({ source: compareSource, task: text.trim() })}">Use more than one agent</Button>
        {/if}
      </div>
    </form>
  {/if}

  {#if newest}
    <div class="space-y-2">
      <h3 bind:this={currentHeading} tabindex="-1" class="text-xs font-semibold text-muted-foreground focus-visible:outline-ring">Newest task</h3>
      <ul aria-label="Current background task">
        {#each [newest] as task (task.name)}
          {@render taskRow(task, true)}
        {/each}
      </ul>
    </div>
  {/if}
  {#if history.length}
    <div class="space-y-1 border-t pt-3">
      <div class="flex flex-wrap items-center justify-between gap-x-2">
        <h3 class="text-xs font-semibold text-muted-foreground">Task history <span class="font-normal">· {history.length}</span></h3>
        {#if showAll || visibleHistory.length < history.length}
          <Button variant="link" size="xs" onclick={() => (showAll = !showAll)}>{showAll ? "Show fewer" : `Show all ${history.length} earlier tasks`}</Button>
        {/if}
      </div>
      <ul class="divide-y" aria-label="Task history">
        {#each visibleHistory as task (task.name)}
          {@render taskRow(task, false)}
        {/each}
      </ul>
    </div>
  {/if}
</section>

{#snippet taskRow(task: AgentTask, current: boolean)}
  {@const shown = presentAgentTask(task)}
  {@const key = identity(task)}
  {@const linked = linkedTask === task.name}
  {@const snapshot = current ? activeReview : undefined}
  <li
    class="min-w-0 scroll-my-2 space-y-2 focus-visible:outline-ring aria-current:border-l-2 aria-current:border-violet-500 aria-current:pl-3 {current ? 'rounded-lg border bg-muted/20 p-3' : 'px-1 py-2'}"
    data-slot="agent-task"
    data-task={task.name}
    tabindex="-1"
    aria-current={linked ? "true" : undefined}
    {@attach linked ? focusTask : undefined}
  >
    <div class="flex flex-wrap items-center justify-between gap-x-3 gap-y-1">
      <p class="min-w-0 text-xs text-muted-foreground [overflow-wrap:anywhere]"><span class="font-mono text-foreground">{task.name}</span> · Turn {task.turn}</p>
      <StateBadge label={task.discarded ? "Discarded" : task.kept ? "Kept" : shown.label} tone={task.discarded ? "idle" : shown.tone} slot="agent-task-state" state={task.status} />
    </div>
    <p class="text-sm [overflow-wrap:anywhere]" class:font-medium={current}>{task.task}</p>
    <div class="flex flex-wrap items-center gap-x-3 gap-y-1 text-xs text-muted-foreground">
      <span>{task.agent === "custom" ? "Your command" : (task.agent ?? "Agent")} · Started {timeAgo(task.started).toLowerCase()}</span>
      {#if changed(task)}<span class="tabular-nums">{changed(task)}</span>{/if}
      {#if task.stale}
        <span>last known state</span>
        <Button size="xs" variant="outline" onclick={() => agentTaskRefresh().catch(() => {})}>Refresh</Button>
      {/if}
    </div>
    {#if task.status === "waiting" && task.question}
      <div class="space-y-2 rounded-md border border-amber-500/40 bg-amber-500/10 p-2">
        <p class="text-sm [overflow-wrap:anywhere]">{task.question}</p>
        {#if task.options?.length}
          <div class="flex flex-wrap gap-2" role="group" aria-label="Choices for {task.name}">
            {#each task.options as option, choice (choice)}
              <Button variant="outline" size="sm" class="h-auto min-h-8 max-w-full whitespace-normal break-all text-left" disabled={continuationBlocked || task.stale} onclick={() => act(`answer-${task.name}`, () => agentTaskAnswer(task.workspace, task.name, option, task.questionId), task)}>{agentOptionLabel(option)}</Button>
            {/each}
          </div>
        {/if}
        {@render reply(task, key, false)}
      </div>
    {:else if task.error}
      <p class="text-sm text-muted-foreground [overflow-wrap:anywhere]">{task.error}</p>
    {:else if task.lastOutput}
      <p class="truncate font-mono text-xs text-muted-foreground" title={task.lastOutput}>{task.lastOutput}</p>
    {/if}
    {#if !snapshot && (current || task.status === "waiting" || task.status === "running")}
      <div class="flex flex-wrap items-center gap-2 empty:hidden">
        {#if task.status === "running" || task.status === "waiting"}
          <Button size="sm" variant={task.status === "running" ? "outline" : "ghost"} disabled={busy !== "" || !running || !currentContext || task.stale} onclick={() => act(`stop-${task.name}`, () => agentTaskStop(task.workspace, task.name), task)}>
            {#if busy === `stop-${task.name}`}<Spinner />{:else if task.status === "running"}<Square class="size-4" />{/if}
            {task.status === "running" ? "Stop" : "Dismiss question"}
          </Button>
        {/if}
        {#if current && task.status !== "running" && task.files > 0 && !task.discarded}
          <Button bind:ref={reviewButton} size="sm" disabled={busy !== "" || !reviewKey} onclick={() => showDiff(task)}>
            {#if busy === `diff-${task.name}`}<Spinner />{/if}
            Review changes
          </Button>
        {/if}
        {#if current && task.status === "done" && !task.discarded && followUp !== key}
          <Button bind:ref={askButton} size="sm" variant="outline" disabled={continuationBlocked || task.stale} onclick={() => (followUp = key)}>Ask for changes</Button>
        {/if}
        {#if current && ["interrupted", "stopped", "failed", "no_login"].includes(task.status) && !task.discarded}
          <Button size="sm" variant="outline" disabled={continuationBlocked || task.stale} onclick={() => act(`resume-${task.name}`, () => agentTaskResume(task.workspace, task.name), task)}>
            {#if busy === `resume-${task.name}`}<Spinner />{/if}
            Run again
          </Button>
        {/if}
      </div>
    {/if}
    {#if current && followUp === key && !task.stale}
      {@render reply(task, key, true)}
    {/if}
    {#if snapshot}
      <section bind:this={reviewPanel} aria-labelledby={reviewHeadingId} class="min-w-0 space-y-3 border-t pt-3">
        <div>
          <h4 id={reviewHeadingId} tabindex="-1" {@attach focusTask} class="text-sm font-semibold [overflow-wrap:anywhere] focus-visible:outline-ring">Review {task.name} · Turn {task.turn}</h4>
          {#if !task.kept}
            <p class="text-xs text-muted-foreground">Keep or discard this exact diff. If the files change, review them again.</p>
          {/if}
        </div>
        {#if snapshot.diff.trim()}<DiffView diff={snapshot.diff} />{:else}<p class="text-sm text-muted-foreground">No difference from where the task started.</p>{/if}
        <div class="flex flex-wrap items-center gap-2">
          <Button size="sm" variant="outline" onclick={closeReview}><ArrowLeft aria-hidden="true" />Back to task</Button>
          {#if needsReview(task)}
            <Button size="sm" disabled={busy !== ""} onclick={() => decide(snapshot, "keep")}>Keep changes</Button>
          {/if}
          {#if !task.kept}
            <Button bind:ref={discardButton} size="sm" variant="destructive" disabled={busy !== ""} onclick={() => { discarding = snapshot; discardOpen = true }}>
              <Trash2 aria-hidden="true" />Discard
            </Button>
          {/if}
        </div>
      </section>
    {/if}
  </li>
{/snippet}

{#snippet reply(task: AgentTask, key: string, requestChanges: boolean)}
  <form class="flex flex-wrap items-center gap-2" onsubmit={(event) => send(event, task)}>
    {#if requestChanges}
      <Input aria-label={`Changes for ${task.name}`} bind:ref={changeInput} value={answers[key] ?? ""} oninput={(event) => (answers[key] = event.currentTarget.value)} placeholder="What should the agent change?" class="h-8 min-w-36 flex-1 text-sm" />
    {:else}
      <Input aria-label={`Answer for ${task.name}`} disabled={task.stale} value={answers[key] ?? ""} oninput={(event) => (answers[key] = event.currentTarget.value)} placeholder="Your answer" class="h-8 min-w-36 flex-1 text-sm" />
    {/if}
    <Button type="submit" size="sm" disabled={continuationBlocked || task.stale}>
      {#if busy === `answer-${task.name}`}<Spinner />{/if}
      {requestChanges ? "Send request" : "Send"}
    </Button>
    {#if requestChanges}<Button size="sm" variant="ghost" onclick={() => closeFollowUp(key)}>Cancel</Button>{/if}
  </form>
{/snippet}

<Dialog.Root bind:open={discardOpen}>
  <Dialog.Content onCloseAutoFocus={(event) => { event.preventDefault(); discarding = undefined; void focusDecision(activeReview ? "discard" : "review") }}>
    <Dialog.Header>
      <Dialog.Title>Discard the agent's changes</Dialog.Title>
      <Dialog.Description>The folder goes back to how it was when this task started. Anything changed there since then is undone too, including your own edits. Devsy keeps a copy under a git ref.</Dialog.Description>
    </Dialog.Header>
    <Dialog.Footer>
      <Button variant="outline" onclick={() => (discardOpen = false)}>Cancel</Button>
      <Button variant="destructive" onclick={confirmDiscard}>Discard</Button>
    </Dialog.Footer>
  </Dialog.Content>
</Dialog.Root>
