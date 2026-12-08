<script lang="ts">
import { untrack } from "svelte"
import ConfirmDialog from "$lib/components/layout/ConfirmDialog.svelte"
import { Button } from "$lib/components/ui/button/index.js"
import { Switch } from "$lib/components/ui/switch/index.js"
import {
  gatewayDisconnect,
  gatewayList,
  gatewayRevoke,
  gatewaySessions,
  gatewaySetWorkspaceAccess,
  gatewayStatus,
} from "$lib/ipc/gateway.js"
import { toasts } from "$lib/stores/toasts.js"
import { extractErrorMessage } from "$lib/utils/error.js"
import { formatTimestamp } from "$lib/utils/time.js"
import type {
  GatewayConnection,
  GatewayGrant,
  GatewayList,
  GatewayStatus,
  GatewayWorkspaceAccess,
  GatewayWorkspaceRef,
} from "$shared/gateway.js"
import AddGrantForm from "./AddGrantForm.svelte"
import ClientConfigPanel from "./ClientConfigPanel.svelte"
import { createGatewayPoller } from "./gateway-poller.js"
import {
  accessFor,
  connectionsFor,
  exposeBlockReason,
  GRANT_STATE_LABELS,
  grantsFor,
  refKey,
} from "./gateway-state.js"

let {
  workspaceId,
  context,
  uid,
  platform = false,
  class: className = "",
}: {
  workspaceId: string
  context: string
  uid: string | undefined
  platform?: boolean
  class?: string
} = $props()

interface Snapshot {
  key: string
  status: GatewayStatus
  list: GatewayList
  sessions: GatewayConnection[]
}

let ref = $derived<GatewayWorkspaceRef | null>(
  uid ? { workspaceId, context, expectedUid: uid } : null,
)
let key = $derived(ref ? refKey(ref) : "")

let snapshot = $state<Snapshot | null>(null)
let readError = $state("")

let grants = $derived(
  ref && snapshot ? grantsFor(snapshot.list.grants, ref) : [],
)
let connections = $derived(
  ref && snapshot ? connectionsFor(snapshot.sessions, ref, grants) : [],
)
let access = $derived(
  ref && snapshot ? accessFor(snapshot.list.workspaces, ref) : undefined,
)
let accessOn = $derived(access?.enabled ?? false)
let blockReason = $derived(
  snapshot ? exposeBlockReason(snapshot.status.configured, grants) : null,
)

let poller: ReturnType<typeof createGatewayPoller<Snapshot>> | null = null

// One reader per workspace identity. Its cleanup aborts that reader only.
$effect(() => {
  const current = ref
  if (!current || platform) return
  const mine = refKey(current)
  untrack(() => {
    snapshot = null
    readError = ""
    accessNotice = ""
    // A click on the previous workspace left the bound switch checked, and it
    // does not follow a snapshot that stays "off".
    switchOn = false
  })
  const reader = createGatewayPoller<Snapshot>({
    fetch: async (signal) => {
      const [status, list] = await Promise.all([
        gatewayStatus(signal),
        gatewayList(signal),
      ])
      // The CLI reports an error for sessions when no worker answers, which
      // would hide grants and the access switch. Only ask a listening worker.
      const sessions =
        status.worker.state === "listening" ? await gatewaySessions(signal) : []
      return { key: mine, status, list, sessions }
    },
    onResult: (value) => {
      if (value.key !== mine) return
      snapshot = value
      readError = ""
    },
    onError: (err) => {
      readError = extractErrorMessage(err)
    },
  })
  poller = reader
  reader.start()
  return () => {
    reader.stop()
    if (poller === reader) poller = null
  }
})

// The switch is bound, so it can drift from the server after a failed change.
let switchOn = $state(false)
$effect(() => {
  switchOn = accessOn
})

let toggling = $state(false)
let accessNotice = $state("")

