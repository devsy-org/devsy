package specbuild

import (
	"testing"

	"github.com/devsy-org/devsy/internal/pool/spawnpolicy"
	"github.com/stretchr/testify/require"
)

func TestLocalExtendsKeepsParentCustomizations(t *testing.T) {
	req := request(t)
	put(t, req, "parent.json", `{"customizations":{"parent":{"v":1}}}`)
	put(
		t,
		req,
		req.DevcontainerPath,
		`{"extends":"parent.json","customizations":{"child":{"v":2}}}`,
	)
	source, _, err := pathPolicy(req)
	require.NoError(t, err)
	doc, err := load(source, req.DevcontainerPath)
	require.NoError(t, err)
	require.Equal(t, map[string]any{
		"parent": map[string]any{"v": float64(1)},
		"child":  map[string]any{"v": float64(2)},
	}, doc["customizations"])
}

func TestLocalExtendsChecksInheritedForbiddenEnvKey(t *testing.T) {
	req, images := request(t), &fakeImages{}
	put(t, req, "parent.json", `{"containerEnv":{"DOCKER_HOST":"disabled"}}`)
	put(t, req, req.DevcontainerPath, `{"extends":"parent.json","containerEnv":null}`)
	built, err := Prepare(t.Context(), req, images)
	checkRefusal(
		t,
		built,
		err,
		spawnpolicy.Refusal{Reason: spawnpolicy.ReasonEnv, Field: fieldContainerEnv},
	)
	require.Empty(t, images.calls)
}

func TestLocalExtendsPreservesPortInputTypes(t *testing.T) {
	for _, tc := range []struct {
		name string
		port string
	}{
		{"number", `8080`},
		{"string", `"8080"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, images := request(t), &fakeImages{}
			put(t, req, "parent.json", `{"image":"base:test","forwardPorts":[`+tc.port+`]}`)
			put(t, req, req.DevcontainerPath, `{"extends":"parent.json"}`)
			built, err := Prepare(t.Context(), req, images)
			if tc.name == "number" {
				require.NoError(t, err)
				require.Len(t, images.calls, 1)
				return
			}
			checkRefusal(
				t,
				built,
				err,
				spawnpolicy.Refusal{Reason: spawnpolicy.ReasonPublish, Field: "forwardPorts[0]"},
			)
			require.Empty(t, images.calls)
		})
	}
}
