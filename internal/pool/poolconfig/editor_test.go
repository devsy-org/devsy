package poolconfig

import (
	"encoding/json"
	"io/fs"
	"os"
	"strings"
	"testing"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/stretchr/testify/require"
	yamlv3 "gopkg.in/yaml.v3"
)

func TestEditorSchemaAcceptsPoolFiles(t *testing.T) {
	schema := resolvedEditorSchema(t)
	for _, path := range []string{"testdata/minimal.yaml", "testdata/pool.yaml"} {
		t.Run(path, func(t *testing.T) {
			data, err := fs.ReadFile(os.DirFS("."), path)
			require.NoError(t, err)
			_, err = Parse(data)
			require.NoError(t, err)
			require.NoError(t, schema.Validate(editorDocument(t, data)))
		})
	}
}

func TestEditorSchemaRejectsInvalidPoolFiles(t *testing.T) {
	const command = "command: [codex, exec]"
	schema := resolvedEditorSchema(t)
	data, err := os.ReadFile("testdata/pool.yaml")
	require.NoError(t, err)
	for _, tc := range []struct{ name, from, to string }{
		{"unknown field", "maxQueued:", "maxQueue:"},
		{"wrong version", APIVersion, "devsy.sh/v2"},
		{"bad name", "name: api-agents", "name: -bad"},
		{"missing command", command, ""},
		{"empty command", command, "command: []"},
		{"null command", command, "command: null"},
		{"null CPU count", "cpus: 2.5", "cpus: null"},
		{"numeric timeout", "ttl: 8h", "ttl: 8"},
		{"fractional process count", "pids: 1536", "pids: 1.5"},
		{"string CPU count", "cpus: 2.5", `cpus: "2.5"`},
		{"both selectors", "cidr: 10.20.0.0/16", "cidr: 10.20.0.0/16\n        host: example.org"},
		{"invalid port", "[443, 22]", "[65536]"},
		{"missing secret", "secret: sops:pool/OPENAI_API_KEY", ""},
		{"wrong grant", "mode: mint", "mode: inject"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := []byte(strings.Replace(string(data), tc.from, tc.to, 1))
			_, err := Parse(changed)
			require.Error(t, err)
			require.Error(t, schema.Validate(editorDocument(t, changed)))
		})
	}
}

func resolvedEditorSchema(t *testing.T) *jsonschema.Resolved {
	t.Helper()
	generated, err := EditorSchema()
	require.NoError(t, err)
	data, err := json.Marshal(generated)
	require.NoError(t, err)
	var schema jsonschema.Schema
	require.NoError(t, json.Unmarshal(data, &schema))
	resolved, err := schema.Resolve(nil)
	require.NoError(t, err)
	return resolved
}

func editorDocument(t *testing.T, data []byte) any {
	t.Helper()
	var tree any
	require.NoError(t, yamlv3.Unmarshal(data, &tree))
	encoded, err := json.Marshal(tree)
	require.NoError(t, err)
	var document any
	require.NoError(t, json.Unmarshal(encoded, &document))
	return document
}
