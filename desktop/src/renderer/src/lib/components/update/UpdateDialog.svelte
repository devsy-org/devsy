<script lang="ts">
import DOMPurify from "dompurify"
import * as Dialog from "$lib/components/ui/dialog/index.js"
import { Button } from "$lib/components/ui/button/index.js"
import { Progress } from "$lib/components/ui/progress/index.js"
import {
  checkForUpdates,
  downloadUpdate,
  installUpdate,
} from "$lib/ipc/commands.js"
import {
  updateStatus,
  isChecking,
  lastCheckedAt,
} from "$lib/stores/updates.svelte.js"
import { markUserInitiated } from "./update-toasts.js"
import { fmtMBps, fmtTime } from "./status-copy.js"

let {
  open = $bindable(false),
  autoDownloadEnabled = true,
}: { open?: boolean; autoDownloadEnabled?: boolean } = $props()

const s = $derived(updateStatus())
const lastChecked = $derived(lastCheckedAt())
const sanitizedNotes = $derived(
  (s.state === "available" || s.state === "downloaded") && s.releaseNotes
    ? DOMPurify.sanitize(s.releaseNotes)
    : "",
)

async function onCheck() {
  markUserInitiated()
  await checkForUpdates()
}

async function onDownload() {
  await downloadUpdate()
}

async function onInstall() {
  await installUpdate()
}
</script>

<Dialog.Root bind:open>
	<Dialog.Content class="max-w-lg">
		<Dialog.Header>
			<Dialog.Title>Application Updates</Dialog.Title>
		</Dialog.Header>

		{#if s.state === "checking"}
			<p class="text-sm text-muted-foreground">Checking for updates...</p>
		{:else if s.state === "available"}
			<div class="space-y-3">
				<p class="text-sm">
					<span class="font-medium">Version {s.availableVersion}</span> is available.
				</p>
				{#if sanitizedNotes}
					<div class="prose prose-sm dark:prose-invert max-h-48 overflow-y-auto rounded-md border p-3">
						{@html sanitizedNotes}
					</div>
				{/if}
				{#if autoDownloadEnabled}
					<p class="text-xs text-muted-foreground">Downloading in the background...</p>
				{:else}
					<Button onclick={onDownload}>Download update</Button>
				{/if}
			</div>
		{:else if s.state === "downloading"}
			<div class="space-y-3">
				<p class="text-sm font-medium">Downloading v{s.availableVersion}...</p>
				<Progress value={s.progress.percent} max={100} />
				<p class="text-xs text-muted-foreground">
					{s.progress.percent.toFixed(0)}%{s.progress.bytesPerSecond ? ` at ${fmtMBps(s.progress.bytesPerSecond)}` : ""}
				</p>
			</div>
		{:else if s.state === "downloaded"}
			<div class="space-y-3">
				<p class="text-sm">
					<span class="font-medium">Version {s.availableVersion}</span> is ready to install.
				</p>
				{#if sanitizedNotes}
					<div class="prose prose-sm dark:prose-invert max-h-48 overflow-y-auto rounded-md border p-3">
						{@html sanitizedNotes}
					</div>
				{/if}
				<div class="flex gap-2 justify-end">
					<Button variant="ghost" onclick={() => (open = false)}>Later</Button>
					<Button onclick={onInstall}>Restart</Button>
				</div>
			</div>
		{:else if s.state === "up-to-date" || s.state === "not-available"}
			{#if s.code === "dev-mode"}
				<p class="text-sm text-muted-foreground">Updates are available in packaged builds.</p>
			{:else if s.code === "channel-missing"}
				<div class="space-y-2">
					<p class="text-sm text-muted-foreground">No releases are available on this channel yet.</p>
					{#if lastChecked}
						<p class="text-xs text-muted-foreground">Last checked at {fmtTime(lastChecked)}</p>
					{/if}
					<Button variant="outline" size="sm" onclick={onCheck} disabled={isChecking()}>
						Check Again
					</Button>
				</div>
			{:else if s.code === "not-eligible"}
				<div class="space-y-2">
					<p class="text-sm text-muted-foreground">A newer update is not available for this device yet.</p>
					{#if lastChecked}
						<p class="text-xs text-muted-foreground">Last checked at {fmtTime(lastChecked)}</p>
					{/if}
					<Button variant="outline" size="sm" onclick={onCheck} disabled={isChecking()}>
						Check Again
					</Button>
				</div>
			{:else}
				<div class="space-y-2">
					<p class="text-sm text-muted-foreground">Devsy is up to date.</p>
					{#if lastChecked}
						<p class="text-xs text-muted-foreground">Last checked at {fmtTime(lastChecked)}</p>
					{/if}
					<Button variant="outline" size="sm" onclick={onCheck} disabled={isChecking()}>
						Check Again
					</Button>
				</div>
			{/if}
		{:else if s.state === "error"}
			<div class="space-y-2">
				<p class="text-sm text-destructive">Couldn't check for updates: {s.error}</p>
				<Button variant="outline" size="sm" onclick={onCheck} disabled={isChecking()}>
					Try again
				</Button>
			</div>
		{:else}
			<div class="space-y-2">
				<p class="text-sm text-muted-foreground">No update check has run yet.</p>
				<Button variant="outline" size="sm" onclick={onCheck} disabled={isChecking()}>
					Check for Updates
				</Button>
			</div>
		{/if}
	</Dialog.Content>
</Dialog.Root>
