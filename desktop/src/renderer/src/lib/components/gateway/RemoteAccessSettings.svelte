<script lang="ts">
import { onMount } from "svelte"
import { Button } from "$lib/components/ui/button/index.js"
import { badgeVariants } from "$lib/components/ui/badge/index.js"
import { Input } from "$lib/components/ui/input/index.js"
import { Label } from "$lib/components/ui/label/index.js"
import {
  gatewayConfigure,
  gatewayStart,
  gatewayStatus,
  gatewayStop,
} from "$lib/ipc/gateway.js"
import { toasts } from "$lib/stores/toasts.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import type { GatewayConfigureRequest, GatewayStatus } from "$shared/gateway.js"
import { createGatewayPoller } from "./gateway-poller.js"
import {
  DEFAULT_LISTEN_ADDRESS,
  isLoopbackAddress,
  PORT_RULE_HINT,
  validateAdvertisedHost,
  validateListenAddress,
  WORKER_PRESENTATION,
} from "./gateway-state.js"

let status = $state<GatewayStatus | null>(null)
let readError = $state("")

// Pending edits stay until a save succeeds, so polling never overwrites them.
let listenInput = $state("")
let advertiseInput = $state("")
let listenEdited = $state(false)
let advertiseEdited = $state(false)

let saving = $state(false)
let saveError = $state("")
let busy = $state<"" | "start" | "stop">("")
let actionError = $state("")

let savedListen = $derived(
  status?.gateway?.listenAddress ?? DEFAULT_LISTEN_ADDRESS,
)
let savedAdvertise = $derived(status?.gateway?.advertisedHost ?? "")
let listenValue = $derived(listenEdited ? listenInput : savedListen)
let advertiseValue = $derived(advertiseEdited ? advertiseInput : savedAdvertise)

let listenDirty = $derived(listenEdited && listenInput.trim() !== savedListen)
let advertiseDirty = $derived(
  advertiseEdited && advertiseInput.trim() !== savedAdvertise,
)
let listenInvalid = $derived(
  listenDirty ? validateListenAddress(listenInput) : null,
)
let advertiseInvalid = $derived(
  advertiseDirty ? validateAdvertisedHost(advertiseInput) : null,
)
let canSave = $derived(
  !saving &&
    (listenDirty || advertiseDirty) &&
    !listenInvalid &&
    !advertiseInvalid &&
    !(advertiseDirty && advertiseInput.trim() === ""),
)

let worker = $derived(status?.worker)
let presentation = $derived(worker ? WORKER_PRESENTATION[worker.state] : null)
let live = $derived(
  worker?.state === "listening" || worker?.state === "starting",
)
let activeAddress = $derived(worker?.listenAddress ?? savedListen)
let loopback = $derived(
  worker?.state === "listening" && isLoopbackAddress(activeAddress),
)
let warnInterrupt = $derived(listenDirty && live)
let canStart = $derived(
  !busy &&
    !!worker &&
    worker.state !== "listening" &&
    worker.state !== "starting",
)
let canStop = $derived(!busy && !!worker && worker.state !== "disabled")

const poller = createGatewayPoller<GatewayStatus>({
  fetch: (signal) => gatewayStatus(signal),
  onResult: (value) => {
    status = value
    readError = ""
  },
  onError: (err) => {
    readError = extractErrorMessage(err)
  },
})

onMount(() => {
  poller.start()
  // Cancels this reader only. The worker keeps running.
  return () => poller.stop()
})

async function save() {
  const request: GatewayConfigureRequest = {}
  if (listenDirty) request.listen = listenInput.trim()
  if (advertiseDirty) request.advertiseHost = advertiseInput.trim()
  saving = true
  saveError = ""
  try {
    const gateway = await gatewayConfigure(request)
    status = {
      configured: true,
      worker: status?.worker ?? { state: "disabled", appliedGeneration: 0 },
      hostKeyFingerprint: status?.hostKeyFingerprint,
      gateway,
    }
    // Keep an edit typed while the request ran: only clear what was submitted.
    if (request.listen !== undefined && listenInput.trim() === request.listen)
      listenEdited = false
    if (
      request.advertiseHost !== undefined &&
      advertiseInput.trim() === request.advertiseHost
    )
      advertiseEdited = false
    toasts.success("Remote access settings saved")
    poller.refresh()
  } catch (err) {
    saveError = extractErrorMessage(err)
    toasts.error(`Failed to save remote access settings: ${saveError}`)
  } finally {
    saving = false
  }
}

async function runAction(kind: "start" | "stop") {
  busy = kind
  actionError = ""
  try {
    if (kind === "start") await gatewayStart()
    else await gatewayStop()
    poller.refresh()
  } catch (err) {
    actionError = extractErrorMessage(err)
    toasts.error(`Failed to ${kind} remote access: ${actionError}`)
    poller.refresh()
  } finally {
    busy = ""
  }
}
</script>

