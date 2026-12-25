<script lang="ts">
import { Spinner } from "$lib/components/ui/spinner/index.js"
import {
  type CompareCandidate,
  type CompareTone,
  presentCandidate,
} from "$shared/compare.js"

let { candidate }: { candidate: Pick<CompareCandidate, "state"> } = $props()

const TONES: Record<CompareTone, string> = {
  active: "border-blue-500/40 bg-blue-500/10 text-blue-700 dark:text-blue-300",
  good: "border-emerald-500/40 bg-emerald-500/10 text-emerald-700 dark:text-emerald-300",
  attention:
    "border-amber-500/40 bg-amber-500/10 text-amber-700 dark:text-amber-300",
  bad: "border-destructive/40 bg-destructive/10 text-destructive",
  idle: "border-border bg-muted text-muted-foreground",
}

let shown = $derived(presentCandidate(candidate))
</script>

<span
  data-slot="candidate-state"
  data-state={candidate.state}
  class="inline-flex items-center gap-1.5 rounded-md border px-2 py-0.5 text-xs font-medium {TONES[shown.tone]}"
>
  {#if shown.tone === "active"}<Spinner class="size-3" />{/if}
  {shown.label}
</span>
