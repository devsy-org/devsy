<script lang="ts">
import {
  Clock,
  FileDiff,
  LoaderCircle,
  MessageCircleQuestion,
  TriangleAlert,
} from "@lucide/svelte"
import { tick } from "svelte"
import { get } from "svelte/store"
import DiffView from "$lib/components/compare/DiffView.svelte"
import ConfirmDialog from "$lib/components/layout/ConfirmDialog.svelte"
import { Button } from "$lib/components/ui/button/index.js"
import { Input } from "$lib/components/ui/input/index.js"
import { Spinner } from "$lib/components/ui/spinner/index.js"
import {
  agentTaskAnswer,
  agentTaskReview,
  agentTaskDiscard,
  agentTaskKeep,
  agentTaskOutput,
  agentTaskRefresh,
  agentTaskStop,
  workspaceExtend,
} from "$lib/ipc/commands.js"
import { agentTasks } from "$lib/stores/agent-tasks.js"
import type { InboxItem, InboxKind } from "$lib/stores/inbox.js"
import { toasts } from "$lib/stores/toasts.js"
import { reloadWorkspaces } from "$lib/stores/workspaces.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import {
  agentOptionLabel,
  completeAgentReview,
  type AgentTask,
} from "$shared/agent-tasks.js"

interface Props {
  item: InboxItem
  hidden?: boolean
  reviewing?: boolean
  onReview?: (open: boolean) => void
}

let { item, hidden = false, reviewing = false, onReview }: Props = $props()
const reviewPanelId = $props.id()

const ICONS: Record<InboxKind, typeof Clock> = {
  question: MessageCircleQuestion,
  problem: TriangleAlert,
  changes: FileDiff,
  working: LoaderCircle,
  expiry: Clock,
}

let answer = $state("")
let busy = $state("")
let diff = $state<string>()
let reviewId = $state("")
let reviewError = $state("")
let reviewTrigger = $state<HTMLElement | null>(null)
let reviewPanel = $state<HTMLElement>()
let reviewHeading = $state<HTMLHeadingElement>()
let reviewGeneration = 0
let discardOpen = $state(false)
let discardKey = ""
let output = $state<string>()
let watching = $state(false)
let outputElement = $state<HTMLPreElement>()
let following = true

let Icon = $derived(ICONS[item.kind])
let tone = $derived(
  item.group === "waiting" ? "text-warning" : "text-muted-foreground",
)
let task = $derived(item.task)
let stopped = $derived(item.workspace?.status?.toLowerCase() !== "running")
let blocked = $derived(busy !== "" || stopped || !!task?.stale)
let answerBlocked = $derived(
  blocked ||
    (item.kind === "question" &&
      $agentTasks.tasks.some(
        (other) =>
          other.workspace === task?.workspace && other.status === "running",
      )),
)

function isCurrent(current: AgentTask): boolean {
  const latest = get(agentTasks).tasks.find(
    (other) =>
      other.workspace === current.workspace && other.name === current.name,
  )
  return (
    !!latest &&
    !latest.stale &&
    latest.started === current.started &&
    latest.turn === current.turn &&
    latest.status === current.status &&
    latest.kept === current.kept &&
    latest.discarded === current.discarded &&
    latest.questionId === current.questionId &&
    latest.question === current.question
  )
}

function mutate(
  label: string,
  current: AgentTask,
  work: () => Promise<unknown>,
) {
  if (blocked || !isCurrent(current)) return
  void act(label, work)
}

async function act(label: string, work: () => Promise<unknown>) {
  busy = label
  try {
    await work()
  } catch (error) {
    toasts.error(extractErrorMessage(error))
  } finally {
    busy = ""
  }
}

const OUTPUT_REFRESH_MS = 3000
const FOLLOW_SLACK_PX = 8
const WEEK_HOURS = 7 * 24

function discard() {
  discardOpen = false
  const current = task
  if (
    !current ||
    !decisionReady ||
    discardKey !== reviewKey ||
    !isCurrent(current)
  )
    return
  const id = reviewId
  reviewId = ""
  diff = undefined
  reviewGeneration++
  mutate("discard", current, () =>
    agentTaskDiscard(current.workspace, current.name, id),
  )
}

$effect(() => {
  const current = task
  if (!watching || !current || current.stale) return
  let live = true
  let timer: ReturnType<typeof setTimeout>
  const read = async () => {
    try {
      const text = await agentTaskOutput(current.workspace, current.name)
      if (live && isCurrent(current)) output = text
    } catch (error) {
      if (live && isCurrent(current)) output = extractErrorMessage(error)
    }
    if (live) timer = setTimeout(read, OUTPUT_REFRESH_MS)
  }
  void read()
  return () => {
    live = false
    clearTimeout(timer)
  }
})