<section id="remote-access" aria-labelledby="remote-access-heading" class="scroll-mt-6 rounded-lg border p-4 sm:p-6">
  <h2 id="remote-access-heading" class="text-lg font-semibold">Remote access</h2>
  <p class="mt-1 text-xs text-muted-foreground">
    One SSH listener on this computer shares workspaces you choose with named, revocable keys.
    Closing Devsy does not stop it. Stop it here or with <code class="font-mono">devsy gateway stop</code>.
  </p>

  <div class="mt-4 space-y-5">
    <div class="space-y-1.5" aria-live="polite" data-testid="gateway-worker-status">
      <div class="flex flex-wrap items-center gap-2">
        <span class="text-sm text-muted-foreground">Worker</span>
        {#if presentation}
          <span class={badgeVariants({ variant: presentation.variant })} data-testid="gateway-worker-state">{presentation.label}</span>
        {:else}
          <span class={badgeVariants({ variant: "outline" })}>Checking</span>
        {/if}
      </div>
      {#if presentation}
        <p class="text-sm">{presentation.summary}</p>
      {/if}
      {#if worker?.state === "bind-failed" && worker.error}
        <p class="select-text text-sm text-destructive [overflow-wrap:anywhere]" data-testid="gateway-worker-error">{worker.error}</p>
      {:else if worker?.error && worker.state !== "listening"}
        <p class="select-text text-xs text-muted-foreground [overflow-wrap:anywhere]">{worker.error}</p>
      {/if}
      {#if worker?.state === "listening"}
        <p class="text-sm">
          Clients connect to <code class="font-mono">{activeAddress}</code>.
        </p>
      {/if}
      {#if loopback}
        <p class="text-sm text-yellow-600 dark:text-yellow-400" data-testid="gateway-loopback-note">
          This address is loopback: this machine only. Other computers cannot connect. Pick a non-loopback IP to allow them.
        </p>
      {/if}
      {#if readError}
        <p class="text-xs text-yellow-600 dark:text-yellow-400">Could not refresh the worker state: {readError}. Showing the last known state.</p>
      {/if}
    </div>

    {#if status?.hostKeyFingerprint}
      <dl class="text-sm">
        <dt class="text-muted-foreground">Host key fingerprint</dt>
        <dd class="select-text font-mono [overflow-wrap:anywhere]" data-testid="gateway-host-fingerprint">{status.hostKeyFingerprint}</dd>
      </dl>
    {/if}

    <form
      class="space-y-4"
      onsubmit={(e) => {
        e.preventDefault()
        if (canSave) void save()
      }}
    >
      <div class="space-y-1.5">
        <Label for="gateway-listen">Listener address</Label>
        <Input
          id="gateway-listen"
          value={listenValue}
          placeholder={DEFAULT_LISTEN_ADDRESS}
          autocomplete="off"
          spellcheck={false}
          aria-invalid={listenInvalid ? "true" : undefined}
          aria-describedby="gateway-listen-hint"
          oninput={(e) => {
            listenInput = e.currentTarget.value
            listenEdited = true
          }}
        />
        <p id="gateway-listen-hint" class="text-xs text-muted-foreground">
          IP:port, for example 192.168.1.20:22022. The default 127.0.0.1:22022 is reachable from this machine only. {PORT_RULE_HINT}
        </p>
        {#if listenInvalid}
          <p class="text-xs text-destructive" data-testid="gateway-listen-invalid">{listenInvalid}</p>
        {/if}
        {#if warnInterrupt}
          <p role="status" class="text-xs text-yellow-600 dark:text-yellow-400" data-testid="gateway-interrupt-warning">
            The worker is {worker?.state}. Changing the address can interrupt acceptance and disconnect active sessions.
          </p>
        {/if}
      </div>

      <div class="space-y-1.5">
        <Label for="gateway-advertise">Advertised host</Label>
        <Input
          id="gateway-advertise"
          value={advertiseValue}
          placeholder="devbox.example.net"
          autocomplete="off"
          spellcheck={false}
          aria-invalid={advertiseInvalid ? "true" : undefined}
          aria-describedby="gateway-advertise-hint"
          oninput={(e) => {
            advertiseInput = e.currentTarget.value
            advertiseEdited = true
          }}
        />
        <p id="gateway-advertise-hint" class="text-xs text-muted-foreground">
          The name or IP clients put in their SSH config. It does not change what the worker binds.
        </p>
        {#if advertiseInvalid}
          <p class="text-xs text-destructive">{advertiseInvalid}</p>
        {/if}
      </div>

      {#if saveError}
        <p role="alert" class="select-text text-sm text-destructive [overflow-wrap:anywhere]" data-testid="gateway-save-error">
          Not saved: {saveError}. Your changes are still in the form.
        </p>
      {/if}

      <Button type="submit" variant="outline" disabled={!canSave}>
        {saving ? "Saving..." : "Save"}
      </Button>
    </form>

    <div class="flex flex-wrap items-center gap-2 border-t pt-4">
      <Button onclick={() => runAction("start")} disabled={!canStart}>
        {busy === "start" ? "Starting..." : "Start"}
      </Button>
      <Button variant="outline" onclick={() => runAction("stop")} disabled={!canStop}>
        {busy === "stop" ? "Stopping..." : "Stop"}
      </Button>
      <p class="text-xs text-muted-foreground">Stop closes every live connection. Grants are kept.</p>
    </div>
    {#if actionError}
      <p role="alert" class="select-text text-sm text-destructive [overflow-wrap:anywhere]">{actionError}</p>
    {/if}
  </div>
</section>
