import { fireEvent, render } from "@testing-library/svelte"
import { tick } from "svelte"
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest"
import type {
  CommandProgress,
  Provider,
  WorkspaceStatus,
} from "$lib/types/index.js"

const workspaceUp = vi.fn()
const workspaceRefresh = vi.fn()
const providerProfiles = vi.fn().mockResolvedValue([])
const onCommandProgress = vi.fn()
const onWorkspaceStatus = vi.fn()

const latestHooks = vi.hoisted(() =>
  vi.fn(async (..._args: unknown[]): Promise<unknown> => ({ settled: true })),
)
vi.mock("$lib/ipc/commands.js", () => ({
  workspaceUp: (...args: unknown[]) => workspaceUp(...args),
  workspaceRefresh: (...args: unknown[]) => workspaceRefresh(...args),
  providerProfiles: (...args: unknown[]) => providerProfiles(...args),
  openDirectoryDialog: vi.fn(),
  workspaceLogLatestHooks: (...args: unknown[]) => latestHooks(...args),
  getHostPlatform: vi.fn().mockResolvedValue("linux/arm64"),
  getImagePlatforms: vi.fn().mockResolvedValue(["linux/amd64", "linux/arm64"]),
}))

vi.mock("$lib/stores/imageCatalog.js", async () => {
  const { writable } = await import("svelte/store")
  const actual = await vi.importActual<
    typeof import("$lib/stores/imageCatalog.js")
  >("$lib/stores/imageCatalog.js")
  return {
    imageCatalog: writable({
      images: [],
      categories: [],
      agents: [
        {
          id: "claude-code",
          name: "Claude Code",
          publisher: "official",
          maintainer: "Anthropic",
          features: {
            "ghcr.io/anthropics/devcontainer-features/claude-code:1": {},
          },
        },
      ],
      loading: false,
    }),
    loadImageCatalog: vi.fn(),
    filterImages: actual.filterImages,
    agentFeatures: actual.agentFeatures,
    isImageCompatible: actual.isImageCompatible,
  }
})

vi.mock("$lib/ipc/events.js", () => ({
  onCommandProgress: (...args: unknown[]) => onCommandProgress(...args),
  onWorkspaceStatus: (...args: unknown[]) => onWorkspaceStatus(...args),
}))

vi.mock("$lib/stores/providers.js", async () => {
  const { writable } = await import("svelte/store")
  return { providers: writable<Provider[]>([]) }
})

vi.mock("$lib/stores/workspaces.js", async () => {
  const { writable } = await import("svelte/store")
  return {
    workspaces: writable<{ id: string }[]>([]),
    workspaceJobs: writable({}),
  }
})

vi.mock("$lib/stores/toasts.js", () => ({
  toasts: { success: vi.fn(), error: vi.fn(), info: vi.fn() },
}))

vi.mock("$lib/router.js", () => ({
  goto: vi.fn(),
  push: vi.fn(),
  replace: vi.fn(),
  router: {},
  location: { subscribe: () => () => {} },
}))

import { providers } from "$lib/stores/providers.js"
import { workspaceJobs, workspaces } from "$lib/stores/workspaces.js"
import WorkspaceWizard from "./WorkspaceWizard.svelte"

function makeProvider(name: string, initialized = true): Provider {
  return { name, version: "0.1.0", state: { initialized } }
}

async function flushAsync() {
  await new Promise((r) => setTimeout(r, 30))
  await tick()
  await tick()
}

let progressCallback: ((progress: CommandProgress) => void) | null = null
let statusCallback: ((status: WorkspaceStatus) => void) | null = null

async function advanceToReview(getByText: (t: string) => HTMLElement) {
  // provider
  await fireEvent.click(getByText("docker"))
  await flushAsync()
  await fireEvent.click(getAllContinue()[0])
  await flushAsync()
  // source: choose template (sets source)
  await fireEvent.click(getByText("Python"))
  await flushAsync()
  await fireEvent.click(getActiveContinue(getByText))
  await flushAsync()
  // ide
  await fireEvent.click(getActiveContinue(getByText))
  await flushAsync()
}

// Helpers
function getAllContinue(): HTMLElement[] {
  // Multiple "Continue" buttons can exist (advanced toggle text differs);
  // return a list and pick the first enabled non-disabled one.
  const all = Array.from(document.querySelectorAll("button")).filter(
    (b) => b.textContent?.trim() === "Continue",
  ) as HTMLElement[]
  return all
}

function getActiveContinue(_: (t: string) => HTMLElement): HTMLElement {
  const candidates = Array.from(document.querySelectorAll("button")).filter(
    (b) =>
      b.textContent?.trim() === "Continue" &&
      !(b as HTMLButtonElement).disabled,
  ) as HTMLElement[]
  return candidates[0]
}

function getLaunchButton(): HTMLButtonElement {
  return Array.from(document.querySelectorAll("button")).find(
    (button) => button.textContent?.trim() === "Launch",
  ) as HTMLButtonElement
}

