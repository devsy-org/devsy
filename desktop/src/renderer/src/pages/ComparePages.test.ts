import {
  cleanup,
  fireEvent,
  render,
  screen,
  waitFor,
} from "@testing-library/svelte"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import {
  compareCheck,
  compareDiff,
  compareKeep,
  compareList,
  compareMatrix,
  comparePlan,
  compareStart,
  compareStatus,
  imageCatalogGet,
} from "$lib/ipc/commands.js"
import { goto } from "$lib/router.js"
import { activeContext } from "$lib/stores/contexts.js"
import { providers, providersLoading } from "$lib/stores/providers.js"
import type {
  CompareCheckResult,
  CompareMatrixResult,
  ComparePlan,
  Comparison,
} from "$shared/compare.js"
import CompareDetailPage from "./CompareDetailPage.svelte"
import ComparePage from "./ComparePage.svelte"

vi.mock("$lib/ipc/commands.js", () => ({
  compareList: vi.fn(),
  compareStatus: vi.fn(),
  compareCheck: vi.fn(),
  compareMatrix: vi.fn(),
  comparePlan: vi.fn(),
  compareDiff: vi.fn(),
  compareStart: vi.fn(),
  compareKeep: vi.fn(),
  compareResume: vi.fn(),
  compareAnswer: vi.fn(),
  compareCancel: vi.fn(),
  compareDelete: vi.fn(),
  comparePickRepository: vi.fn(),
  imageCatalogRefresh: vi.fn(),
  imageCatalogGet: vi.fn(async () => ({
    origin: "seed",
    catalog: {
      version: 1,
      categories: [],
      images: [],
      agents: [
        ["claude-code", "claude", "Claude Code"],
        ["codex", "codex", "Codex"],
      ].map(([id, task, name]) => ({
        id,
        task,
        name,
        command: task,
        publisher: "official",
        maintainer: "x",
        features: { [`ghcr.io/x/${id}:1`]: {} },
      })),
    },
  })),
}))
vi.mock("$lib/router.js", async () => {
  const { readable } = await import("svelte/store")
  return { goto: vi.fn(), querystring: readable("source=%2Frepo") }
})
vi.mock("$lib/stores/toasts.js", () => ({
  toasts: { success: vi.fn(), error: vi.fn() },
}))

const finished: Comparison = {
  name: "tax",
  created: "2026-01-01T00:00:00Z",
  baseBranch: "main",
  options: {
    task: "Add tax",
    agents: [],
    tries: 1,
    source: "/repo",
    provider: "docker",
  },
  candidates: [
    {
      id: "quick",
      provider: "remote",
      agent: "quick",
      try: 1,
      state: "changed",
      tree: "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      files: 1,
      insertions: 2,
      deletions: 1,
      tests: "failed",
    },
    { id: "slow", agent: "slow", try: 1, state: "no_login" },
  ],
  review: [
    {
      id: "quick",
      files: [{ path: "a.py", status: "modified", added: 2, removed: 1 }],
      watch: ["tests failed"],
    },
  ],
}

