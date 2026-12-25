package specbuild

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/pool/spawnpolicy"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/require"
)

func TestLoaderRefusesCaseVariantKeys(t *testing.T) {
	const rootTemplate = `{%s,%s,}`
	for _, tc := range []struct{ name, lower, upper, template string }{
		{"privilege flag", `"privileged":false`, `"Privileged":true`, rootTemplate},
		{fieldImage, `"image":"a"`, `"Image":"b"`, rootTemplate},
		{"run args", `"runArgs":["--init"]`, `"RunArgs":["--network=host"]`, rootTemplate},
		{"nested build", `"context":"ok"`, `"Context":"/x"`, `{"build":{/* order */ %s,%s,},}`},
	} {
		for _, parent := range []bool{false, true} {
			for _, reversed := range []bool{false, true} {
				name := fmt.Sprintf("%s/parent=%t/reversed=%t", tc.name, parent, reversed)
				t.Run(name, func(t *testing.T) {
					first, last := tc.lower, tc.upper
					if reversed {
						first, last = last, first
					}
					assertLoaderStricterThanParser(t, fmt.Sprintf(tc.template, first, last), parent)
				})
			}
		}
	}
}

func assertLoaderStricterThanParser(t *testing.T, raw string, parent bool) {
	t.Helper()
	root := loaderRoot(t)
	const name = "devcontainer.json"
	if parent {
		writeDocument(t, root, "parent.json", raw)
		raw = `{"extends":"parent.json"}`
	}
	writeDocument(t, root, name, raw)
	_, err := config.ParseDevContainerJSONFile(t.Context(), filepath.Join(root, name))
	require.NoError(t, err)
	field := fieldDevcontainerPath
	if parent {
		field = fieldExtends
	}
	_, err = load(root, name)
	require.Equal(
		t,
		&spawnpolicy.Refusal{Reason: spawnpolicy.ReasonDuplicateKey, Field: field},
		err,
	)
}

func TestLoaderCapDropInheritance(t *testing.T) {
	root := loaderRoot(t)
	const name = "devcontainer.json"
	writeDocument(t, root, "parent.json", `{"capDrop":["bad name!"]}`)
	writeDocument(t, root, name, `{"extends":"parent.json","capDrop":null}`)
	doc, err := load(root, name)
	require.NoError(t, err)
	require.Equal(t, []string{"bad name!"}, doc["capDrop"])

	writeDocument(t, root, name, `{"extends":"parent.json","capDrop":[]}`)
	_, err = load(root, name)
	require.Equal(t, refused("capDrop"), err)
}

func TestLoaderRefusesRepeatedKeysAtEveryObjectLevel(t *testing.T) {
	for _, tc := range []struct{ name, raw string }{
		{"merged customizations", `{"customizations":{"a":"${localEnv:X}"},"customizations":{"b":1},"image":"i"}`},
		{"escaped key", `{"\u0050rivileged":false,"Privileged":true}`},
		{"nested array", `{"customizations":{"extra":[[{"private-key":1,"PRIVATE-KEY":2}]]}}`},
		{"feature options", `{"features":{"./tool":{"option":1,"option":2}}}`},
		{"container env Kelvin sign", `{"containerEnv":{"k":"one","\u212a":"two"}}`},
		{"long s", `{"customizations":{"\u017f":1,"s":2}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decodeDocument([]byte(tc.raw), fieldDevcontainerPath)
			require.EqualError(t, err, "spawn policy refuses duplicate_key in devcontainerPath")
		})
	}
}

func TestLoaderAcceptsDistinctKeys(t *testing.T) {
	const raw = `{"privileged":false,"privilege":true,"containerEnv":{"i":"one","\u0131":"two"}}`
	_, err := decodeDocument([]byte(raw), fieldDevcontainerPath)
	require.NoError(t, err)
}

func TestLoaderScansWideObjectWithinBudget(t *testing.T) {
	var data strings.Builder
	data.WriteString("{")
	for i := range 50_000 {
		fmt.Fprintf(&data, "\"same-key-%05d\":0,", i)
	}
	data.WriteString("}")
	// Keep the input within the production file limit.
	raw := data.String()
	require.LessOrEqual(t, len(raw), 1<<20)
	root := loaderRoot(t)
	const name = "devcontainer.json"
	writeDocument(t, root, name, raw)
	done := make(chan error, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	go func() {
		_, err := load(root, name)
		done <- err
	}()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-ctx.Done():
		t.Fatal("loader did not finish scanning 50,000 distinct keys within 10 seconds")
	}
}