// The refresh after a change is not awaited. Applying the result here keeps
// the next click from comparing against the pre-change snapshot.
function applyAccess(snapshotKey: string, result: GatewayWorkspaceAccess) {
  if (!snapshot || snapshot.key !== snapshotKey) return
  const others = snapshot.list.workspaces.filter(
    (w) =>
      !(w.context === result.context && w.workspaceUid === result.workspaceUid),
  )
  snapshot = {
    ...snapshot,
    list: { ...snapshot.list, workspaces: [...others, result] },
  }
}

async function setAccess(enabled: boolean) {
  if (!ref || toggling || enabled === accessOn) return
  const mine = key
  toggling = true
  accessNotice = ""
  try {
    applyAccess(mine, await gatewaySetWorkspaceAccess({ ...ref, enabled }))
    // The view may now show another workspace: its notice is not this one's.
    if (key === mine) {
      accessNotice = enabled
        ? "Remote access to this workspace is on."
        : "Remote access to this workspace is off. Active access was closed."
      poller?.refresh()
    }
  } catch (err) {
    toasts.error(
      `Failed to turn remote access ${enabled ? "on" : "off"}: ${extractErrorMessage(err)}`,
    )
    switchOn = accessOn
  } finally {
    toggling = false
  }
}

let revokeTarget = $state<GatewayGrant | null>(null)
let revokeOpen = $state(false)
let revoking = $state(false)

function askRevoke(grant: GatewayGrant) {
  revokeTarget = grant
  revokeOpen = true
}

async function confirmRevoke() {
  const target = revokeTarget
  if (!target) return
  revoking = true
  try {
    await gatewayRevoke({ grantId: target.id })
    toasts.success(`Revoked key access for ${target.label}`)
    revokeOpen = false
    poller?.refresh()
  } catch (err) {
    toasts.error(`Failed to revoke key access: ${extractErrorMessage(err)}`)
  } finally {
    revoking = false
  }
}

let disconnecting = $state<string>("")

async function disconnect(connection: GatewayConnection) {
  disconnecting = connection.id
  try {
    await gatewayDisconnect({ connectionId: connection.id })
    poller?.refresh()
  } catch (err) {
    toasts.error(`Failed to disconnect: ${extractErrorMessage(err)}`)
  } finally {
    disconnecting = ""
  }
}

function grantLabel(id: string): string {
  return grants.find((g) => g.id === id)?.label ?? "Unknown key"
}

function onGranted(grant: GatewayGrant) {
  toasts.success(
    `Added key access for ${grant.label}. Turn on Expose remotely to use it.`,
  )
  poller?.refresh()
}
</script>

<section
  aria-labelledby="workspace-expose-title"
  class="min-w-0 rounded-xl border bg-card p-5 {className}"
  data-testid="expose-remotely"
