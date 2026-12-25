<script lang="ts">
import ConfirmDialog from "$lib/components/layout/ConfirmDialog.svelte"

let {
  providerName,
  currentVersion,
  latestVersion,
  workspaceCount = 0,
  canRollBack = false,
  open = $bindable(false),
  loading = false,
  onconfirm,
}: {
  providerName: string
  currentVersion?: string
  latestVersion?: string
  workspaceCount?: number
  canRollBack?: boolean
  open?: boolean
  loading?: boolean
  onconfirm: () => void
} = $props()

let alreadyLatest = $derived(
  !!currentVersion && !!latestVersion && currentVersion === latestVersion,
)

let title = $derived.by(() => {
  if (alreadyLatest) return `'${providerName}' is already up to date`
  if (latestVersion) return `Update '${providerName}' to ${latestVersion}?`
  if (currentVersion)
    return `Update '${providerName}' (currently ${currentVersion})?`
  return `Update '${providerName}'?`
})

let affected = $derived.by(() => {
  if (alreadyLatest || workspaceCount === 0) return ""
  const use =
    workspaceCount === 1
      ? "1 workspace uses this provider. It is not changed, and uses the new version the next time Devsy starts, stops or connects to it."
      : `${workspaceCount} workspaces use this provider. They are not changed, and use the new version the next time Devsy starts, stops or connects to them.`
  if (!canRollBack) return ` ${use}`
  return ` ${use} To go back, run 'devsy provider rollback ${providerName}'.`
})

let summary = $derived.by(() => {
  if (alreadyLatest) {
    return `${providerName} is already on ${currentVersion}. Updating will re-fetch and re-initialize the same version.`
  }
  if (currentVersion && latestVersion) {
    return `This will update ${providerName} from ${currentVersion} to ${latestVersion}, then re-initialize it.`
  }
  if (currentVersion) {
    return `Currently on ${currentVersion}. Devsy could not determine the latest version. This will re-fetch the configured source and re-initialize the provider.`
  }
  return "Re-fetch the configured source and re-initialize the provider."
})

let description = $derived(summary + affected)
</script>

<ConfirmDialog
  bind:open
  {title}
  {description}
  confirmLabel="Update"
  variant="default"
  {loading}
  {onconfirm}
/>
