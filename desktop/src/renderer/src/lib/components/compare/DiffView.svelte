<script lang="ts">
let { diff }: { diff: string } = $props()

function tone(line: string): string {
  if (line.startsWith("+++") || line.startsWith("---"))
    return "text-muted-foreground"
  if (line.startsWith("diff --git"))
    return "mt-3 border-t pt-3 font-semibold text-foreground first:mt-0 first:border-t-0 first:pt-0"
  if (line.startsWith("@@")) return "text-blue-700 dark:text-blue-300"
  if (line.startsWith("+"))
    return "bg-emerald-500/10 text-emerald-800 dark:text-emerald-200"
  if (line.startsWith("-"))
    return "bg-red-500/10 text-red-800 dark:text-red-200"
  return "text-foreground/80"
}

let lines = $derived(diff.replace(/\n$/, "").split("\n"))
</script>

<div
  data-slot="diff-view"
  role="region"
  aria-label="Change"
  class="max-h-[32rem] overflow-auto rounded-lg border bg-muted/30 p-3 font-mono text-xs leading-5 select-text"
>
  {#each lines as line, index (index)}
    <div class="whitespace-pre px-1 {tone(line)}">{line || " "}</div>
  {/each}
</div>
