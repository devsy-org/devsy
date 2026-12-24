package supportbundle

import (
	"archive/zip"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	envValue      = "env-value-7f3a91"
	providerValue = "provider-value-5c2e"
	urlValue      = "url-value-9d41"
	labelValue    = "label-value-2b88"
	markedValue   = "marked-value-6a17"
	dynamicValue  = "dynamic-value-0d52"
	plainOption   = "eu-private-region"
)

func put(t *testing.T, path, content string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

func putConfig(t *testing.T, data string) {
	t.Helper()
	put(t, filepath.Join(data, "config.yaml"), `contexts:
  default:
    options:
      TELEMETRY:
        value: "false"
    providers:
      aws:
        options:
          AWS_SECRET_ACCESS_KEY:
            value: `+providerValue+`
          AWS_REGION:
            value: `+plainOption+`
          UNLOCK_WORDS:
            value: `+markedValue+`
          LOGIN:
            value: `+dynamicValue+`
        dynamicOptions:
          LOGIN:
            password: true
`)
}

func putProvider(t *testing.T, data string) {
	t.Helper()
	put(t, filepath.Join(data, "contexts", "default", "providers", "aws", "provider.json"),
		`{"name":"aws","options":{"UNLOCK_WORDS":{"password":true},"AWS_REGION":{}}}`)
}

func fixture(t *testing.T) Options {
	t.Helper()
	home := t.TempDir()
	data := filepath.Join(home, ".devsy")
	leak := "used " + envValue + " and " + providerValue + " then " + markedValue +
		" then " + dynamicValue +
		" from https://bob:" + urlValue + "@example.invalid/r.git in " + home

	putConfig(t, data)
	putProvider(t, data)
	put(
		t,
		filepath.Join(data, "contexts", "default", "workspaces", "api", "workspace.json"),
		`{"id":"api","provider":{"name":"aws","options":{"API_TOKEN":{"value":"`+providerValue+`"}}},`+
			`"ide":{"name":"none"},"source":{"gitRepository":"https://bob:`+urlValue+`@example.invalid/r.git"}}`,
	)
	put(t, filepath.Join(data, "state", "logs", "cli.log"),
		`{"msg":"`+leak+`"}`+"\n"+"password="+labelValue+"\n")
	put(
		t,
		filepath.Join(data, "state", "workspace-events", "events-000001.ndjson"),
		`{"step":"`+leak+`"}`+"\n",
	)
	put(
		t,
		filepath.Join(data, "state", "workspace-logs", "runs", "r1", "manifest.json"),
		`{"runId":"r1"}`,
	)
	put(
		t,
		filepath.Join(
			data,
			"state",
			"workspace-logs",
			"runs",
			"r1",
			"producers",
			"p",
			"seg-1.jsonl",
		),
		`{"text":"`+leak+`"}`+"\n",
	)
	put(
		t,
		filepath.Join(data, "desktop", "logs", "workspaces", "default", "api", "a.log"),
		leak+"\n",
	)
	put(t, filepath.Join(home, "applogs", "main.log"), leak+"\n")

	return Options{
		DataDir:        data,
		Home:           home,
		DesktopLogDirs: []string{filepath.Join(home, "applogs")},
		Environment:    []string{"MY_API_TOKEN=" + envValue},
		About:          "devsy test\n" + leak,
	}
}

func TestCollectLeavesNoSecretBehind(t *testing.T) {
	opts := fixture(t)

	files, err := Collect(opts)
	require.NoError(t, err)

	names := make([]string, 0, len(files))
	for _, file := range files {
		names = append(names, file.Name)
		content := string(file.Data)
		for _, secret := range []string{
			envValue, providerValue, urlValue, labelValue, markedValue, dynamicValue, opts.Home,
		} {
			assert.NotContains(t, content, secret, file.Name)
		}
	}
	assert.ElementsMatch(t, []string{
		"about.txt",
		"config.yaml",
		"workspaces.json",
		"cli/cli.log",
		"events/events-000001.ndjson",
		"runs/r1/manifest.json",
		"runs/r1/producers/p/seg-1.jsonl",
		"desktop/workspaces/default/api/a.log",
		"desktop-app/main.log",
	}, names)
}

func TestReadTailKeepsWholeLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "big.log")
	line := strings.Repeat("x", 100) + "\n"
	put(t, path, strings.Repeat(line, maxFileBytes/len(line)+10))

	data, err := readTail(path)
	require.NoError(t, err)

	assert.LessOrEqual(t, len(data), maxFileBytes)
	assert.True(t, strings.HasPrefix(string(data), line))
}

func TestWriteKeepsAnExistingFile(t *testing.T) {
	target := filepath.Join(t.TempDir(), "bundle.zip")
	require.NoError(t, Write(target, []File{{Name: "a.txt", Data: []byte("hello")}}))
	require.Error(t, Write(target, nil))

	archive, err := zip.OpenReader(target)
	require.NoError(t, err)
	defer func() { require.NoError(t, archive.Close()) }()

	entry, err := archive.Open("a.txt")
	require.NoError(t, err)
	content, err := io.ReadAll(entry)
	require.NoError(t, err)
	assert.Equal(t, "hello", string(content))
}
