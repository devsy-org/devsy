package toolcontract

import (
	"context"
	"path/filepath"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const discoveryAgent = "agent"

type discoveryGroup struct {
	heading string
	sample  string
}

var _ = ginkgo.Describe("grouped CLI command discovery", ginkgo.Label("tool-contract"), func() {
	ginkgo.BeforeEach(func() {
		t := ginkgo.GinkgoT()
		t.Setenv("DEVSY_HOME", t.TempDir())
	})

	ginkgo.DescribeTable("lists each command once and keeps Cobra completion",
		checkCommandDiscovery,
		ginkgo.Entry("at the root", []string{}, []discoveryGroup{
			{"REVIEW AND VERIFY", discoveryAgent},
			{"WORKSPACES AND TOOLS", workspaceCommand},
			{"CONFIGURATION", "config"},
			{"ADMINISTRATION", "provider"},
		}),
		ginkgo.Entry("for workspaces", []string{workspaceCommand}, []discoveryGroup{
			{"START AND OPEN", "up"},
			{"INSPECT AND DIAGNOSE", "setup-status"},
			{"MANAGE WORKSPACES", "delete"},
		}),
		ginkgo.Entry("for agents", []string{discoveryAgent}, []discoveryGroup{
			{"START WORK", "start"},
			{"MONITOR AND STEER", statusVerb},
			{"REVIEW AND VERIFY", "review"},
		}),
		ginkgo.Entry("for comparisons", []string{discoveryAgent, "compare"}, []discoveryGroup{
			{"RUN AND MONITOR", "run"},
			{"REVIEW CANDIDATES", "keep"},
			{"MANAGE COMPARISONS", "remap-provider"},
		}),
	)

	ginkgo.It("explains guarded task and comparison decisions", func(ctx context.Context) {
		caller := discoveryCaller()
		agent := caller.succeed(ctx, discoveryAgent, "--help")
		gomega.Expect(agent).To(gomega.ContainSubstring("checks independently"))
		gomega.Expect(agent).To(gomega.ContainSubstring(
			"devsy agent review my-workspace fix-login",
		))
		gomega.Expect(agent).To(gomega.ContainSubstring(
			`devsy agent keep my-workspace fix-login --review-id "$review_id"`,
		))
		gomega.Expect(agent).To(gomega.ContainSubstring(
			`devsy agent discard my-workspace fix-login --review-id "$review_id"`,
		))
		comparison := caller.succeed(ctx, discoveryAgent, "compare", "--help")
		gomega.Expect(comparison).To(gomega.ContainSubstring(
			`devsy agent compare diff fix-login claude-2 --require-tree "$tree_id"`,
		))
		gomega.Expect(comparison).To(gomega.ContainSubstring(
			`devsy agent compare keep fix-login claude-2 --require-tree "$tree_id"`,
		))
	})

	ginkgo.It("still accepts workspace and task status aliases", func(ctx context.Context) {
		caller := discoveryCaller()
		gomega.Expect(caller.succeed(ctx, "ws", "--help")).
			To(gomega.Equal(caller.succeed(ctx, workspaceCommand, "--help")))
		gomega.Expect(caller.succeed(ctx, discoveryAgent, "ls", "--help")).
			To(gomega.Equal(caller.succeed(ctx, discoveryAgent, statusVerb, "--help")))
	})
})

func discoveryCaller() tool {
	f := framework.NewDefaultFramework("bin")
	return tool{binary: filepath.Join(f.DevsyBinDir, f.DevsyBinName)}
}

func checkCommandDiscovery(ctx context.Context, path []string, groups []discoveryGroup) {
	caller := discoveryCaller()
	help := caller.succeed(ctx, append(slices.Clone(path), "--help")...)
	completeArgs := append([]string{"__completeNoDesc"}, path...)
	completed := caller.succeed(ctx, append(completeArgs, "")...)

	var listed []string
	for _, group := range groups {
		rows := discoveryRows(help, group.heading)
		gomega.Expect(rows).To(gomega.ContainElement(group.sample), group.heading)
		gomega.Expect(slices.IsSorted(rows)).To(gomega.BeTrue(), group.heading)
		listed = append(listed, rows...)
	}
	listed = append(listed, discoveryRows(help, "OTHER COMMANDS")...)
	gomega.Expect(listed).To(gomega.ConsistOf(completionNames(completed)))
}

func discoveryRows(help, heading string) []string {
	_, section, _ := strings.Cut(help, "\n"+heading+":\n")
	section, _, _ = strings.Cut(section, "\n\n")
	var names []string
	for line := range strings.SplitSeq(section, "\n") {
		if entry, ok := strings.CutPrefix(line, "  "); ok && entry != "" && entry[0] != ' ' {
			name, _, _ := strings.Cut(entry, " ")
			names = append(names, name)
		}
	}
	return names
}

func completionNames(completed string) []string {
	var names []string
	for line := range strings.SplitSeq(strings.TrimSpace(completed), "\n") {
		if line != "help" && !strings.HasPrefix(line, ":") {
			names = append(names, line)
		}
	}
	return names
}