$effect(() => {
  if (outputElement && output !== undefined && following)
    outputElement.scrollTop = outputElement.scrollHeight
})

function trackFollowing(event: Event) {
  const element = event.currentTarget as HTMLElement
  following =
    element.scrollHeight - element.scrollTop - element.clientHeight <
    FOLLOW_SLACK_PX
}

function toggleOutput() {
  following = true
  watching = !watching
  output = undefined
}

function keepLonger() {
  const workspace = item.workspace
  if (!workspace?.expiresAt) return
  act("extend", async () => {
    await workspaceExtend(workspace.id, WEEK_HOURS)
    await reloadWorkspaces()
  })
}

function reply(text: string) {
  const current = task
  if (!text || !current || answerBlocked || !isCurrent(current)) return
  act("answer", async () => {
    await agentTaskAnswer(
      current.workspace,
      current.name,
      text,
      current.questionId,
    )
    answer = ""
  })
}

function send(event: SubmitEvent) {
  event.preventDefault()
  reply(answer.trim())
}

let reviewKey = $derived(
  !task || stopped || task.stale
    ? ""
    : JSON.stringify([
        $agentTasks.context,
        task.workspace,
        task.name,
        task.started,
        task.turn,
        task.status,
        task.kept,
        task.discarded,
      ]),
)

let reviewOpen = $derived(reviewing && !hidden && !!reviewKey)
let decisionReady = $derived(
  reviewOpen && !blocked && !!reviewId && diff !== undefined,
)

$effect(() => {
  if (!reviewKey || !reviewOpen) return
  return () => {
    reviewGeneration++
    diff = undefined
    reviewId = ""
    reviewError = ""
    discardOpen = false
  }
})

function revealReview() {
  reviewPanel?.scrollIntoView?.({ block: "nearest" })
}

async function showReview() {
  onReview?.(true)
  await tick()
  revealReview()
  void review()
}

function closeReview() {
  onReview?.(false)
  reviewTrigger?.focus()
}

function review() {
  const current = task
  if (!current || !reviewOpen || blocked || !isCurrent(current)) return
  const generation = reviewGeneration
  reviewHeading?.focus({ preventScroll: true })
  reviewError = ""
  act("diff", async () => {
    try {
      const result = await agentTaskReview(current.workspace, current.name)
      if (generation !== reviewGeneration || !isCurrent(current) || stopped)
        return
      if (!completeAgentReview(result, current))
        throw new Error(
          "A complete review is unavailable. Update Devsy or review the changes outside Desktop.",
        )
      diff = result.diff
      reviewId = result.id ?? ""
      await tick()
      if (reviewPanel?.contains(document.activeElement)) revealReview()
    } catch (error) {
      if (generation === reviewGeneration)
        reviewError = extractErrorMessage(error)
    }
  })
}

function keep(current: AgentTask) {
  if (!decisionReady || !isCurrent(current)) return
  const id = reviewId
  reviewId = ""
  diff = undefined
  reviewGeneration++
  mutate("keep", current, () =>
    agentTaskKeep(current.workspace, current.name, id),
  )
}
</script>

