export function paletteFilter(value: string, search: string): number {
  const haystack = value.toLowerCase()
  const words = search.toLowerCase().split(/\s+/).filter(Boolean)
  if (!words.every((word) => haystack.includes(word))) return 0
  if (words.length === 0 || haystack.startsWith(words[0])) return 1
  return 0.5
}
