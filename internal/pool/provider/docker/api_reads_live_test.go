package docker

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAPIReadsMatchTheCLIOnALiveDaemon(t *testing.T) {
	if os.Getenv("DEVSY_POOL_LIVE_DOCKER") == "" {
		t.Skip("set DEVSY_POOL_LIVE_DOCKER=1 to compare against a running Docker daemon")
	}
	ctx := t.Context()
	cli := CLI{}
	api := NewAPIReads(cli)
	both := func(args ...string) (string, string) {
		t.Helper()
		call, ok := parseRead(args)
		require.True(t, ok, args)
		fast, ok := api.read(ctx, call)
		require.True(t, ok, args)
		slow, err := cli.Run(ctx, args...)
		require.NoError(t, err, args)
		return string(fast), string(slow)
	}
	for _, daemon := range [][]string{
		{verbVersion, flagFormat, formatServerVersion},
		{verbInfo, flagFormat, formatOS},
		{verbInfo, flagFormat, formatRuntime},
	} {
		fast, slow := both(daemon...)
		require.Equal(t, slow, fast, daemon)
	}
	images, err := cli.Run(ctx, nounImage, "ls", flagQuiet, flagNoTrunc)
	require.NoError(t, err)
	for digest := range strings.FieldsSeq(string(images)) {
		fastID, slowID := both(nounImage, verbImageInspect, flagFormat, formatImageID, "--", digest)
		require.Equal(t, slowID, fastID)
		config := []string{nounImage, verbImageInspect, flagFormat, formatImageConfig, "--", digest}
		fastConfig, slowConfig := both(config...)
		requireCovers(t, slowConfig, fastConfig)
		fastArray, slowArray := both(nounImage, verbImageInspect, "--", digest)
		requireCovers(t, slowArray, fastArray)
	}
	for _, kind := range [][]string{
		{nounContainer, "ls", flagAll, flagQuiet, flagNoTrunc},
		{kindNetwork, "ls", flagQuiet, flagNoTrunc},
		{kindNetwork, "ls", flagQuiet, flagNoTrunc, flagFilter, "driver=bridge"},
	} {
		fast, slow := both(kind...)
		require.Equal(t, slow, fast, kind)
		for id := range strings.FieldsSeq(fast) {
			fastJSON, slowJSON := both(kind[0], verbImageInspect, flagFormat, formatJSON, "--", id)
			requireCovers(t, slowJSON, fastJSON)
			if kind[0] == nounContainer {
				running := []string{kind[0], verbImageInspect, flagFormat, formatRunning, "--", id}
				fastRunning, slowRunning := both(running...)
				require.Equal(t, slowRunning, fastRunning)
				fastArray, slowArray := both(kind[0], verbImageInspect, "--", id)
				requireCovers(t, slowArray, fastArray)
			}
		}
	}
}

var keysTheProviderNeverReads = []string{"Status", "Storage", "Identity"}

func requireCovers(t *testing.T, cli, api string) {
	t.Helper()
	var want, got any
	require.NoError(t, json.Unmarshal([]byte(cli), &want))
	require.NoError(t, json.Unmarshal([]byte(api), &got))
	if diff := missing("", want, got); len(diff) > 0 {
		t.Fatalf("the API answer differs from the CLI's at: %s", strings.Join(diff, ", "))
	}
}

func missing(path string, want, got any) []string {
	switch w := want.(type) {
	case map[string]any:
		return missingKeys(path, w, got)
	case []any:
		return missingItems(path, w, got)
	default:
		absent := got == nil && (want == nil || reflect.ValueOf(want).IsZero())
		if absent || reflect.DeepEqual(want, got) {
			return nil
		}
		return []string{path}
	}
}

func missingKeys(path string, want map[string]any, got any) []string {
	g, _ := got.(map[string]any)
	top := path == "" || path == "[]"
	var out []string
	for key, value := range want {
		if top && slices.Contains(keysTheProviderNeverReads, key) {
			continue
		}
		out = append(out, missing(path+"."+key, value, g[key])...)
	}
	return out
}

func missingItems(path string, want []any, got any) []string {
	g, _ := got.([]any)
	if len(want) == 0 && got == nil {
		return nil
	}
	if len(want) != len(g) {
		return []string{path}
	}
	var out []string
	for i := range want {
		out = append(out, missing(path+"[]", want[i], g[i])...)
	}
	return out
}
