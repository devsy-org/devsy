import { describe, expect, it } from "vitest"
import { isAppRoute } from "../../shared/app-route.js"
import {
  isLinkableSource,
  openLinkRoute,
  openLinkSource,
} from "../../shared/open-link.js"

const link = (source: string) =>
  `devsy://open?source=${encodeURIComponent(source)}`

describe("open links", () => {
  it.each([
    "https://github.com/devsy-org/devsy",
    "https://github.com/devsy-org/devsy.git",
    "https://github.com/devsy-org/devsy@main",
    "https://github.com/devsy-org/devsy@pull/12/head",
    "https://github.com/devsy-org/examples@subpath:devsy/jupyter",
    "https://gitlab.example.com:8443/group/sub/repo",
  ])("accepts %s", (source) => {
    expect(openLinkSource(link(source))).toBe(source)
  })

  it.each([
    "",
    "http://github.com/a/b",
    "file:///etc/passwd",
    "/home/user/project",
    "git@github.com:a/b.git",
    "image:alpine",
    "--provider=evil",
    "https://github.com",
    "https:///user:token@example.com/a/b",
    "https:///github.com@evil.example/org/repo",
    "https://user:token@github.com/a/b",
    "https://github.com@evil.example/a",
    "https://github.com/a/b c",
    "https://github.com/a/b\n--debug",
    "https://github.com/a/b?x=1",
    "https://github.com/a/b#x",
    'https://github.com/a/"b',
    "https://github.com/a/b@subpath:../..",
    `https://github.com/a/${"b".repeat(2048)}`,
  ])("rejects %j", (source) => {
    expect(isLinkableSource(source)).toBe(false)
    expect(openLinkRoute(link(source))).toBeUndefined()
  })

  it.each([
    "devsy://delete?source=https://github.com/a/b",
    "https://open?source=https://github.com/a/b",
    "devsy://open",
    "not a url",
  ])("ignores %s", (value) => {
    expect(openLinkSource(value)).toBeNull()
  })

  it("routes to the new workspace form with only the source", () => {
    const route = openLinkRoute(
      `${link("https://github.com/a/b")}&provider=evil&ide=none`,
    )
    expect(route).toBe(
      "/workspaces?create=true&source=https%3A%2F%2Fgithub.com%2Fa%2Fb",
    )
    expect(isAppRoute(route)).toBe(true)
  })
})