>
  <h2 id="workspace-expose-title" class="font-semibold">Expose remotely</h2>

  {#if platform}
    <p class="mt-3 text-sm text-muted-foreground">Remote access covers local workspaces. This workspace is managed by a platform.</p>
  {:else if !ref}
    <p class="mt-3 text-sm text-muted-foreground">Workspace identity is not available yet. Try again shortly.</p>
  {:else}
    <div class="mt-3 space-y-5">
      <div class="space-y-1.5">
        <div class="flex items-center gap-3">
          <Switch
            aria-label="Expose remotely"
            bind:checked={switchOn}
            onCheckedChange={(v) => void setAccess(v)}
            disabled={toggling || !snapshot || (!accessOn && blockReason !== null)}
          />
          <span class="text-sm font-medium" aria-hidden="true">{accessOn ? "On" : "Off"}</span>
        </div>
        <div aria-live="polite" class="space-y-1">
          {#if !accessOn && blockReason}
            <p class="text-xs text-muted-foreground" data-testid="expose-block-reason">{blockReason}</p>
          {/if}
          {#if accessOn}
            <p class="text-xs text-muted-foreground">Turning this off closes active access to this workspace.</p>
          {/if}
          {#if accessNotice}
            <p class="text-xs">{accessNotice}</p>
          {/if}
          {#if readError}
            <p class="text-xs text-yellow-600 dark:text-yellow-400">Could not refresh remote access: {readError}. Showing the last known state.</p>
          {/if}
        </div>
      </div>

      <div class="space-y-2">
        <h3 class="text-sm font-medium">Key access</h3>
        <p class="text-xs text-muted-foreground">
          Each key runs as one fixed non-root container user. Connecting starts this workspace's existing container if it is stopped.
        </p>
        {#if !snapshot}
          <p class="text-sm text-muted-foreground">Loading...</p>
        {:else if grants.length === 0}
          <p class="text-sm text-muted-foreground">No keys yet.</p>
        {:else}
          <ul class="space-y-3">
            {#each grants as grant (grant.id)}
              <li class="space-y-2 rounded-lg border p-3 text-sm" data-testid="gateway-grant">
                <div class="flex flex-wrap items-start justify-between gap-2">
                  <div class="min-w-0 space-y-0.5">
                    <p class="font-medium [overflow-wrap:anywhere]">{grant.label}</p>
                    <p class="text-xs text-muted-foreground">Runs as <span class="font-mono">{grant.user}</span> (uid {grant.uid}, gid {grant.gid})</p>
                    <p class="select-text font-mono text-xs [overflow-wrap:anywhere]">{grant.fingerprint}</p>
                    <p class="text-xs" data-testid="gateway-grant-state">{GRANT_STATE_LABELS[grant.state]}</p>
                  </div>
                  {#if grant.state !== "revoked"}
                    <Button
                      type="button"
                      variant="outline"
                      size="sm"
                      aria-label="Revoke key access for {grant.label}"
                      onclick={() => askRevoke(grant)}
                    >
                      Revoke key access
                    </Button>
                  {/if}
                </div>
                {#if grant.state !== "revoked"}
                  <ClientConfigPanel grantId={grant.id} label={grant.label} />
                {/if}
              </li>
            {/each}
          </ul>
        {/if}

        {#key key}
          <AddGrantForm workspace={ref} {onGranted} />
        {/key}
      </div>

      <div class="space-y-2">
        <h3 class="text-sm font-medium">Live connections</h3>
        <p class="text-xs text-muted-foreground">
          Disconnect ends the connection. Processes already started in the container keep running. The key can connect again until you revoke it.
        </p>
        {#if connections.length === 0}
          <p class="text-sm text-muted-foreground">No live connections.</p>
        {:else}
          <ul class="space-y-2">
            {#each connections as connection (connection.id)}
              <li class="flex flex-wrap items-center justify-between gap-2 rounded-lg border p-3 text-sm" data-testid="gateway-connection">
                <div class="min-w-0">
                  <p class="[overflow-wrap:anywhere]">
                    {grantLabel(connection.grantId)} from <span class="font-mono">{connection.remoteAddress}</span>
                  </p>
                  <p class="text-xs text-muted-foreground">{connection.phase}, since {formatTimestamp(connection.startedAt)}</p>
                </div>
                <Button
                  type="button"
                  variant="outline"
                  size="sm"
                  disabled={disconnecting === connection.id}
                  aria-label="Disconnect {connection.remoteAddress}"
                  onclick={() => disconnect(connection)}
                >
                  Disconnect
                </Button>
              </li>
            {/each}
          </ul>
        {/if}
      </div>
    </div>
  {/if}
</section>

<ConfirmDialog
  bind:open={revokeOpen}
  title="Revoke key access"
  description={revokeTarget
    ? `This permanently revokes "${revokeTarget.label}" and closes every live connection that uses it. To allow the same key again, add a new key access. Processes already started in the container keep running.`
    : ""}
  confirmLabel="Revoke"
  loading={revoking}
  onconfirm={confirmRevoke}
/>
