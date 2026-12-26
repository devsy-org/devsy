import {
  type CompareStartRequest,
  type Comparison,
  parseAgentEntry,
} from "$shared/compare.js"

const COMPARISONS: Comparison[] = [
  {
    name: "retry-backoff",
    created: "2026-04-16T09:12:00Z",
    running: false,
    base: "4f1c2aa",
    baseBranch: "main",
    options: {
      task: "Add exponential backoff with jitter to the HTTP client retry loop and cover it with tests.",
      agents: [
        { name: "claude", command: "" },
        { name: "codex", command: "" },
        { name: "gemini", command: "" },
      ],
      tries: 1,
      source: "/home/dev/projects/api-server",
      testCommand: "go test ./...",
    },
    candidates: [
      {
        id: "claude",
        agent: "claude",
        try: 1,
        state: "changed",
        files: 3,
        insertions: 84,
        deletions: 12,
        tests: "passed",
        agentSeconds: 212,
      },
      {
        id: "codex",
        agent: "codex",
        try: 1,
        state: "changed",
        files: 5,
        insertions: 301,
        deletions: 77,
        tests: "failed",
        agentSeconds: 164,
      },
      {
        id: "gemini",
        agent: "gemini",
        try: 1,
        state: "no_login",
        error: "Gemini CLI is not signed in.",
      },
    ],
    review: [
      {
        id: "claude",
        files: [
          {
            path: "internal/http/retry.go",
            status: "modified",
            added: 41,
            removed: 12,
          },
          {
            path: "internal/http/retry_test.go",
            status: "added",
            added: 39,
            removed: 0,
          },
          {
            path: "internal/http/client.go",
            status: "modified",
            added: 4,
            removed: 0,
          },
        ],
      },
      {
        id: "codex",
        files: [
          {
            path: "internal/http/retry.go",
            status: "modified",
            added: 120,
            removed: 60,
          },
          {
            path: "internal/http/backoff/backoff.go",
            status: "added",
            added: 96,
            removed: 0,
            only: true,
          },
          {
            path: "internal/http/retry_test.go",
            status: "added",
            added: 83,
            removed: 0,
          },
          {
            path: "internal/http/client_test.go",
            status: "deleted",
            added: 0,
            removed: 17,
            only: true,
          },
          {
            path: "go.mod",
            status: "modified",
            added: 2,
            removed: 0,
            only: true,
          },
        ],
        watch: [
          "tests failed",
          "removed a test file",
          "changed dependency files",
          "much larger than the smallest change",
        ],
      },
      { id: "gemini", files: [] },
    ],
  },
  {
    name: "dark-mode-toggle",
    created: "2026-04-16T10:02:00Z",
    running: true,
    pid: 4242,
    baseBranch: "main",
    options: {
      task: "Add a dark mode toggle to the settings page.",
      agents: [
        { name: "claude", command: "" },
        { name: "copilot", command: "" },
      ],
      tries: 2,
      source: "/home/dev/projects/web-app",
    },
    candidates: [
      {
        id: "claude-1",
        agent: "claude",
        try: 1,
        state: "changed",
        files: 4,
        insertions: 62,
        deletions: 3,
        agentSeconds: 140,
      },
      {
        id: "claude-2",
        agent: "claude",
        try: 2,
        state: "running",
        step: "Agent is working",
      },
      {
        id: "copilot-1",
        agent: "copilot",
        try: 1,
        state: "waiting",
        lastOutput: "Should the toggle follow the system setting by default?",
      },
      { id: "copilot-2", agent: "copilot", try: 2, state: "pending" },
    ],
  },
]

const MOCK_DIFF = `diff --git a/internal/http/retry.go b/internal/http/retry.go
index 3b1f2aa..9c0d4e1 100644
--- a/internal/http/retry.go
+++ b/internal/http/retry.go
@@ -18,9 +18,14 @@ func (c *Client) do(req *http.Request) (*http.Response, error) {
 	for attempt := 0; attempt < c.maxAttempts; attempt++ {
 		resp, err := c.inner.Do(req)
-		if err == nil {
+		if err == nil && resp.StatusCode < 500 {
 			return resp, nil
 		}
-		time.Sleep(time.Second)
+		delay := c.base << attempt
+		if delay > c.max {
+			delay = c.max
+		}
+		time.Sleep(delay/2 + rand.N(delay/2))
 	}
`

type Handler = (args: Record<string, unknown>) => unknown

function find(name: unknown): Comparison | undefined {
  return COMPARISONS.find((c) => c.name === name)
}

export const compareMockCommands: Record<string, Handler> = {
  compare_list: () => COMPARISONS,
  compare_status: (args) => {
    const found = find(args.name)
    if (!found)
      throw new Error(`comparison ${String(args.name)} does not exist`)
    return found
  },
  compare_diff: () => MOCK_DIFF,
  compare_log: () => "",
  compare_start: (args) => {
    const request = args as unknown as CompareStartRequest
    const agents = request.agents.map(parseAgentEntry)
    COMPARISONS.unshift({
      name: request.name,
      created: new Date().toISOString(),
      running: true,
      options: {
        task: request.task,
        agents,
        tries: request.tries,
        source: request.source,
        testCommand: request.testCommand,
      },
      candidates: agents.map((agent) => ({
        id: agent.name,
        agent: agent.name,
        try: 1,
        state: "pending",
      })),
    })
  },
  compare_resume: () => undefined,
  compare_keep: (args) => {
    const candidate = find(args.name)?.candidates.find(
      (c) => c.id === args.candidate,
    )
    if (candidate)
      candidate.branch = `compare/${String(args.name)}-${String(args.candidate)}`
  },
  compare_answer: () => undefined,
  compare_cancel: (args) => {
    const found = find(args.name)
    if (found) found.running = false
  },
  compare_delete: (args) => {
    const index = COMPARISONS.findIndex((c) => c.name === args.name)
    if (index !== -1) COMPARISONS.splice(index, 1)
  },
  compare_pick_repository: () => "/home/dev/projects/api-server",
}
