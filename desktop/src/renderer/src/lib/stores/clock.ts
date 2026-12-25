import { readable } from "svelte/store"

const TICK_MS = 30_000

export const clock = readable(Date.now(), (set) => {
  set(Date.now())
  const timer = setInterval(() => set(Date.now()), TICK_MS)
  return () => clearInterval(timer)
})
