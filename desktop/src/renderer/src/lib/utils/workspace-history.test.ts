import { afterEach, describe, expect, it } from "vitest"
import type { Workspace } from "$lib/types/index.js"
import {
  lastUsedProvider,
  loadLaunchHistory,
  recentSourceLabel,
  recentSources,
  recordLaunch,
} from "./workspace-history.js"

const launch = { type: "git" as const, ide: "none", agents: [] }

const workspaces: Workspace[] = [
  {
    id: "old",
    provider: { name: "docker" },
    source: { gitRepository: "github.com/acme/api" },
    lastUsed: "2026-01-01T00:00:00Z",
  },
  {
    id: "new",
    provider: { name: "kubernetes" },
    source: { gitRepository: "github.com/acme/web" },
    lastUsed: "2026-02-01T00:00:00Z",
  },
  { id: "image", source: { image: "alpine:3" } },
]

afterEach(() => localStorage.clear())

describe("workspace history", () => {
  it("lists launched and existing repositories once, newest first", () => {
    recordLaunch({ ...launch, value: "https://github.com/acme/api.git" })

    expect(recentSources("git", workspaces, loadLaunchHistory())).toEqual([
      "https://github.com/acme/api.git",
      "github.com/acme/web",
    ])
    expect(recentSources("image", workspaces, loadLaunchHistory())).toEqual([
      "alpine:3",
    ])
  })

  it("does not store a repository URL that carries a password", () => {
    recordLaunch({ ...launch, value: "https://me:token@example.com/repo" })

    expect(loadLaunchHistory().sources).toEqual([])
  })

  it("remembers the editor and agents of the last launch", () => {
    recordLaunch({
      type: "git",
      value: "github.com/acme/api",
      ide: "zed",
      agents: ["claude-code"],
    })

    expect(loadLaunchHistory()).toMatchObject({
      ide: "zed",
      agents: ["claude-code"],
    })
  })

  it("survives unreadable storage", () => {
    localStorage.setItem("devsy-workspace-launch-history", "{")

    expect(loadLaunchHistory()).toEqual({
      sources: [],
      ide: "none",
      agents: [],
    })
  })

  it("shortens repository URLs for display", () => {
    expect(recentSourceLabel("git", "https://github.com/acme/api.git")).toBe(
      "github.com/acme/api",
    )
    expect(recentSourceLabel("local", "/home/me/api")).toBe("/home/me/api")
  })

  it("finds the provider used most recently among those available", () => {
    expect(lastUsedProvider(workspaces, ["docker", "kubernetes"])).toBe(
      "kubernetes",
    )
    expect(lastUsedProvider(workspaces, ["docker"])).toBe("docker")
    expect(lastUsedProvider(workspaces, ["ssh"])).toBe("")
  })
})
