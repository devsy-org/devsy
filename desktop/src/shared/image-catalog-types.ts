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
  url?: string
  features: Record<string, Record<string, unknown>>
}

export interface ImageCatalog {
  version: number
  categories: CatalogCategory[]
  images: CatalogImage[]
  agents?: CatalogAgent[]
}

export type CatalogOrigin = "remote" | "cache" | "seed"

export interface LoadCatalogResult {
  catalog: ImageCatalog
  origin: CatalogOrigin
}
