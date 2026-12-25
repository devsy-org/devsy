export function timeAgo(timestamp?: string): string {
  if (!timestamp) return "Unknown"
  const diff = Date.now() - new Date(timestamp).getTime()
  return formatElapsedTime(diff)
}

export function timeAgoMs(ts: number): string {
  const diff = Date.now() - ts
  return formatElapsedTime(diff)
}

function formatElapsedTime(diff: number): string {
  const minutes = Math.floor(diff / 60000)
  if (minutes < 1) return "Just now"
  if (minutes < 60) return `${minutes}m ago`
  const hours = Math.floor(minutes / 60)
  if (hours < 24) return `${hours}h ago`
  const days = Math.floor(hours / 24)
  return `${days}d ago`
}

export function formatTimestamp(ts: string): string {
  try {
    return new Date(ts).toLocaleString()
  } catch {
    return ts
  }
}

export function timeUntil(timestamp: string, now = Date.now()): string {
  const diff = new Date(timestamp).getTime() - now
  if (Number.isNaN(diff)) return ""
  if (diff <= 0) return "now"
  const minutes = Math.ceil(diff / 60000)
  if (minutes < 60) return `in ${minutes}m`
  const hours = Math.round(minutes / 60)
  if (hours < 48) return `in ${hours}h`
  return `in ${Math.round(hours / 24)}d`
}
