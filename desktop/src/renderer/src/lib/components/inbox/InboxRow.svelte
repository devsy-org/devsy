<script lang="ts">
import {
  Clock,
  FileDiff,
  LoaderCircle,
  MessageCircleQuestion,
  TriangleAlert,
} from "@lucide/svelte"
import DiffView from "$lib/components/compare/DiffView.svelte"
import ConfirmDialog from "$lib/components/layout/ConfirmDialog.svelte"
import { Button } from "$lib/components/ui/button/index.js"
import { Input } from "$lib/components/ui/input/index.js"
import { Spinner } from "$lib/components/ui/spinner/index.js"
import {
  agentTaskAnswer,
  agentTaskDiff,
  agentTaskDiscard,
  agentTaskKeep,
  agentTaskStop,
} from "$lib/ipc/commands.js"
import type { InboxItem, InboxKind } from "$lib/stores/inbox.js"
import { toasts } from "$lib/stores/toasts.js"
import { extractErrorMessage } from "$lib/utils/error.js"

let { item }: { item: InboxItem } = $props()

const ICONS: Record<InboxKind, { icon: typeof Clock; tone: string }> = {
  question: {
    icon: MessageCircleQuestion,
    tone: "text-amber-600 dark:text-amber-400",
  },
  problem: { icon: TriangleAlert, tone: "text-destructive" },
  changes: { icon: FileDiff, tone: "text-emerald-700 dark:text-emerald-400" },
  working: { icon: LoaderCircle, tone: "text-blue-700 dark:text-blue-400" },
  expiry: { icon: Clock, tone: "text-muted-foreground" },
}

let answer = $state("")
let busy = $state("")
let diff = $state<string>()
let discardOpen = $state(false)

let Icon = $derived(ICONS[item.kind].icon)
let task = $derived(item.task)
let stopped = $derived(item.workspace?.status?.toLowerCase() !== "running")
let blocked = $derived(busy !== "" || stopped)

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

function send(event: SubmitEvent) {
  event.preventDefault()
  const text = answer.trim()
  const current = task
  if (!text || !current) return
  act("answer", async () => {
    await agentTaskAnswer(current.workspace, current.name, text)
    answer = ""
  })
}

function review() {
  const current = task
  if (diff !== undefined || !current) {
    diff = undefined
    return
  }
  act("diff", async () => {
    diff = await agentTaskDiff(current.workspace, current.name)
  })
}
</script>

<li data-slot="inbox-item" class="space-y-3 py-3">
  <div class="flex flex-wrap items-center gap-x-4 gap-y-2">
    <Icon class="size-4 shrink-0 {ICONS[item.kind].tone}" aria-hidden="true" />
    <a href="#{item.href}" class="w-36 shrink-0 truncate text-sm font-medium underline-offset-4 hover:underline">{item.title}</a>
    <div class="min-w-48 flex-1 text-sm [overflow-wrap:anywhere]">
      <p>{item.detail}</p>
      {#if item.note}<p class="text-muted-foreground">{item.note}</p>{/if}
    </div>
    <div class="ml-auto flex items-center gap-2">
      {#if task && item.kind === "question"}
        <form class="flex items-center gap-2" onsubmit={send}>
          <Input aria-label="Answer for {item.title}" bind:value={answer} placeholder="Your answer" class="h-8 w-56 text-sm" />
          <Button type="submit" size="sm" disabled={blocked}>
            {#if busy === "answer"}<Spinner />{/if}
            Send
          </Button>
        </form>
      {:else if task && item.kind === "changes"}
        <Button variant="outline" size="sm" aria-expanded={diff !== undefined} disabled={blocked} onclick={review}>
          {#if busy === "diff"}<Spinner />{/if}
          {diff === undefined ? "Review changes" : "Hide changes"}
        </Button>
        <Button size="sm" disabled={blocked} onclick={() => act("keep", () => agentTaskKeep(task.workspace, task.name))}>Keep</Button>
        <Button variant="ghost" size="sm" disabled={blocked} onclick={() => (discardOpen = true)}>Discard</Button>
      {:else}
        {#if task && item.kind === "working"}
          <Button variant="ghost" size="sm" disabled={blocked} onclick={() => act("stop", () => agentTaskStop(task.workspace, task.name))}>Stop</Button>
        {/if}
        <Button variant="outline" size="sm" href="#{item.href}">{item.action}</Button>
      {/if}
    </div>
  </div>
  {#if task && stopped && (item.kind === "question" || item.kind === "changes")}
    <p class="text-xs text-muted-foreground">Start the workspace to answer or review.</p>
  {/if}
  {#if diff !== undefined}
    {#if diff.trim()}<DiffView {diff} />{:else}<p class="text-sm text-muted-foreground">No difference from where the task started.</p>{/if}
  {/if}
</li>

{#if task}
  <ConfirmDialog
    bind:open={discardOpen}
    title="Discard this task's changes?"
    description="The folder goes back to how it was when this task started. Anything changed there since then is undone too, including your own edits. Devsy keeps a copy under a git ref."
    confirmLabel="Discard changes"
    variant="destructive"
    onconfirm={() => { discardOpen = false; act("discard", () => agentTaskDiscard(task.workspace, task.name)) }}
  />
{/if}