describe("WorkspaceWizard", () => {
  beforeEach(() => {
    workspaceUp.mockReset()
    workspaceRefresh.mockReset().mockResolvedValue(undefined)
    onCommandProgress.mockReset()
    onWorkspaceStatus.mockReset()
    providers.set([])
    workspaces.set([])
    ;(workspaceJobs as { set: (v: unknown) => void }).set({})
    progressCallback = null
    statusCallback = null

    onCommandProgress.mockImplementation(
      async (cb: (progress: CommandProgress) => void) => {
        progressCallback = cb
        return () => {
          progressCallback = null
        }
      },
    )
    onWorkspaceStatus.mockImplementation(
      async (cb: (status: WorkspaceStatus) => void) => {
        statusCallback = cb
        return () => {
          statusCallback = null
        }
      },
    )

    workspaceUp.mockImplementation(async () => {
      await new Promise((r) => setTimeout(r, 5))
      return "cmd-1"
    })
  })

  afterEach(() => {
    vi.clearAllMocks()
    document.body.innerHTML = ""
  })

  it("renders the provider step by default", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, getByRole, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    expect(getByText("Choose a Provider")).toBeTruthy()
    expect(getByRole("heading", { name: "Create Workspace" })).toBeTruthy()
    expect(getByRole("list", { name: "Workspace creation steps" })).toBeTruthy()
    expect(
      getByRole("progressbar", { name: "Step 1 of 5: Provider" }),
    ).toBeTruthy()
    expect(
      document.querySelector('[aria-current="step"]')?.textContent,
    ).toContain("Provider")
    expect(
      getByRole("button", { name: "docker" }).getAttribute("aria-pressed"),
    ).toBe("false")
    unmount()
  })

  it("associates source inputs with labels and exposes the selected template", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, getByLabelText, getByRole, unmount } = render(
      WorkspaceWizard,
      { props: { open: true } },
    )
    await flushAsync()
    await fireEvent.click(getByText("docker"))
    await fireEvent.click(getActiveContinue(getByText))
    await flushAsync()

    expect(getByLabelText("Repository URL *")).toBeTruthy()
    const pythonTemplate = getByText("Python").closest(
      "button",
    ) as HTMLButtonElement
    expect(pythonTemplate).toBeTruthy()
    await fireEvent.click(pythonTemplate)
    await flushAsync()
    expect(pythonTemplate.getAttribute("aria-pressed")).toBe("true")
    expect(
      (getByLabelText("Repository URL *") as HTMLInputElement).value,
    ).toContain("vscode-remote-try-python")

    await fireEvent.click(
      getByRole("button", { name: "Show advanced options" }),
    )
    expect(getByLabelText("Dev container source")).toBeTruthy()
    unmount()
  })

  it("lets the user edit reviewed provider and source without launching", async () => {
    providers.set([makeProvider("docker"), makeProvider("ssh")])
    const { getByText, getByLabelText, getByRole, unmount } = render(
      WorkspaceWizard,
      {
        props: { open: true },
      },
    )
    await flushAsync()
    await fireEvent.click(getByRole("button", { name: "docker" }))
    await flushAsync()
    await fireEvent.click(getByText("Continue", { exact: true }))
    await flushAsync()
    const sourceInput = getByLabelText("Repository URL *") as HTMLInputElement
    const longSource = `https://example.test/team/${"workspace-path-segment/".repeat(8)}application`
    await fireEvent.input(sourceInput, {
      target: { value: longSource },
    })
    await fireEvent.click(getByText("Continue", { exact: true }))
    await flushAsync()
    await fireEvent.click(getByText("Continue", { exact: true }))
    await flushAsync()

    expect(getByText(longSource)).toBeTruthy()
    expect(workspaceUp).not.toHaveBeenCalled()

    await fireEvent.click(getByRole("button", { name: "Edit source" }))
    await flushAsync()
    expect((getByLabelText("Repository URL *") as HTMLInputElement).value).toBe(
      longSource,
    )

    await fireEvent.click(getByText("Continue", { exact: true }))
    await flushAsync()
    await fireEvent.click(getByText("Continue", { exact: true }))
    await flushAsync()
    await fireEvent.click(getByRole("button", { name: "Edit provider" }))
    await flushAsync()
    await fireEvent.click(getByRole("button", { name: "ssh" }))
    await flushAsync()
    expect(
      getByRole("button", { name: "ssh" }).getAttribute("aria-pressed"),
    ).toBe("true")
    await fireEvent.click(getByText("Continue", { exact: true }))
    await flushAsync()
    await fireEvent.click(getByText("Continue", { exact: true }))
    await flushAsync()
    await fireEvent.click(getByText("Continue", { exact: true }))
    await flushAsync()

    expect(getByText("ssh")).toBeTruthy()
    expect(workspaceUp).not.toHaveBeenCalled()
    unmount()
  })

  it("hard-blocks when there are zero initialized providers", async () => {
    providers.set([makeProvider("docker", false)])
    const { getByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    expect(
      getByText(/At least one initialized provider is required/i),
    ).toBeTruthy()
    const continueBtn = Array.from(document.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Continue",
    ) as HTMLButtonElement
    expect(continueBtn).toBeTruthy()
    expect(continueBtn.disabled).toBe(true)
    unmount()
  })

  it("only shows initialized providers on the provider step", async () => {
    providers.set([makeProvider("docker", true), makeProvider("ssh", false)])
    const { queryByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    expect(queryByText("docker")).not.toBeNull()
    expect(queryByText("ssh")).toBeNull()
    unmount()
  })

  it("advances from provider to source after selecting and continuing", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await fireEvent.click(getByText("docker"))
    await flushAsync()
    await fireEvent.click(getActiveContinue(getByText))
    await flushAsync()
    expect(getByText("Choose a Source")).toBeTruthy()
    unmount()
  })

  it("source step requires a non-empty source to continue", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await fireEvent.click(getByText("docker"))
    await flushAsync()
    await fireEvent.click(getActiveContinue(getByText))
    await flushAsync()

    // On source step, with empty source, no Continue should be enabled
    const enabled = getActiveContinue(getByText)
    expect(enabled).toBeUndefined()
    unmount()
  })

  it("rejects a repository URL with spaces and continues on Enter", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, getByPlaceholderText, queryByText, unmount } = render(
      WorkspaceWizard,
      { props: { open: true } },
    )
    await flushAsync()
    await fireEvent.click(getByText("docker"))
    await fireEvent.click(getAllContinue()[0])
    await flushAsync()
    const url = getByPlaceholderText("github.com/org/repo")

    await fireEvent.input(url, { target: { value: "not a url" } })
    expect(getByText("A repository URL cannot contain spaces.")).toBeTruthy()
    await fireEvent.keyDown(url, { key: "Enter" })
    expect(queryByText("Choose an IDE")).toBeNull()

    await fireEvent.input(url, { target: { value: "github.com/org/repo" } })
    await fireEvent.keyDown(url, { key: "Enter" })
    await flushAsync()
    expect(getByText("Choose an IDE")).toBeTruthy()
    unmount()
  })

  it("template selection populates the source field", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await fireEvent.click(getByText("docker"))
    await flushAsync()
    await fireEvent.click(getActiveContinue(getByText))
    await flushAsync()

    await fireEvent.click(getByText("Python"))
    await flushAsync()

    const input = document.querySelector(
      'input[placeholder*="github.com/org/repo"]',
    ) as HTMLInputElement
    expect(input.value).toContain("vscode-remote-try-python")
    unmount()
  })

  it("defaults to git source type and accepts a repo url", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, getByLabelText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await fireEvent.click(getByText("docker"))
    await flushAsync()
    await fireEvent.click(getActiveContinue(getByText))
    await flushAsync()

    expect(getByText("Choose a Source")).toBeTruthy()

    const repoInput = document.querySelector(
      'input[placeholder*="github.com/org/repo"]',
    ) as HTMLInputElement
    expect(repoInput).toBeTruthy()
    await fireEvent.input(repoInput, {
      target: { value: "https://github.com/org/repo" },
    })
    await flushAsync()

    await fireEvent.click(getActiveContinue(getByText))
    await flushAsync()

    expect(getByText("Choose an IDE")).toBeTruthy()
    expect(getByLabelText("IDE (optional)")).toBeTruthy()
    expect(getByText(/select “None” to open the workspace later/i)).toBeTruthy()
    unmount()
  })

  it.each([
    ["Local Directory", "/var/home/dev/Projects/Backend", "Local Directory *"],
    ["Git Repository", "https://example.com/Backend.git", "Repository URL *"],
  ])(
    "derives a valid ID from %s without changing the source",
    async (tab, source, label) => {
      providers.set([makeProvider("docker")])
      const { getByText, getByLabelText, unmount } = render(WorkspaceWizard, {
        props: { open: true },
      })
      await flushAsync()
      await fireEvent.click(getByText("docker"))
      await fireEvent.click(getActiveContinue(getByText))
      await flushAsync()
      if (tab === "Local Directory")
        await fireEvent.click(getByText("Local Directory"))
      await fireEvent.input(getByLabelText(label), {
        target: { value: source },
      })
      await fireEvent.click(getActiveContinue(getByText))
      await flushAsync()
      await fireEvent.click(getActiveContinue(getByText))
      await flushAsync()
      expect(
        (document.querySelector("#workspace-name") as HTMLInputElement).value,
      ).toBe("backend")
      await fireEvent.click(getLaunchButton())
      await flushAsync()
      expect(workspaceUp).toHaveBeenCalledWith(
        expect.objectContaining({ workspaceId: "backend", source }),
      )
      unmount()
    },
  )

  it("shows the image picker when the Image tab is selected", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await fireEvent.click(getByText("docker"))
    await flushAsync()
    await fireEvent.click(getActiveContinue(getByText))
    await flushAsync()

    await fireEvent.click(getByText("Image"))
    await flushAsync()

    const searchInput = document.querySelector(
      'input[placeholder*="Search images"]',
    ) as HTMLInputElement
    expect(searchInput).toBeTruthy()
    unmount()
  })

  it("review step auto-suggests a unique name when the derived id conflicts", async () => {
    providers.set([makeProvider("docker")])
    workspaces.set([{ id: "python" }])
    const { getByText, queryByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await advanceToReview(getByText)

    const heading = document.querySelector("h2")
    expect(heading?.textContent).toBe("Review")

    // Conflicting derived name ("python") should have been replaced with a
    // generated unique name, not surface the "already exists" warning.
    expect(queryByText(/already exists/i)).toBeNull()

    const nameInput = document.querySelector(
      'input[placeholder*="derived from source"]',
    ) as HTMLInputElement
    expect(nameInput.value).not.toBe("")
    expect(nameInput.value).not.toBe("python")

    const launchBtn = Array.from(document.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Launch",
    ) as HTMLButtonElement
    expect(launchBtn.disabled).toBe(false)
    unmount()
  })

  it.each(["Backend", "back_end", "back.end", "back end", "a".repeat(49)])(
    "blocks invalid explicit ID %s with an accessible rule",
    async (id) => {
      providers.set([makeProvider("docker")])
      const { getByText, unmount } = render(WorkspaceWizard, {
        props: { open: true },
      })
      await flushAsync()
      await advanceToReview(getByText)
      const input = document.querySelector(
        "#workspace-name",
      ) as HTMLInputElement
      await fireEvent.input(input, { target: { value: id } })
      await flushAsync()
      expect(input.value).toBe(id)
      expect(input.getAttribute("aria-invalid")).toBe("true")
      expect(input.getAttribute("aria-describedby")).toBe(
        "workspace-name-invalid",
      )
      expect(getByText(/1-48 lowercase letters/)).toBeTruthy()
      expect(getLaunchButton().disabled).toBe(true)
      expect(workspaceUp).not.toHaveBeenCalled()
      unmount()
    },
  )

  it("blocks Launch when the user edits the name into a conflict", async () => {
    providers.set([makeProvider("docker")])
    workspaces.set([{ id: "python" }])
    const { getByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await advanceToReview(getByText)

    const nameInput = document.querySelector(
      'input[placeholder*="derived from source"]',
    ) as HTMLInputElement
    await fireEvent.input(nameInput, { target: { value: "python" } })
    await flushAsync()

    expect(getByText(/already exists/i)).toBeTruthy()
    const launchBtn = Array.from(document.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Launch",
    ) as HTMLButtonElement
    expect(launchBtn.disabled).toBe(true)
    unmount()
  })

  describe("display label and SSH alias", () => {
    const field = (id: string) =>
      document.querySelector(`#${id}`) as HTMLInputElement

    async function reviewStep() {
      providers.set([makeProvider("docker")])
      const view = render(WorkspaceWizard, { props: { open: true } })
      await flushAsync()
      await advanceToReview(view.getByText)
      return view
    }

    it("prefills label and alias from the proposed ID without sending them", async () => {
      const { unmount } = await reviewStep()
      expect(field("workspace-display-label").value).toBe("python")
      expect(field("workspace-ssh-alias").value).toBe("python")
      await fireEvent.click(getLaunchButton())
      await flushAsync()
      expect(workspaceUp).toHaveBeenCalledOnce()
      const args = workspaceUp.mock.calls[0][0]
      expect(args.workspaceId).toBe("python")
      expect(args.displayName).toBeUndefined()
      expect(args.sshHostAlias).toBeUndefined()
      unmount()
    })

    it("follows the proposed ID until the user edits the field", async () => {
      const { unmount } = await reviewStep()
      await fireEvent.input(field("workspace-name"), {
        target: { value: "renamed" },
      })
      await flushAsync()
      expect(field("workspace-display-label").value).toBe("renamed")
      await fireEvent.input(field("workspace-display-label"), {
        target: { value: "My Python Box" },
      })
      await fireEvent.input(field("workspace-name"), {
        target: { value: "again" },
      })
      await flushAsync()
      expect(field("workspace-display-label").value).toBe("My Python Box")
      unmount()
    })

    it("sends explicit values verbatim, independent of the internal ID", async () => {
      workspaces.set([{ id: "python" }])
      const { unmount } = await reviewStep()
      const generatedId = field("workspace-name").value
      expect(generatedId).not.toBe("python")
      await fireEvent.input(field("workspace-display-label"), {
        target: { value: "  Python Box  " },
      })
      await fireEvent.input(field("workspace-ssh-alias"), {
        target: { value: "pybox" },
      })
      await flushAsync()
      await fireEvent.click(getLaunchButton())
      await flushAsync()
      expect(workspaceUp).toHaveBeenCalledWith(
        expect.objectContaining({
          workspaceId: generatedId,
          displayName: "Python Box",
          sshHostAlias: "pybox",
        }),
      )
      unmount()
    })

    it("shows label conflicts before launch and blocks Launch", async () => {
      workspaces.set([{ id: "other", displayName: "Taken" } as never])
      const { unmount } = await reviewStep()
      await fireEvent.input(field("workspace-display-label"), {
        target: { value: "taken" },
      })
      await flushAsync()
      const input = field("workspace-display-label")
      expect(input.getAttribute("aria-invalid")).toBe("true")
      expect(input.getAttribute("aria-describedby")).toContain(
        "workspace-display-label-error",
      )
      expect(
        document.querySelector("#workspace-display-label-error")?.textContent,
      ).toContain("other")
      expect(getLaunchButton().disabled).toBe(true)
      unmount()
    })

    it("reports a conflict for the default label and accepts a distinct label", async () => {
      workspaces.set([{ id: "other", displayName: "Python" }])
      const { unmount } = await reviewStep()
      expect(field("workspace-name").value).toBe("python")
      expect(field("workspace-display-label").value).toBe("python")
      expect(
        document.querySelector("#workspace-display-label-error")?.textContent ??
          "",
      ).toContain('already used by workspace "other"')
      expect(getLaunchButton().disabled).toBe(true)

      await fireEvent.input(field("workspace-display-label"), {
        target: { value: "Python Box" },
      })
      await flushAsync()
      expect(getLaunchButton().disabled).toBe(false)
      await fireEvent.click(getLaunchButton())
      await flushAsync()
      expect(workspaceUp).toHaveBeenCalledWith(
        expect.objectContaining({
          workspaceId: "python",
          displayName: "Python Box",
        }),
      )
      unmount()
    })

    it("shows alias conflicts and validation errors before launch", async () => {
      workspaces.set([{ id: "other", sshHostAlias: "dev" } as never])
      const { unmount } = await reviewStep()
      await fireEvent.input(field("workspace-ssh-alias"), {
        target: { value: "dev" },
      })
      await flushAsync()
      expect(
        document.querySelector("#workspace-ssh-alias-error")?.textContent,
      ).toContain("already used")
      expect(getLaunchButton().disabled).toBe(true)
      await fireEvent.input(field("workspace-ssh-alias"), {
        target: { value: "Bad.Alias" },
      })
      await flushAsync()
      expect(field("workspace-ssh-alias").getAttribute("aria-invalid")).toBe(
        "true",
      )
      expect(getLaunchButton().disabled).toBe(true)
      await fireEvent.input(field("workspace-ssh-alias"), {
        target: { value: "fresh" },
      })
      await flushAsync()
      expect(getLaunchButton().disabled).toBe(false)
      unmount()
    })

    it("blocks Launch when the resolved ID is another workspace's SSH alias", async () => {
      workspaces.set([{ id: "other", sshHostAlias: "python" } as never])
      const { unmount } = await reviewStep()
      expect(field("workspace-name").value).toBe("python")
      expect(
        document.querySelector("#workspace-name-host-conflict")?.textContent,
      ).toContain('already used by workspace "other"')
      expect(field("workspace-name").getAttribute("aria-invalid")).toBe("true")
      expect(getLaunchButton().disabled).toBe(true)
      await fireEvent.input(field("workspace-name"), {
        target: { value: "fresh-id" },
      })
      await flushAsync()
      expect(document.querySelector("#workspace-name-host-conflict")).toBeNull()
      expect(getLaunchButton().disabled).toBe(false)
      unmount()
    })

    it("blocks Launch when the resolved ID is another workspace's preferred host", async () => {
      workspaces.set([
        { id: "other", preferredSSHHost: "python.devsy" } as never,
      ])
      const { unmount } = await reviewStep()
      expect(
        document.querySelector("#workspace-name-host-conflict"),
      ).not.toBeNull()
      expect(getLaunchButton().disabled).toBe(true)
      unmount()
    })
  })

  it("registers the progress listener before awaiting workspaceUp", async () => {
    providers.set([makeProvider("docker")])
    let listenerRegisteredBeforeUp = false
    onCommandProgress.mockImplementation(async (cb) => {
      progressCallback = cb
      if (!workspaceUp.mock.calls.length) {
        listenerRegisteredBeforeUp = true
      }
      return () => {}
    })

    const { getByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await advanceToReview(getByText)

    const launchBtn = Array.from(document.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Launch",
    ) as HTMLButtonElement
    await fireEvent.click(launchBtn)
    await flushAsync()

    expect(listenerRegisteredBeforeUp).toBe(true)
    expect(workspaceUp).toHaveBeenCalled()
    unmount()
  })

  it("streamed log lines appear in the launch step", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, queryByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await advanceToReview(getByText)

    const launchBtn = Array.from(document.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Launch",
    ) as HTMLButtonElement
    await fireEvent.click(launchBtn)
    await flushAsync()

    progressCallback?.({
      commandId: "cmd-1",
      message: "Building workspace...",
      done: false,
    } as CommandProgress)
    await flushAsync()

    await fireEvent.click(getByText("View logs"))
    await flushAsync()
    expect(queryByText(/Building workspace/)).not.toBeNull()
    unmount()
  })

  it("retains structured lifecycle history while launching", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await advanceToReview(getByText)

    const launchBtn = Array.from(document.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Launch",
    ) as HTMLButtonElement
    await fireEvent.click(launchBtn)
    await flushAsync()

    statusCallback?.({
      commandId: "cmd-1",
      workspaceId: "python",
      phase: "resolving_config",
      operationId: "op-1",
      state: "started",
    })
    await flushAsync()
    statusCallback?.({
      commandId: "cmd-1",
      workspaceId: "python",
      phase: "resolving_config",
      operationId: "op-1",
      state: "succeeded",
      durationMs: 200,
    })
    statusCallback?.({
      commandId: "cmd-1",
      workspaceId: "python",
      phase: "preparing_devcontainer",
      operationId: "op-2",
      state: "started",
    })
    statusCallback?.({
      commandId: "cmd-1",
      workspaceId: "python",
      phase: "building_image",
      operationId: "op-3",
      parentOperationId: "op-2",
      state: "started",
    })
    await flushAsync()

    expect(document.body.textContent).toContain("Resolving configuration")
    expect(document.body.textContent).toContain("Preparing dev container")
    expect(document.body.textContent).toContain("Building image")
    expect(document.querySelector('[aria-busy="true"]')).not.toBeNull()
    unmount()
  })

  it("shows exactly one failure surface when the job journal reports failure", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, queryByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await advanceToReview(getByText)

    const launchBtn = Array.from(document.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Launch",
    ) as HTMLButtonElement
    await fireEvent.click(launchBtn)
    await flushAsync()

    statusCallback?.({
      commandId: "cmd-1",
      workspaceId: "python",
      phase: "building_image",
      state: "started",
    })
    await flushAsync()
    ;(workspaceJobs as { set: (v: unknown) => void }).set({
      python: {
        commandId: "cmd-1",
        activity: "creating",
        state: "failed",
        phase: "building_image",
        error: "provider exploded",
      },
    })
    await flushAsync()

    expect(queryByText(/provider exploded/)).not.toBeNull()
    expect(document.querySelector('[role="status"]')).toBeNull()
    unmount()
  })

  it("does not report readiness from command success before reconciliation", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, getByRole, queryByText, unmount } = render(
      WorkspaceWizard,
      {
        props: { open: true },
      },
    )
    await flushAsync()
    await advanceToReview(getByText)

    const launchBtn = Array.from(document.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Launch",
    ) as HTMLButtonElement
    await fireEvent.click(launchBtn)
    await flushAsync()

    progressCallback?.({
      commandId: "cmd-1",
      done: true,
      success: true,
    })
    await flushAsync()

    expect(
      getByRole("heading", { name: "Confirming workspace status" }),
    ).toBeTruthy()
    expect(queryByText("Workspace ready")).toBeNull()
    expect(queryByText("Open Workspace")).toBeNull()
    unmount()
  })

  it("ignores a terminal job from a different launch command", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, queryByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await advanceToReview(getByText)
    await fireEvent.click(getLaunchButton())
    await flushAsync()

    ;(workspaceJobs as { set: (v: unknown) => void }).set({
      python: {
        commandId: "previous-command",
        activity: "creating",
        state: "succeeded",
      },
    })
    await flushAsync()

    expect(queryByText("Workspace ready")).toBeNull()
    expect(document.querySelector('[aria-busy="true"]')).not.toBeNull()
    unmount()
  })

  it("shows confirmation while the matching job is reconciling", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, getByRole, queryByText, unmount } = render(
      WorkspaceWizard,
      {
        props: { open: true },
      },
    )
    await flushAsync()
    await advanceToReview(getByText)
    await fireEvent.click(getLaunchButton())
    await flushAsync()

    ;(workspaceJobs as { set: (v: unknown) => void }).set({
      python: {
        commandId: "cmd-1",
        activity: "creating",
        state: "reconciling",
        phase: "Refreshing status",
      },
    })
    await flushAsync()

    expect(
      getByRole("heading", { name: "Confirming workspace status" }),
    ).toBeTruthy()
    expect(queryByText("Workspace ready")).toBeNull()
    unmount()
  })

  it("keeps a log failure unconfirmed without a status spinner or completion", async () => {
    providers.set([makeProvider("docker")])
    const oncomplete = vi.fn()
    const ui = render(WorkspaceWizard, { props: { open: true, oncomplete } })
    await flushAsync()
    await advanceToReview(ui.getByText)
    await fireEvent.click(getLaunchButton())
    await flushAsync()
    ;(workspaceJobs as { set: (v: unknown) => void }).set({
      python: {
        commandId: "cmd-1",
        activity: "creating",
        state: "reconciling",
        phase: "",
        logError: "Workspace log could not be saved: disk unavailable",
      },
    })
    await flushAsync()
    expect(ui.getByText(/Workspace log could not be saved/)).toBeTruthy()
    expect(ui.queryByText("Workspace ready")).toBeNull()
    expect(ui.queryByText("Confirming workspace status")).toBeNull()
    expect(ui.queryByRole("button", { name: "Retry status" })).toBeNull()
    expect(ui.getByRole("button", { name: /^Retry$/ })).toBeTruthy()
    expect(oncomplete).not.toHaveBeenCalled()
    ui.unmount()
  })

  it("keeps a refresh-only failure stale until Retry status confirms the workspace", async () => {
    providers.set([makeProvider("docker")])
    const oncomplete = vi.fn()
    const { getByText, queryByText, getByRole, getAllByText, unmount } = render(
      WorkspaceWizard,
      {
        props: { open: true, oncomplete },
      },
    )
    await flushAsync()
    await advanceToReview(getByText)
    await fireEvent.click(getLaunchButton())
    await flushAsync()

    progressCallback?.({
      commandId: "cmd-1",
      done: true,
      success: true,
    })
    ;(workspaceJobs as { set: (v: unknown) => void }).set({
      python: {
        commandId: "cmd-1",
        activity: "creating",
        state: "reconciling",
        phase: "Refreshing status",
        refreshError: "provider temporarily unavailable",
      },
    })
    await flushAsync()

    expect(queryByText("Workspace ready")).toBeNull()
    expect(getByText("Workspace created")).toBeTruthy()
    expect(getByText("Status may be out of date")).toBeTruthy()
    expect(getAllByText("Status may be out of date")).toHaveLength(1)
    expect(getByRole("button", { name: "Retry status" })).toBeTruthy()
    expect(queryByText("Retry", { exact: true })).toBeNull()
    expect(getByText("Open Workspace")).toBeTruthy()
    expect(oncomplete).not.toHaveBeenCalled()

    let resolveRefresh: (() => void) | undefined
    workspaceRefresh.mockImplementation(
      () =>
        new Promise<void>((resolve) => {
          resolveRefresh = resolve
        }),
    )
    await fireEvent.click(getByRole("button", { name: "Retry status" }))
    await flushAsync()
    expect(workspaceRefresh).toHaveBeenCalledTimes(1)
    expect(workspaceRefresh).toHaveBeenCalledWith("python")
    expect(
      getByRole("heading", { name: "Confirming workspace status" }),
    ).toBeTruthy()
    expect(queryByText("Status may be out of date")).toBeNull()

    ;(workspaceJobs as { set: (v: unknown) => void }).set({
      python: {
        commandId: "cmd-1",
        activity: "creating",
        state: "succeeded",
        phase: "",
      },
    })
    await flushAsync()
    resolveRefresh?.()
    await flushAsync()
    ;(workspaceJobs as { set: (v: unknown) => void }).set({
      python: {
        commandId: "cmd-1",
        activity: "creating",
        state: "succeeded",
        phase: "",
      },
    })
    await flushAsync()

    expect(getByText("Workspace ready")).toBeTruthy()
    expect(oncomplete).toHaveBeenCalledTimes(1)
    expect(oncomplete).toHaveBeenCalledWith("python")
    unmount()
  })

  it("shows exactly one success headline when the matching job reports success", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, queryByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await advanceToReview(getByText)
    await fireEvent.click(getLaunchButton())
    await flushAsync()

    ;(workspaceJobs as { set: (v: unknown) => void }).set({
      python: { commandId: "cmd-1", activity: "creating", state: "succeeded" },
    })
    await flushAsync()

    expect(queryByText("Workspace ready")).not.toBeNull()
    expect(queryByText("Checking")).toBeNull()
    expect(document.querySelector('[role="status"]')).toBeNull()
    unmount()
  })

  it("shows Open Workspace on success", async () => {
    latestHooks.mockResolvedValueOnce({
      settled: true,
      failure: { hook: "postCreateCommand", exitCode: 7, runId: "r" },
    })
    providers.set([makeProvider("docker")])
    const { getByText, queryByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await advanceToReview(getByText)

    const launchBtn = Array.from(document.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Launch",
    ) as HTMLButtonElement
    await fireEvent.click(launchBtn)
    await flushAsync()

    progressCallback?.({
      commandId: "cmd-1",
      message: "Exit code: 0",
      done: true,
      success: true,
    } as CommandProgress)
    await flushAsync()

    expect(queryByText("Workspace ready")).toBeNull()
    ;(workspaceJobs as { set: (v: unknown) => void }).set({
      python: { commandId: "cmd-1", activity: "creating", state: "succeeded" },
    })
    await flushAsync()

    expect(queryByText("Open Workspace")).not.toBeNull()
    expect(queryByText("postCreateCommand failed (exit 7)")).not.toBeNull()
    unmount()
  })

  it("shows Retry on error", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, queryByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await advanceToReview(getByText)

    const launchBtn = Array.from(document.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Launch",
    ) as HTMLButtonElement
    await fireEvent.click(launchBtn)
    await flushAsync()

    progressCallback?.({
      commandId: "cmd-1",
      message: "Exit code: 1",
      done: true,
    } as CommandProgress)
    await flushAsync()

    expect(queryByText("Retry")).not.toBeNull()
    unmount()
  })

  it("retries launch even when the failed workspace is already in the store", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, queryByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await advanceToReview(getByText)

    const launchBtn = Array.from(document.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Launch",
    ) as HTMLButtonElement
    await fireEvent.click(launchBtn)
    await flushAsync()

    progressCallback?.({
      commandId: "cmd-1",
      message: "Exit code: 1",
      done: true,
    } as CommandProgress)
    await flushAsync()

    workspaces.set([{ id: "python" }])
    await flushAsync()

    workspaceUp.mockClear()
    const retryBtn = queryByText("Retry") as HTMLButtonElement
    await fireEvent.click(retryBtn)
    await flushAsync()

    expect(workspaceUp).toHaveBeenCalledTimes(1)
    unmount()
  })

  it("forwards assembled source plus workspaceFolder and build flags to workspaceUp", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await fireEvent.click(getByText("docker"))
    await flushAsync()
    await fireEvent.click(getActiveContinue(getByText))
    await flushAsync()

    const repoInput = document.querySelector(
      'input[placeholder*="github.com/org/repo"]',
    ) as HTMLInputElement
    await fireEvent.input(repoInput, {
      target: { value: "github.com/org/repo" },
    })
    await flushAsync()

    const advancedToggle = Array.from(document.querySelectorAll("button")).find(
      (b) => /advanced options/i.test(b.textContent ?? ""),
    ) as HTMLElement
    await fireEvent.click(advancedToggle)
    await flushAsync()

    const subPathInput = document.querySelector(
      'input[placeholder*="packages/api"]',
    ) as HTMLInputElement
    await fireEvent.input(subPathInput, { target: { value: "pkg/api" } })
    const wsFolderInput = document.querySelector(
      'input[placeholder="/workspaces/app"]',
    ) as HTMLInputElement
    await fireEvent.input(wsFolderInput, {
      target: { value: "/workspaces/app" },
    })
    const prebuildInput = document.querySelector(
      'input[placeholder*="ghcr.io/org/prebuilds"]',
    ) as HTMLInputElement
    await fireEvent.input(prebuildInput, {
      target: { value: "ghcr.io/org/prebuilds" },
    })
    await flushAsync()

    await fireEvent.click(getActiveContinue(getByText))
    await flushAsync()
    await fireEvent.click(getActiveContinue(getByText))
    await flushAsync()

    const launchBtn = Array.from(document.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Launch",
    ) as HTMLButtonElement
    await fireEvent.click(launchBtn)
    await flushAsync()

    expect(workspaceUp).toHaveBeenCalledWith(
      expect.objectContaining({
        source: "github.com/org/repo@subpath:pkg/api",
        workspaceFolder: "/workspaces/app",
        devcontainer: undefined,
        prebuildRepository: "ghcr.io/org/prebuilds",
      }),
    )
    unmount()
  })

  it("forwards the chosen machine profile and expiry to workspaceUp", async () => {
    providerProfiles.mockResolvedValueOnce([
      { name: "large", origin: "provider", description: "8 vCPUs" },
    ])
    providers.set([makeProvider("docker")])
    const { getByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await fireEvent.click(getByText("docker"))
    await flushAsync()
    await fireEvent.click(getAllContinue()[0])
    await flushAsync()
    await fireEvent.click(getByText("Python"))
    await flushAsync()
    await fireEvent.click(getActiveContinue(getByText))
    await flushAsync()
    await fireEvent.click(getActiveContinue(getByText))
    await flushAsync()
    await fireEvent.click(getByText("large"))
    await fireEvent.click(getByText("1 day"))
    await flushAsync()
    await fireEvent.click(getByText("Delete it"))
    await flushAsync()
    await fireEvent.click(getLaunchButton())
    await flushAsync()

    expect(workspaceUp.mock.calls[0][0]).toMatchObject({
      machineProfile: "large",
      expiresAfter: "24h",
      onExpiry: "delete",
    })
    unmount()
  })

  it("forwards the features of a ticked coding agent to workspaceUp", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, getByRole, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await fireEvent.click(getByText("docker"))
    await flushAsync()
    await fireEvent.click(getAllContinue()[0])
    await flushAsync()
    await fireEvent.click(getByText("Python"))
    await flushAsync()
    await fireEvent.click(getActiveContinue(getByText))
    await flushAsync()
    await fireEvent.click(getByRole("checkbox", { name: /Claude Code/ }))
    await fireEvent.click(getActiveContinue(getByText))
    await flushAsync()
    await fireEvent.click(getLaunchButton())
    await flushAsync()

    expect(workspaceUp.mock.calls[0][0].features).toBe(
      '{"ghcr.io/anthropics/devcontainer-features/claude-code:1":{}}',
    )
    unmount()
  })

  it("forwards an image source as a bare ref with workspaceFolder kept separate", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await fireEvent.click(getByText("docker"))
    await flushAsync()
    await fireEvent.click(getActiveContinue(getByText))
    await flushAsync()

    // Set a workspace folder via the git tab's advanced section; this state
    // persists when we switch source types.
    const advancedToggle = Array.from(document.querySelectorAll("button")).find(
      (b) => /advanced options/i.test(b.textContent ?? ""),
    ) as HTMLElement
    await fireEvent.click(advancedToggle)
    await flushAsync()
    const wsFolderInput = document.querySelector(
      'input[placeholder="/workspaces/app"]',
    ) as HTMLInputElement
    await fireEvent.input(wsFolderInput, {
      target: { value: "/workspaces/app" },
    })
    await flushAsync()

    // Switch to the Image tab and enter a custom image ref.
    await fireEvent.click(getByText("Image"))
    await flushAsync()
    const customImageInput = document.querySelector(
      'input[placeholder*="registry/image:tag"]',
    ) as HTMLInputElement
    await fireEvent.input(customImageInput, {
      target: { value: "ubuntu:22.04" },
    })
    await flushAsync()

    await fireEvent.click(getActiveContinue(getByText))
    await flushAsync()
    await fireEvent.click(getActiveContinue(getByText))
    await flushAsync()

    const launchBtn = Array.from(document.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Launch",
    ) as HTMLButtonElement
    await fireEvent.click(launchBtn)
    await flushAsync()

    expect(workspaceUp).toHaveBeenCalledWith(
      expect.objectContaining({
        source: "ubuntu:22.04",
        workspaceFolder: "/workspaces/app",
        devcontainer: undefined,
        prebuildRepository: undefined,
      }),
    )
    unmount()
  })

  it("auto-derives a valid workspace id from an image tag", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await fireEvent.click(getByText("docker"))
    await flushAsync()
    await fireEvent.click(getActiveContinue(getByText))
    await flushAsync()

    await fireEvent.click(getByText("Image"))
    await flushAsync()
    const customImageInput = document.querySelector(
      'input[placeholder*="registry/image:tag"]',
    ) as HTMLInputElement
    await fireEvent.input(customImageInput, {
      target: { value: "ubuntu:22.04" },
    })
    await flushAsync()

    await fireEvent.click(getActiveContinue(getByText))
    await flushAsync()
    await fireEvent.click(getActiveContinue(getByText))
    await flushAsync()

    // The colon in the tag is sanitized, so the derived name is valid and
    // Launch is enabled without manual correction.
    const nameInput = document.querySelector(
      'input[placeholder*="derived from source"]',
    ) as HTMLInputElement
    expect(nameInput.value).toBe("ubuntu-22-04")

    const launchBtn = Array.from(document.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Launch",
    ) as HTMLButtonElement
    expect(launchBtn.disabled).toBe(false)
    unmount()
  })

  it("close-during-launch shows the confirm dialog instead of closing", async () => {
    providers.set([makeProvider("docker")])
    // Hold workspaceUp open so launchRunning stays true
    let resolveUp: ((v: string) => void) | undefined
    workspaceUp.mockImplementation(
      () =>
        new Promise<string>((r) => {
          resolveUp = r
        }),
    )

    const { getByText, queryByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await advanceToReview(getByText)

    const launchBtn = Array.from(document.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Launch",
    ) as HTMLButtonElement
    await fireEvent.click(launchBtn)
    await flushAsync()

    // While launchRunning is true (workspaceUp still pending), pressing Escape
    // on the Dialog should surface the cancel confirmation.
    await fireEvent.keyDown(document.body, { key: "Escape", code: "Escape" })
    await flushAsync()

    expect(queryByText(/Close workspace creation/i)).not.toBeNull()

    // Tidy up: resolve the pending promise so the component finishes.
    resolveUp?.("cmd-1")
    await flushAsync()
    unmount()
  })
})

