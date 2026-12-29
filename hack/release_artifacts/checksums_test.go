package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	stableTag = "v1.37.1"
	betaTag   = "v1.38.0-beta.1"
)

func uploadedAsset(name string) releaseAsset {
	return releaseAsset{
		Name:   name,
		State:  "uploaded",
		Size:   int64(len(name)),
		Digest: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(name))),
	}
}

func assetInput(t *testing.T, assets []releaseAsset) *bytes.Reader {
	t.Helper()
	data, err := json.Marshal(releaseMetadata{Assets: assets})
	require.NoError(t, err)
	return bytes.NewReader(data)
}

func downloadsExcept(tag, omit string) []releaseAsset {
	var assets []releaseAsset
	for _, name := range requiredDownloads(tag) {
		if name != omit {
			assets = append(assets, uploadedAsset(name))
		}
	}
	return assets
}

func TestChecksumsForInstallerAndManualDownloads(t *testing.T) {
	assets := append(downloadsExcept(betaTag, ""), uploadedAsset("extra.zip"))
	slices.Reverse(assets)
	assets = append(assets, releaseAsset{Name: "checksums.txt"})
	var output bytes.Buffer
	require.NoError(t, writeChecksums(assetInput(t, assets), &output, betaTag))
	lines := strings.Split(strings.TrimSpace(output.String()), "\n")
	var names []string
	for _, line := range lines {
		_, name, ok := strings.Cut(line, "  ")
		require.True(t, ok)
		names = append(names, name)
	}
	require.True(t, slices.IsSorted(names))
	for _, name := range []string{
		"devsy-linux-amd64", "devsy-darwin-arm64-compressed.gz", "Devsy_win_x64.exe", "extra.zip",
	} {
		line := fmt.Sprintf("%x  %s", sha256.Sum256([]byte(name)), name)
		require.Contains(t, lines, line)
	}
	require.NotContains(t, output.String(), "checksums.txt")
	require.NotContains(t, output.String(), "-homebrew")
}

func TestMissingDownloadBlocksFinalization(t *testing.T) {
	for _, name := range []string{
		"devsy-linux-amd64-compressed.gz", "devsy-agent-linux-arm64.bin", "Devsy_mac_x64.dmg",
		"devsy-windows-arm64.exe", "Devsy.flatpak", "devsy-darwin-arm64-homebrew-compressed.gz",
	} {
		t.Run(name, func(t *testing.T) {
			var output bytes.Buffer
			input := assetInput(t, downloadsExcept(stableTag, name))
			require.ErrorContains(t, writeChecksums(input, &output, stableTag), name)
			require.Empty(t, output.String())
		})
	}
}

func TestChecksumsRejectBadUploadsWithoutPartialOutput(t *testing.T) {
	valid := uploadedAsset("extra.zip")
	for _, asset := range []releaseAsset{
		uploadedAsset("../bad"), uploadedAsset("extra.zip\nother"), uploadedAsset("Devsy.flatpak"),
		{Name: valid.Name, State: "starter", Size: valid.Size, Digest: valid.Digest},
		{Name: valid.Name, State: valid.State, Digest: valid.Digest},
		{Name: valid.Name, State: valid.State, Size: valid.Size, Digest: "sha256:bad"},
		{Name: valid.Name, State: valid.State, Size: valid.Size},
	} {
		var output bytes.Buffer
		input := assetInput(t, append(downloadsExcept(betaTag, ""), asset))
		require.Error(t, writeChecksums(input, &output, betaTag), "%+v", asset)
		require.Empty(t, output.String())
	}
}
