<script lang="ts">
import { Tabs as TabsPrimitive } from "bits-ui"
import { cn } from "$lib/utils.js"

let {
  ref = $bindable(null),
  class: className,
  ...restProps
}: TabsPrimitive.ContentProps = $props()
</script>

<TabsPrimitive.Content
	bind:ref
	data-slot="tabs-content"
	class={cn("text-sm flex-1 rounded-md outline-none focus-visible:ring-3 focus-visible:ring-ring/50", className)}
	{...restProps}
/>
