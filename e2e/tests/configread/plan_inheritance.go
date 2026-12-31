package configread

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const (
	planRootFile = ".devcontainer.json"
	planBaseFile = "base.json"
	planMarker   = "test-plan-omitted"
)

var _ = ginkgo.Describe(
	"config plan command local inheritance",
	ginkgo.Label("config-read"),
	func() {
		var f *framework.Framework
		var dir string
		ginkgo.BeforeEach(func() {
			initialDir, err := os.Getwd()
			framework.ExpectNoError(err)
			f = framework.NewDefaultFramework(filepath.Join(initialDir, "bin"))
			dir = ginkgo.GinkgoT().TempDir()
		})
		short := ginkgo.SpecTimeout(framework.TimeoutShort())

		ginkgo.It(
			"merges nested JSONC parents in order before applying child overrides",
			func(ctx context.Context) {
				writePlanFixture(dir, ".devcontainer/profile/deep/devcontainer.json", `{
			"extends": ["../../first.jsonc", "../../second.json"],
			"privileged": false,
			"waitFor": "onCreateCommand"
		}`)
				writePlanFixture(dir, ".devcontainer/first.jsonc", `{
			"hostRequirements": {"cpus": 1, "memory": "1gb"},
			"privileged": true,
			"initializeCommand": "`+planMarker+`",
			"waitFor": "postCreateCommand",
		}`)
				writePlanFixture(dir, ".devcontainer/second.json", `{
			"extends": "../base.json",
			"hostRequirements": {"cpus": 4}
		}`)
				writePlanFixture(dir, planBaseFile, `{
			"image": "`+planMarker+`",
			"onCreateCommand": "${localEnv:DEVSY_PLAN_FIXTURE}",
			"postStartCommand": "`+planMarker+`"
		}`)

				stdout, stderr, err := f.ExecCommandCapture(ctx, startupPlanArgs(dir))
				framework.ExpectNoError(err)
				expectPlanOmitsValues(stdout + stderr)
				var plan map[string]any
				framework.ExpectNoError(json.Unmarshal([]byte(stdout), &plan))
				gomega.Expect(plan).To(gomega.HaveKeyWithValue("source", "image"))
				gomega.Expect(plan).
					To(gomega.HaveKeyWithValue("hostRequirements", map[string]any{"cpus": float64(4)}))
				gomega.Expect(plan).To(gomega.HaveKeyWithValue("privileged", false))
				gomega.Expect(plan).To(gomega.HaveKeyWithValue("waitFor", "onCreateCommand"))
				gomega.Expect(plan["lifecycle"]).To(gomega.ContainElements(
					declaredPlanHook("initializeCommand", true),
					declaredPlanHook("onCreateCommand", true),
					declaredPlanHook("postStartCommand", false),
				))
			},
			short,
		)

		ginkgo.It(
			"previews an inherited post-attach hook after connection",
			func(ctx context.Context) {
				writePlanFixture(dir, planRootFile, `{"extends":"./base.json"}`)
				writePlanFixture(dir, planBaseFile, `{
			"waitFor": "postAttachCommand",
			"postStartCommand": "`+planMarker+`",
			"postAttachCommand": "`+planMarker+`"
		}`)

				plan, err := f.ExecCommandJSON(ctx, startupPlanArgs(dir))
				framework.ExpectNoError(err)
				gomega.Expect(plan).To(gomega.HaveKeyWithValue("waitFor", "postStartCommand"))
				gomega.Expect(plan["lifecycle"]).To(gomega.ContainElements(
					declaredPlanHook("postStartCommand", true),
					declaredPlanHook("postAttachCommand", false),
				))

				stdout, _, err := f.ExecCommandCapture(
					ctx,
					[]string{cmdConfig, planCmd, dir, resultFormat, textFormat},
				)
				framework.ExpectNoError(err)
				gomega.Expect(stdout).To(gomega.ContainSubstring("waitFor: postStartCommand\n" +
					"Before connection: postStartCommand (container)\n" +
					"After connection: postAttachCommand (container)\n"))
			},
			short,
		)

		ginkgo.It("applies a shared local base once in plan and read", func(ctx context.Context) {
			writePlanFixture(dir, planRootFile, `{"extends":["one.json","two.json"]}`)
			writePlanFixture(dir, planBaseFile, `{"privileged":true,"image":"example"}`)
			writePlanFixture(dir, "one.json", `{"extends":"base.json","privileged":false}`)
			writePlanFixture(
				dir,
				"two.json",
				`{"extends":"./base.json","postStartCommand":"echo ok"}`,
			)

			plan, err := f.ExecCommandJSON(ctx, startupPlanArgs(dir))
			framework.ExpectNoError(err)
			gomega.Expect(plan).To(gomega.HaveKeyWithValue("privileged", false))
			gomega.Expect(plan).To(gomega.HaveKeyWithValue("source", "image"))
			gomega.Expect(plan["lifecycle"]).
				To(gomega.ContainElement(declaredPlanHook("postStartCommand", false)))

			read, err := f.ExecCommandJSON(ctx, []string{cmdConfig, cmdRead, workspaceFolder, dir})
			framework.ExpectNoError(err)
			gomega.Expect(read["configuration"]).To(gomega.HaveKeyWithValue("privileged", false))
			gomega.Expect(read["configuration"]).To(gomega.HaveKey("postStartCommand"))
		}, short)

		ginkgo.DescribeTable(
			"refuses unsafe or invalid inherited declarations without printing their values",
			func(ctx context.Context, parent, message string) {
				writePlanFixture(dir, planRootFile, `{"extends":"./base.json"}`)
				writePlanFixture(dir, planBaseFile, parent)
				expectPlanRefusal(ctx, f, startupPlanArgs(dir), message)
			},
			ginkgo.Entry(
				"for an escaping relative path",
				`{"extends":"../`+planMarker+`.json"}`,
				"extends must stay inside",
				short,
			),
			ginkgo.Entry(
				"for a registry reference",
				`{"extends":"ghcr.io/example/`+planMarker+`:1"}`,
				"extends must use a static relative file path",
				short,
			),
			ginkgo.Entry(
				"for a URL ending in .json",
				`{"extends":"https://example.invalid/`+planMarker+`.json"}`,
				"extends must use a static relative file path",
				short,
			),
			ginkgo.Entry(
				"for a variable reference",
				`{"extends":"${localEnv:DEVSY_PLAN_FIXTURE:`+planMarker+`}.json"}`,
				"extends must use a static relative file path",
				short,
			),
			ginkgo.Entry(
				"for a missing parent",
				`{"extends":"./`+planMarker+`.json"}`,
				"cannot read devcontainer configuration",
				short,
			),
			ginkgo.Entry(
				"for malformed JSONC",
				`{"`+planMarker+`":]}`,
				"invalid devcontainer configuration",
				short,
			),
			ginkgo.Entry(
				"for excessive JSONC nesting in a parent",
				`{"ignored":`+strings.Repeat(
					"[",
					65,
				)+`"`+planMarker+`"`+strings.Repeat(
					"]",
					65,
				)+`}`,
				"invalid devcontainer configuration",
				short,
			),
			ginkgo.Entry(
				"for an invalid inherited waitFor",
				`{"waitFor":"`+planMarker+`"}`,
				"invalid waitFor",
				short,
			),
			ginkgo.Entry(
				"for a cycle",
				`{"extends":"./nested/../.devcontainer.json","image":"`+planMarker+`"}`,
				"cycle detected",
				short,
			),
		)

		ginkgo.It(
			"refuses absolute paths and symlink escapes in parents and config selection",
			func(ctx context.Context) {
				framework.SkipOnWindows("creating symlinks requires privileges on Windows")
				project := filepath.Join(dir, "project")
				outside := planMarker + ".json"
				writePlanFixture(dir, outside, `{"image":"`+planMarker+`"}`)
				absolute := filepath.Join(dir, outside)
				encoded, err := json.Marshal(absolute)
				framework.ExpectNoError(err)
				writePlanFixture(project, planRootFile, `{"extends":`+string(encoded)+`}`)
				args := startupPlanArgs(project)
				expectPlanRefusal(ctx, f, args, "extends must use a static relative file path")

				link := filepath.Join("..", outside)
				framework.ExpectNoError(os.Symlink(link, filepath.Join(project, planBaseFile)))
				writePlanFixture(project, planRootFile, `{"extends":"./base.json"}`)
				expectPlanRefusal(ctx, f, args, "cannot read devcontainer configuration")
				expectPlanRefusal(
					ctx,
					f,
					append(args, "--config", planBaseFile),
					"cannot read devcontainer configuration",
				)
				expectPlanRefusal(
					ctx,
					f,
					append(args, "--config", link),
					"config must be a relative path inside the workspace",
				)
				expectPlanRefusal(
					ctx,
					f,
					append(args, "--config", absolute),
					"config must be a relative path inside the workspace",
				)
			},
			short,
		)

		ginkgo.It(
			"accepts 32 files and refuses a longer inheritance chain",
			func(ctx context.Context) {
				const limit = 32
				fileAt := func(n int) string { return fmt.Sprintf("parent-%02d.json", n) }
				writePlanFixture(
					dir,
					planRootFile,
					`{"extends":["./`+fileAt(1)+`","`+fileAt(1)+`"]}`,
				)
				for i := 1; i < limit-1; i++ {
					writePlanFixture(dir, fileAt(i), `{"extends":"./`+fileAt(i+1)+`"}`)
				}
				last := fileAt(limit - 1)
				writePlanFixture(dir, last, `{"hostRequirements":{"cpus":7}}`)
				args := startupPlanArgs(dir)
				plan, err := f.ExecCommandJSON(ctx, args)
				framework.ExpectNoError(err)
				gomega.Expect(plan).
					To(gomega.HaveKeyWithValue("hostRequirements", map[string]any{"cpus": float64(7)}))

				writePlanFixture(dir, last, `{"extends":"./`+planMarker+`.json"}`)
				writePlanFixture(dir, planMarker+".json", `{}`)
				expectPlanRefusal(ctx, f, args, "too many configuration files")
			},
			short,
		)
	},
)