describe("compare screens", () => {
  beforeEach(() => {
    vi.resetAllMocks()
    activeContext.set("work")
    providers.set([
      { name: "docker", isDefault: true, state: { initialized: true } },
    ] as never)
    providersLoading.set(false)
    vi.mocked(compareList).mockResolvedValue([finished])
    vi.mocked(compareStatus).mockResolvedValue(finished)
    vi.mocked(compareDiff).mockResolvedValue("+added line\n")
  })
  afterEach(cleanup)

  it("lists comparisons with their state", async () => {
    render(ComparePage)
    expect(await screen.findByText("tax")).toBeTruthy()
    expect(screen.getByText("Ready to review")).toBeTruthy()
    expect(screen.getByText("Not signed in")).toBeTruthy()
  })

  it("opens the form for a repository passed in the address and checks it", async () => {
    render(ComparePage)
    const source = (await screen.findByLabelText(
      "Repository",
    )) as HTMLInputElement
    expect(source.value).toBe("/repo")
    await fireEvent.click(
      screen.getByRole("button", { name: "Start comparison" }),
    )
    expect(await screen.findByRole("alert")).toBeTruthy()
    expect(compareStart).not.toHaveBeenCalled()
  })

  it("offers the shipped agents when the catalog lists none", async () => {
    vi.mocked(imageCatalogGet).mockResolvedValueOnce({
      origin: "remote",
      catalog: { version: 1, categories: [], images: [] },
    })
    render(ComparePage)
    expect(await screen.findByRole("button", { name: "OpenCode" })).toBeTruthy()
  })

  it("starts a comparison and opens it", async () => {
    vi.mocked(compareStart).mockImplementation(async () => {
      vi.mocked(compareList).mockResolvedValue([
        finished,
        { ...finished, name: "add-sales-tax" },
      ])
    })
    render(ComparePage)
    await fireEvent.input(await screen.findByLabelText("Task"), {
      target: { value: "Add sales tax" },
    })
    await fireEvent.click(screen.getByRole("button", { name: "Codex" }))
    await fireEvent.click(
      screen.getByRole("button", { name: "Start comparison" }),
    )
    await waitFor(() =>
      expect(compareStart).toHaveBeenCalledWith(
        expect.objectContaining({
          name: "add-sales-tax",
          source: "/repo",
          task: "Add sales tax",
          agents: ["codex"],
          tries: 1,
        }),
      ),
    )
    await waitFor(() =>
      expect(goto).toHaveBeenCalledWith("/compare/add-sales-tax"),
    )
  })

  it("ignores an older preview even when the form returns to the same inputs", async () => {
    const stale = Promise.withResolvers<ComparePlan>()
    const plan: ComparePlan = {
      name: "fix-test",
      source: "/repo",
      tries: 1,
      hasTests: false,
      parallel: 3,
      candidates: [
        {
          id: "codex",
          agent: "codex",
          try: 1,
          workspace: "cmp-current",
          provider: "docker",
        },
      ],
    }
    vi.mocked(comparePlan)
      .mockReturnValueOnce(stale.promise)
      .mockResolvedValueOnce(plan)
    render(ComparePage)
    const task = await screen.findByLabelText("Task")
    await fireEvent.input(task, { target: { value: "Fix test" } })
    await fireEvent.click(screen.getByRole("button", { name: "Codex" }))
    const preview = screen.getByRole("button", { name: "Preview workspaces" })
    await fireEvent.click(preview)
    await screen.findByText("Checking workspace placement…")
    await fireEvent.input(task, { target: { value: "Another task" } })
    await fireEvent.input(task, { target: { value: "Fix test" } })
    await fireEvent.click(preview)
    await screen.findByText("cmp-current")
    stale.resolve({
      ...plan,
      candidates: [{ ...plan.candidates[0], workspace: "cmp-stale" }],
    })
    await stale.promise
    expect(screen.queryByText("cmp-stale")).toBeNull()
    expect(screen.getByText("cmp-current")).toBeTruthy()
    providers.set([])
    await waitFor(() => expect(screen.queryByText("cmp-current")).toBeNull())
    expect((screen.getByLabelText("Task") as HTMLTextAreaElement).value).toBe(
      "Fix test",
    )
    expect(compareStart).not.toHaveBeenCalled()
  })

  it("shows each candidate, its warnings and its change", async () => {
    render(CompareDetailPage, { params: { name: "tax" } })
    expect(await screen.findByText("Made a change")).toBeTruthy()
    expect(screen.getByText("tests failed")).toBeTruthy()
    expect(screen.getByText("Not signed in")).toBeTruthy()
    expect(screen.getByText("remote")).toBeTruthy()
    expect(screen.getByText("docker")).toBeTruthy()
    await waitFor(() =>
      expect(compareDiff).toHaveBeenCalledWith(
        "tax",
        "quick",
        undefined,
        "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      ),
    )
    expect(await screen.findByText("+added line")).toBeTruthy()
    expect(
      screen.getAllByRole("button", { name: "Keep this one" }),
    ).toHaveLength(1)
  })

  it("runs only on request and clears the result when inputs change", async () => {
    vi.mocked(compareCheck).mockResolvedValue({
      comparison: "tax",
      candidate: "quick",
      tree: "a".repeat(40),
      provider: "docker",
      passed: true,
    })
    render(CompareDetailPage, { params: { name: "tax" } })
    await screen.findByText("+added line")
    expect(compareCheck).not.toHaveBeenCalled()
    await fireEvent.change(screen.getByLabelText("Provider"), {
      target: { value: "docker" },
    })
    await fireEvent.input(screen.getByLabelText("Test command"), {
      target: { value: "npm test" },
    })
    await fireEvent.click(screen.getByRole("button", { name: "Run recheck" }))
    expect(await screen.findByText(/Passed on docker for quick/)).toBeTruthy()
    expect(compareCheck).toHaveBeenCalledWith({
      name: "tax",
      candidate: "quick",
      tree: "a".repeat(40),
      provider: "docker",
      command: "npm test",
    })
    expect(compareKeep).not.toHaveBeenCalled()
    await fireEvent.input(screen.getByLabelText("Test command"), {
      target: { value: "false" },
    })
    expect(screen.queryByText(/Passed on docker for quick/)).toBeNull()
  })

  it.each(["profile", "command", "provider", "tree", "candidate"])(
    "drops an in-flight matrix report after a %s change",
    async (change) => {
      const { promise, resolve } = Promise.withResolvers<CompareMatrixResult>()
      const original = {
        ...finished,
        candidates: [
          finished.candidates[0],
          { ...finished.candidates[0], id: "slow", tree: "b".repeat(40) },
        ],
      }
      vi.mocked(compareStatus).mockResolvedValue(original)
      vi.mocked(compareMatrix).mockReturnValue(promise)
      render(CompareDetailPage, { params: { name: "tax" } })
      await fireEvent.click(
        await screen.findByRole("checkbox", { name: "Check across providers" }),
      )
      const docker = screen.getByRole("checkbox", { name: "docker" })
      await fireEvent.click(docker)
      const command = screen.getByLabelText("Test command")
      await fireEvent.input(command, { target: { value: "npm test" } })
      await fireEvent.click(screen.getByRole("button", { name: "Run recheck" }))
      expect(compareMatrix).toHaveBeenCalledOnce()
      if (change === "profile") {
        activeContext.set("other")
        await waitFor(() =>
          expect(screen.queryByRole("checkbox", { name: "docker" })).toBeNull(),
        )
      } else if (change === "command") {
        await fireEvent.input(command, { target: { value: "false" } })
      } else if (change === "provider") {
        await fireEvent.click(docker)
      } else if (change === "tree") {
        vi.mocked(compareStatus).mockResolvedValue({
          ...original,
          candidates: [
            { ...original.candidates[0], tree: "c".repeat(40) },
            original.candidates[1],
          ],
        })
      } else {
        await fireEvent.click(
          screen.getByRole("button", { name: /^slow .*Tests/ }),
        )
      }
      resolve({
        comparison: "tax",
        candidate: "quick",
        tree: "a".repeat(40),
        passed: true,
        targets: [{ provider: "docker", ran: true, passed: true }],
      })
      if (change === "tree")
        expect(await screen.findByText(/no longer matches/)).toBeTruthy()
      await waitFor(() => expect(screen.queryByText("Checking...")).toBeNull())
      expect(
        screen.queryByRole("list", { name: "Provider results" }),
      ).toBeNull()
      expect(compareKeep).not.toHaveBeenCalled()
    },
  )

  it("allows 16 providers and frees a slot when one is removed", async () => {
    providers.set(
      Array.from({ length: 17 }, (_, index) => ({
        name: `provider-${index}`,
        state: { initialized: true },
      })) as never,
    )
    render(CompareDetailPage, { params: { name: "tax" } })
    await fireEvent.click(
      await screen.findByRole("checkbox", { name: "Check across providers" }),
    )
    const choice = (index: number) =>
      screen.getByRole<HTMLInputElement>("checkbox", {
        name: new RegExp(`^provider-${index}$`),
      })
    for (let index = 0; index < 16; index++)
      await fireEvent.click(choice(index))
    expect(choice(16).disabled).toBe(true)
    await fireEvent.click(choice(0))
    expect(choice(16).disabled).toBe(false)
    await fireEvent.click(choice(16))
    expect(choice(16).checked).toBe(true)
    expect(compareMatrix).not.toHaveBeenCalled()
  })

  it("does not show a discarded or stale check as passing", async () => {
    const { promise, resolve } = Promise.withResolvers<CompareCheckResult>()
    vi.mocked(compareCheck).mockReturnValue(promise)
    render(CompareDetailPage, { params: { name: "tax" } })
    await screen.findByText("+added line")
    await fireEvent.change(screen.getByLabelText("Provider"), {
      target: { value: "docker" },
    })
    await fireEvent.input(screen.getByLabelText("Test command"), {
      target: { value: "npm test" },
    })
    await fireEvent.click(screen.getByRole("button", { name: "Run recheck" }))
    await fireEvent.click(
      screen.getByRole("button", { name: "Discard result" }),
    )
    resolve({
      comparison: "tax",
      candidate: "quick",
      tree: "a".repeat(40),
      provider: "docker",
      passed: true,
    })
    await waitFor(() => expect(screen.queryByText("Checking...")).toBeNull())
    expect(screen.queryByText(/Passed on docker/)).toBeNull()
    vi.mocked(compareCheck).mockResolvedValue({
      comparison: "tax",
      candidate: "quick",
      tree: "a".repeat(40),
      provider: "docker",
      passed: true,
    })
    vi.mocked(compareStatus).mockResolvedValue({
      ...finished,
      candidates: [{ ...finished.candidates[0], tree: "b".repeat(40) }],
    })
    await fireEvent.click(screen.getByRole("button", { name: "Run recheck" }))
    await waitFor(() =>
      expect(screen.queryByText(/Passed on docker/)).toBeNull(),
    )
    expect(await screen.findByText(/no longer matches/)).toBeTruthy()
  })

  it("hides checks when viewing two candidates and discards a late result", async () => {
    const { promise, resolve } = Promise.withResolvers<CompareCheckResult>()
    vi.mocked(compareCheck).mockReturnValue(promise)
    vi.mocked(compareStatus).mockResolvedValue({
      ...finished,
      candidates: [
        finished.candidates[0],
        { ...finished.candidates[0], id: "slow", tree: "b".repeat(40) },
      ],
    })
    render(CompareDetailPage, { params: { name: "tax" } })
    await screen.findByText("+added line")
    await fireEvent.change(screen.getByLabelText("Provider"), {
      target: { value: "docker" },
    })
    await fireEvent.input(screen.getByLabelText("Test command"), {
      target: { value: "npm test" },
    })
    await fireEvent.click(screen.getByRole("button", { name: "Run recheck" }))
    await fireEvent.click(screen.getByRole("button", { name: "slow" }))
    expect(screen.queryByRole("form", { name: "Recheck candidate" })).toBeNull()
    resolve({
      comparison: "tax",
      candidate: "quick",
      tree: "a".repeat(40),
      provider: "docker",
      passed: true,
    })
    await waitFor(() =>
      expect(compareDiff).toHaveBeenCalledWith(
        "tax",
        "quick",
        "slow",
        undefined,
      ),
    )
    expect(screen.queryByText(/Passed on docker/)).toBeNull()
  })

  it("shows failed checks and errors without a pass", async () => {
    vi.mocked(compareCheck)
      .mockResolvedValueOnce({
        comparison: "tax",
        candidate: "quick",
        tree: "a".repeat(40),
        provider: "docker",
        passed: false,
      })
      .mockRejectedValueOnce(new Error("command failed"))
    render(CompareDetailPage, { params: { name: "tax" } })
    await screen.findByText("+added line")
    await fireEvent.change(screen.getByLabelText("Provider"), {
      target: { value: "docker" },
    })
    await fireEvent.input(screen.getByLabelText("Test command"), {
      target: { value: "false" },
    })
    await fireEvent.click(screen.getByRole("button", { name: "Run recheck" }))
    expect(await screen.findByText(/Failed on docker/)).toBeTruthy()
    await fireEvent.click(screen.getByRole("button", { name: "Run recheck" }))
    expect(await screen.findByText("command failed")).toBeTruthy()
    expect(screen.queryByText(/Passed on docker/)).toBeNull()
  })

  it("keeps a candidate only after confirming", async () => {
    vi.mocked(compareKeep).mockResolvedValue()
    render(CompareDetailPage, { params: { name: "tax" } })
    await screen.findByText("+added line")
    await fireEvent.click(
      await screen.findByRole("button", { name: "Keep this one" }),
    )
    expect(compareKeep).not.toHaveBeenCalled()
    await fireEvent.click(await screen.findByRole("button", { name: "Keep" }))
    await waitFor(() =>
      expect(compareKeep).toHaveBeenCalledWith(
        "tax",
        "quick",
        "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
      ),
    )
  })

  it("invalidates approval after a rejected keep", async () => {
    vi.mocked(compareKeep).mockRejectedValue(new Error("candidate changed"))
    render(CompareDetailPage, { params: { name: "tax" } })
    await screen.findByText("+added line")
    await fireEvent.click(screen.getByRole("button", { name: "Keep this one" }))
    await fireEvent.click(await screen.findByRole("button", { name: "Keep" }))
    await waitFor(() =>
      expect(
        (
          screen.getByRole("button", {
            name: "Keep this one",
          }) as HTMLButtonElement
        ).disabled,
      ).toBe(true),
    )
    expect(compareKeep).toHaveBeenCalledTimes(1)
  })

  it("does not approve an unsupported guarded diff", async () => {
    vi.mocked(compareDiff)
      .mockRejectedValueOnce(new Error("unknown flag"))
      .mockResolvedValue("+visible\n")
    render(CompareDetailPage, { params: { name: "tax" } })
    expect(await screen.findByText("+visible")).toBeTruthy()
    expect(
      (
        screen.getByRole("button", {
          name: "Keep this one",
        }) as HTMLButtonElement
      ).disabled,
    ).toBe(true)
    expect(compareKeep).not.toHaveBeenCalled()
  })

  it("does not approve while a guarded diff is loading", async () => {
    vi.mocked(compareDiff).mockImplementation(() => new Promise(() => {}))
    render(CompareDetailPage, { params: { name: "tax" } })
    const button = await screen.findByRole("button", { name: "Keep this one" })
    expect((button as HTMLButtonElement).disabled).toBe(true)
  })

  it("does not approve a candidate without a saved tree", async () => {
    vi.mocked(compareStatus).mockResolvedValue({
      ...finished,
      candidates: [{ ...finished.candidates[0], tree: undefined }],
    })
    render(CompareDetailPage, { params: { name: "tax" } })
    await screen.findByText("+added line")
    expect(
      (
        screen.getByRole("button", {
          name: "Keep this one",
        }) as HTMLButtonElement
      ).disabled,
    ).toBe(true)
  })

  it("clears approval when comparing two candidates", async () => {
    vi.mocked(compareStatus).mockResolvedValue({
      ...finished,
      candidates: [
        finished.candidates[0],
        {
          id: "slow",
          agent: "slow",
          try: 1,
          state: "changed",
          files: 1,
          tree: "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb",
        },
      ],
    })
    render(CompareDetailPage, { params: { name: "tax" } })
    await screen.findByText("+added line")
    await fireEvent.click(screen.getByRole("button", { name: "slow" }))
    await waitFor(() =>
      expect(compareDiff).toHaveBeenCalledWith(
        "tax",
        "quick",
        "slow",
        undefined,
      ),
    )
    expect(
      (
        screen.getAllByRole("button", {
          name: "Keep this one",
        })[0] as HTMLButtonElement
      ).disabled,
    ).toBe(true)
  })

  it("lets the person choose when no provider is the default", async () => {
    providers.set([
      { name: "docker", state: { initialized: true } },
      { name: "kubernetes", state: { initialized: true } },
    ] as never)
    providersLoading.set(false)
    render(ComparePage)
    await fireEvent.input(await screen.findByLabelText("Task"), {
      target: { value: "Add sales tax" },
    })
    await fireEvent.click(screen.getByRole("button", { name: "Codex" }))
    const submit = screen.getByRole("button", { name: "Start comparison" })
    await fireEvent.click(submit)
    expect((await screen.findByRole("alert")).textContent).toContain(
      "Choose a provider",
    )
    expect(compareStart).not.toHaveBeenCalled()
    await fireEvent.click(screen.getByRole("button", { name: "kubernetes" }))
    await fireEvent.click(submit)
    await waitFor(() =>
      expect(compareStart).toHaveBeenCalledWith(
        expect.objectContaining({ provider: "kubernetes" }),
      ),
    )
    providers.set([])
    providersLoading.set(true)
  })

  it("maps providers to candidate IDs and omits unchanged selections", async () => {
    providers.set([
      { name: "docker", isDefault: true, state: { initialized: true } },
      { name: "remote", state: { initialized: true } },
    ] as never)
    render(ComparePage)
    await fireEvent.input(await screen.findByLabelText("Task"), {
      target: { value: "Add tax" },
    })
    await fireEvent.click(screen.getByRole("button", { name: "Codex" }))
    await fireEvent.input(screen.getByLabelText("Tries per agent"), {
      target: { value: "2" },
    })
    await fireEvent.change(screen.getByLabelText("Provider for codex-2"), {
      target: { value: "remote" },
    })
    await fireEvent.click(
      screen.getByRole("button", { name: "Start comparison" }),
    )
    await waitFor(() =>
      expect(compareStart).toHaveBeenCalledWith(
        expect.objectContaining({
          provider: "docker",
          candidateProviders: { "codex-2": "remote" },
        }),
      ),
    )
  })

  it("does not launch if a selected provider becomes unavailable", async () => {
    providers.set([
      { name: "docker", isDefault: true, state: { initialized: true } },
      { name: "remote", state: { initialized: true } },
    ] as never)
    render(ComparePage)
    await fireEvent.input(await screen.findByLabelText("Task"), {
      target: { value: "Add tax" },
    })
    await fireEvent.click(screen.getByRole("button", { name: "Codex" }))
    await fireEvent.change(screen.getByLabelText("Provider for codex"), {
      target: { value: "remote" },
    })
    providers.set([
      { name: "docker", isDefault: true, state: { initialized: true } },
    ] as never)
    await fireEvent.click(
      screen.getByRole("button", { name: "Start comparison" }),
    )
    expect((await screen.findByRole("alert")).textContent).toContain(
      "available provider",
    )
    expect(compareStart).not.toHaveBeenCalled()
  })

  it("asks for a provider before a comparison can start", async () => {
    providers.set([])
    providersLoading.set(false)
    render(ComparePage)
    const start = await screen.findByRole("button", {
      name: "Start comparison",
    })
    expect((start as HTMLButtonElement).disabled).toBe(true)
    expect(screen.getByRole("link", { name: "Go to Providers" })).toBeTruthy()
    providersLoading.set(true)
  })

  it("holds keep while the run is still going", async () => {
    vi.mocked(compareStatus).mockResolvedValue({ ...finished, running: true })
    render(CompareDetailPage, { params: { name: "tax" } })
    const keep = await screen.findByRole("button", { name: "Keep this one" })
    expect((keep as HTMLButtonElement).disabled).toBe(true)
    expect(screen.getByText(/once the other candidates finish/)).toBeTruthy()
  })
})