describe("launch watchdog", () => {
  beforeEach(() => {
    workspaceUp.mockReset()
    onCommandProgress.mockReset()
    providers.set([])
    workspaces.set([])
    ;(workspaceJobs as { set: (v: unknown) => void }).set({})
    progressCallback = null

    onCommandProgress.mockImplementation(
      async (cb: (progress: CommandProgress) => void) => {
        progressCallback = cb
        return () => {
          progressCallback = null
        }
      },
    )

    workspaceUp.mockImplementation(async () => "cmd-1")

    vi.useFakeTimers({ shouldAdvanceTime: true })
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.clearAllMocks()
    document.body.innerHTML = ""
  })

  it("fires after 10 minutes when no done event arrives", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, queryByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await advanceToReview(getByText)

    const launchBtn = Array.from(document.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Launch",
    ) as HTMLButtonElement
    await fireEvent.click(launchBtn)
    await flushAsync()

    // Advance past the 10-minute watchdog.
    await vi.advanceTimersByTimeAsync(10 * 60 * 1000 + 1)
    await flushAsync()

    expect(queryByText(/timed out after 10 minutes/i)).not.toBeNull()
    expect(queryByText("Open Workspace")).toBeNull()
    expect(queryByText("Retry")).not.toBeNull()
    unmount()
  })

  it("late done event after watchdog firing does not overwrite the error", async () => {
    providers.set([makeProvider("docker")])
    const { getByText, queryByText, unmount } = render(WorkspaceWizard, {
      props: { open: true },
    })
    await flushAsync()
    await advanceToReview(getByText)

    const launchBtn = Array.from(document.querySelectorAll("button")).find(
      (b) => b.textContent?.trim() === "Launch",
    ) as HTMLButtonElement
    await fireEvent.click(launchBtn)
    await flushAsync()

    // Trip the watchdog.
    await vi.advanceTimersByTimeAsync(10 * 60 * 1000 + 1)
    await flushAsync()

    expect(queryByText(/timed out after 10 minutes/i)).not.toBeNull()

    // Late done event (the listener should have been disposed, so this is a no-op).
    progressCallback?.({
      commandId: "cmd-1",
      message: "Exit code: 0",
      done: true,
    } as CommandProgress)
    await flushAsync()

    // Timeout error is still visible; Open Workspace did not appear.
    expect(queryByText(/timed out after 10 minutes/i)).not.toBeNull()
    expect(queryByText("Open Workspace")).toBeNull()
    unmount()
  })
})