func startupPlanArgs(dir string) []string {
	return []string{cmdConfig, "plan", workspaceFolder, dir, "--result-format", "json"}
}

func writePlanFixture(dir, name, contents string) {
	ginkgo.GinkgoHelper()
	file := filepath.Join(dir, name)
	framework.ExpectNoError(os.MkdirAll(filepath.Dir(file), 0o750))
	framework.ExpectNoError(os.WriteFile(file, []byte(contents), 0o600))
}

func declaredPlanHook(name string, beforeConnection bool) gomega.OmegaMatcher {
	return gomega.And(
		gomega.HaveKeyWithValue("name", name),
		gomega.HaveKeyWithValue("declared", true),
		gomega.HaveKeyWithValue("beforeConnection", beforeConnection),
	)
}

func expectPlanRefusal(ctx context.Context, f *framework.Framework, args []string, message string) {
	ginkgo.GinkgoHelper()
	stdout, stderr, err := f.ExecCommandCapture(ctx, args)
	framework.ExpectError(err)
	gomega.Expect(stdout).To(gomega.BeEmpty())
	gomega.Expect(stderr).To(gomega.ContainSubstring(message))
	expectPlanOmitsValues(stderr)
}

func expectPlanOmitsValues(output string) {
	ginkgo.GinkgoHelper()
	for _, value := range []string{planMarker, "DEVSY_PLAN_FIXTURE"} {
		gomega.Expect(strings.Contains(output, value)).
			To(gomega.BeFalse(), "plan exposed a fixture value")
	}
}
