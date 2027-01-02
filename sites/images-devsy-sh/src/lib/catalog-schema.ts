export interface CatalogCategory {
  id: string
  label: string
}

export interface CatalogImage {
  id: string
  ref: string
  name: string
  description?: string
  categories: string[]
  icon?: string
  featured?: boolean
}

export interface CatalogAgent {
  id: string
  name: string
  description?: string
  publisher: "official" | "community"
  command?: string
  task?: string
  signIn?: string
  maintainer: string
  url: string
  features: Record<string, Record<string, unknown>>
}

export interface ImageCatalog {
  version: number
  categories: CatalogCategory[]
  images: CatalogImage[]
  agents?: CatalogAgent[]
}

function isCatalogCategory(value: unknown): value is CatalogCategory {
  if (!value || typeof value !== "object") return false
  const v = value as Partial<CatalogCategory>
  return typeof v.id === "string" && typeof v.label === "string"
}

function isCatalogImage(value: unknown): value is CatalogImage {
  if (!value || typeof value !== "object") return false
  const v = value as Partial<CatalogImage>
  return (
    typeof v.id === "string" &&
    typeof v.ref === "string" &&
    typeof v.name === "string" &&
    (v.description === undefined || typeof v.description === "string") &&
    (v.icon === undefined || typeof v.icon === "string") &&
    (v.featured === undefined || typeof v.featured === "boolean") &&
    Array.isArray(v.categories) &&
    v.categories.every((c) => typeof c === "string")
  )
}

function isPlainObject(value: unknown): value is Record<string, unknown> {
  return !!value && typeof value === "object" && !Array.isArray(value)
}

function isCatalogAgent(value: unknown): value is CatalogAgent {
  if (!isPlainObject(value)) return false
  const v = value as Partial<CatalogAgent>
  return (
    typeof v.id === "string" &&
    typeof v.name === "string" &&
    typeof v.maintainer === "string" &&
    typeof v.url === "string" &&
    (v.publisher === "official" || v.publisher === "community") &&
    (v.description === undefined || typeof v.description === "string") &&
    isPlainObject(v.features) &&
    Object.keys(v.features).length > 0 &&
    Object.values(v.features).every(isPlainObject)
  )
}

export function isImageCatalog(value: unknown): value is ImageCatalog {
  if (!value || typeof value !== "object") return false
  const v = value as Partial<ImageCatalog>
  return (
    typeof v.version === "number" &&
    Array.isArray(v.categories) &&
    v.categories.every(isCatalogCategory) &&
    Array.isArray(v.images) &&
    v.images.every(isCatalogImage) &&
    (v.agents === undefined ||
      (Array.isArray(v.agents) && v.agents.every(isCatalogAgent)))
  )
}