<li data-slot="inbox-item" class="space-y-2 py-2.5" {hidden}>
  <div class="flex flex-wrap items-center gap-x-3 gap-y-2">
    <Icon class="size-4 shrink-0 {tone}" aria-hidden="true" />
    <div class="grid min-w-0 flex-[1_1_18rem] gap-x-3 gap-y-0.5 text-sm [overflow-wrap:anywhere] sm:grid-cols-[8rem_minmax(0,1fr)]">
      <a href="#{item.href}" class="w-fit font-medium underline-offset-4 hover:underline">{item.title}</a>
      <div>
        <p>{item.detail}</p>
        {#if item.note}<p class="text-xs text-muted-foreground">{item.note}</p>{/if}
        {#if task?.stale}<p class="text-warning">Last known state</p>{/if}
      </div>
    </div>
    <div class="ml-auto flex min-w-0 max-w-full flex-wrap items-center justify-end gap-1.5">
      {#if task?.stale}
        <Button variant="outline" size="sm" disabled={busy !== ""} onclick={() => act("refresh", agentTaskRefresh)}>Refresh</Button>
      {/if}
      {#if task && item.kind === "question"}
        <form class="flex min-w-0 max-w-full items-center gap-1.5" onsubmit={send}>
          <Input aria-label="Answer for {item.title}" disabled={task.stale} bind:value={answer} placeholder="Your answer" class="h-7 w-40 min-w-0 text-sm" />
          <Button type="submit" size="sm" disabled={answerBlocked}>
            {#if busy === "answer"}<Spinner />{/if}
            Send
          </Button>
        </form>
        <Button variant="ghost" size="sm" aria-label="Dismiss the question from {item.title}" disabled={blocked} onclick={() => mutate("stop", task, () => agentTaskStop(task.workspace, task.name))}>Dismiss</Button>
      {:else if task && item.kind === "changes"}
        <Button bind:ref={reviewTrigger} variant="outline" size="sm" aria-expanded={reviewOpen} aria-controls={reviewOpen ? reviewPanelId : undefined} disabled={blocked && !reviewOpen} onclick={reviewOpen ? closeReview : showReview}>
          {reviewOpen ? "Hide changes" : "Review changes"}
        </Button>
      {:else}
        {#if item.kind === "expiry"}
          <Button size="sm" disabled={busy !== ""} onclick={keepLonger}>
            {#if busy === "extend"}<Spinner />{/if}
            Keep a week longer
          </Button>
        {/if}
        {#if task && item.kind === "working"}
          <Button variant="outline" size="sm" aria-expanded={watching} disabled={stopped || task.stale} onclick={toggleOutput}>
            {watching ? "Hide output" : "Watch output"}
          </Button>
          <Button variant="ghost" size="sm" disabled={blocked} onclick={() => mutate("stop", task, () => agentTaskStop(task.workspace, task.name))}>Stop</Button>
        {/if}
        <Button variant="outline" size="sm" href="#{item.href}">{item.action}</Button>
      {/if}
    </div>
  </div>
  {#if task && item.kind === "question" && task.options?.length}
    <div class="flex flex-wrap gap-1.5 pl-7" role="group" aria-label="Choices for {item.title}">
      {#each task.options as option, index (index)}
        <Button variant="outline" size="sm" class="h-auto min-h-8 whitespace-normal break-all text-left" disabled={answerBlocked} onclick={() => reply(option)}>{agentOptionLabel(option)}</Button>
      {/each}
    </div>
  {/if}
  {#if task && stopped && (item.kind === "question" || item.kind === "changes")}
    <p class="text-xs text-muted-foreground">Start the workspace to answer or review.</p>
  {/if}
  {#if watching}
    <pre bind:this={outputElement} onscroll={trackFollowing} aria-label="Output of {item.title}" class="max-h-64 overflow-auto rounded-md border bg-muted/40 p-3 font-mono text-xs whitespace-pre-wrap">{output === undefined ? "Loading output..." : output || "No output yet."}</pre>
  {/if}
  {#if reviewOpen && task}
    <section bind:this={reviewPanel} id={reviewPanelId} aria-labelledby="{reviewPanelId}-heading" class="scroll-my-2 space-y-3 rounded-lg border border-l-2 border-l-violet-500 bg-card p-3 [&_[data-slot=diff-view]]:max-h-[min(32rem,45vh)]">
      <div class="flex flex-wrap items-start justify-between gap-2">
        <div class="min-w-0 [overflow-wrap:anywhere]">
          <h3 bind:this={reviewHeading} id="{reviewPanelId}-heading" tabindex="-1" class="w-fit rounded-sm text-sm font-semibold focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-ring">Review {task.name}</h3>
          <p class="mt-0.5 text-xs text-muted-foreground">{item.title} · Turn {task.turn}</p>
        </div>
        <div class="flex flex-wrap items-center gap-1.5">
          <Button variant="ghost" size="sm" onclick={closeReview}>Back to queue</Button>
          {#if diff !== undefined}
            <Button variant="destructive" size="sm" disabled={!decisionReady} onclick={() => { discardKey = reviewKey; discardOpen = true }}>Discard</Button>
            <Button size="sm" disabled={!decisionReady} onclick={() => keep(task)}>Keep</Button>
          {:else if !busy}
            <Button variant="outline" size="sm" onclick={review}>Review again</Button>
          {/if}
        </div>
      </div>
      {#if diff !== undefined}
        <p class="text-xs text-muted-foreground">Keep or Discard applies to this snapshot. If it changes, review it again.</p>
        {#if diff.trim()}<DiffView {diff} />{:else}<p class="text-sm text-muted-foreground">No difference from where the task started.</p>{/if}
      {:else if reviewError}
        <p role="alert" class="text-sm text-warning">{reviewError}</p>
      {:else if busy}
        <p role="status" class="flex items-center gap-2 text-sm text-muted-foreground"><Spinner />{busy === "diff" ? "Loading changes…" : "Applying decision…"}</p>
      {/if}
    </section>
  {/if}
</li>

{#if task}
  <ConfirmDialog
    bind:open={discardOpen}
    title="Discard this task's changes?"
    description="The folder goes back to how it was when this task started. Anything changed there since then is undone too, including your own edits. Devsy keeps a copy under a git ref."
    confirmLabel="Discard changes"
    variant="destructive"
    onconfirm={discard}
  />
{/if}
