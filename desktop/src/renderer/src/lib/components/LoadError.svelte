<script lang="ts">
import { AlertCircle } from "@lucide/svelte"

let {
  title,
  message,
  class: className = "",
}: { title: string; message: string; class?: string } = $props()
</script>

<div
  class="rounded-lg border border-destructive/40 bg-destructive/5 p-4 text-left {className}"
  role="alert"
>
  <div class="flex items-start gap-3">
    <AlertCircle class="mt-0.5 size-5 shrink-0 text-destructive" />
    <div class="min-w-0 space-y-1">
      <p class="text-sm font-medium">{title}</p>
      <p class="text-sm text-muted-foreground [overflow-wrap:anywhere]">{message}</p>
      <p class="text-xs text-muted-foreground">Devsy keeps trying. Details are in the application logs.</p>
    </div>
  </div>
</div>
