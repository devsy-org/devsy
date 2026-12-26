<script lang="ts">
import StateBadge from "$lib/components/compare/StateBadge.svelte"
import { type CompareCandidate, presentCandidate } from "$shared/compare.js"

let { candidate }: { candidate: Pick<CompareCandidate, "state"> } = $props()

let shown = $derived(presentCandidate(candidate))
</script>

<StateBadge label={shown.label} tone={shown.tone} slot="candidate-state" state={candidate.state} />
