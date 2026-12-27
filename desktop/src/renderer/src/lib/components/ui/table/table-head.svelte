<script lang="ts">
import { cn, type WithElementRef } from "$lib/utils.js"
import type { HTMLThAttributes } from "svelte/elements"

let {
  ref = $bindable(null),
  class: className,
  children,
  ...restProps
}: WithElementRef<HTMLThAttributes> = $props()
</script>

<th
	bind:this={ref}
	data-slot="table-head"
	class={cn(
		"text-muted-foreground font-mono text-[11px] uppercase tracking-wider h-9 bg-clip-padding px-2 text-start align-middle font-normal whitespace-nowrap [&:has([role=checkbox])]:pe-0",
		className
	)}
	{...restProps}
>
	{@render children?.()}
</th>
