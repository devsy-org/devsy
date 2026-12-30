package mcp

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

var _ = ginkgo.Describe("MCP startup preview", ginkgo.Label("mcp"), func() {
	ginkgo.It("reports inherited requests without launching setup", func(ctx context.Context) {
		t := ginkgo.GinkgoT()
		t.Setenv("DEVSY_HOME", t.TempDir())
		folder := t.TempDir()
		parent := `{"image":"hidden-image","capAdd":["NET_ADMIN"],"initializeCommand":"echo hidden-hook"}`
		framework.ExpectNoError(
			os.WriteFile(filepath.Join(folder, "base.json"), []byte(parent), 0o600),
		)
		file := filepath.Join(folder, "custom.json")
		framework.ExpectNoError(
			os.WriteFile(
				file,
				[]byte(`{"extends":"./base.json","waitFor":"postCreateCommand"}`),
				0o600,
			),
		)
		client, err := framework.NewDefaultFramework("bin").StartMCPServer(ctx)
		framework.ExpectNoError(err)
		defer func() { _ = client.Close() }()
		args := map[string]any{"workspace_folder": folder, "config": "custom.json"}
		const tool = "workspace_startup_plan"
		out, failed, err := client.CallTool(ctx, tool, args)
		framework.ExpectNoError(err)
		gomega.Expect(failed).To(gomega.BeFalse())
		gomega.Expect(out["capabilities"]).To(gomega.ContainElement("NET_ADMIN"))
		gomega.Expect(out["waitFor"]).To(gomega.Equal("postCreateCommand"))
		encoded, err := json.Marshal(out)
		framework.ExpectNoError(err)
		gomega.Expect(string(encoded)).NotTo(gomega.ContainSubstring("hidden-"))
		args["config"] = "../outside.json"
		_, failed, err = client.CallTool(ctx, tool, args)
		framework.ExpectNoError(err)
		gomega.Expect(failed).To(gomega.BeTrue())
	}, ginkgo.SpecTimeout(framework.TimeoutShort()))
})
