import { readFileSync } from "node:fs"
import { resolve } from "node:path"
import { describe, expect, it } from "vitest"

const root = resolve(__dirname, "../../..")
const read = (path: string) => readFileSync(resolve(root, path), "utf8")

const fonts = ["@fontsource-variable/geist", "@fontsource-variable/geist-mono"]

describe("third-party notices", () => {
  const notices = read("resources/THIRD_PARTY_NOTICES.txt")

  it.each(fonts)("carries the installed licence text of %s", (font) => {
    expect(notices).toContain(read(`node_modules/${font}/LICENSE`).trim())
  })

  it.each(fonts)("names the installed version of %s", (font) => {
    const { version } = JSON.parse(read(`node_modules/${font}/package.json`))
    expect(notices).toContain(`${font} ${version}`)
  })

  it("is shipped as a packaged resource", () => {
    const builder = read("electron-builder.yml")
    expect(builder).toMatch(
      /from: resources\/THIRD_PARTY_NOTICES\.txt\n\s+to: THIRD_PARTY_NOTICES\.txt/,
    )
  })

  it("is kept out of app.asar", () => {
    const builder = read("electron-builder.yml")
    expect(builder).toMatch(/^ {2}- "!resources\/THIRD_PARTY_NOTICES\.txt"$/m)
  })

  it.each(fonts)("does not ship %s at runtime", (font) => {
    const pkg = JSON.parse(read("package.json"))
    expect(pkg.dependencies).not.toHaveProperty(font)
    expect(pkg.devDependencies).toHaveProperty(font)
  })
})
