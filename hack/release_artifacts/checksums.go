package main

import (
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/spf13/cobra"
)

type releaseMetadata struct {
	Assets []releaseAsset `json:"assets"`
}

type releaseAsset struct {
	Name   string `json:"name"`
	State  string `json:"state"`
	Size   int64  `json:"size"`
	Digest string `json:"digest"`
}

var (
	assetNamePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._+-]*$`)
	sha256Pattern    = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

func checksumsCmd() *cobra.Command {
	var tag string
	cmd := &cobra.Command{
		Use:   "checksums",
		Short: "validate downloads and write checksums.txt from GitHub release metadata",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return writeChecksums(cmd.InOrStdin(), cmd.OutOrStdout(), tag)
		},
	}
	cmd.Flags().StringVar(&tag, "tag", "", "release tag")
	_ = cmd.MarkFlagRequired("tag")
	return cmd
}

func requiredDownloads(tag string) []string {
	names := []string{
		"Devsy.flatpak", "Devsy_linux_amd64.deb", "Devsy_linux_x86_64.AppImage",
		"Devsy_linux_x86_64.rpm", "Devsy_win_x64.exe",
		"Devsy_mac_arm64.dmg", "Devsy_mac_arm64.zip", "Devsy_mac_x64.dmg", "Devsy_mac_x64.zip",
	}
	for _, arch := range []string{ArchAMD64, ArchARM64} {
		names = append(names, "devsy-agent-linux-"+arch+".bin")
		binaries := []string{
			"devsy-linux-" + arch,
			"devsy-darwin-" + arch,
			"devsy-windows-" + arch + ".exe",
		}
		if !strings.Contains(tag, "-") {
			binaries = append(binaries,
				"devsy-linux-"+arch+"-homebrew",
				"devsy-darwin-"+arch+"-homebrew",
			)
		}
		for _, binary := range binaries {
			names = append(names, binary, binary+config.CompressedAssetSuffix)
		}
	}
	return names
}

func releaseDigests(assets []releaseAsset) (map[string]string, error) {
	digests := make(map[string]string, len(assets))
	for _, asset := range assets {
		if asset.Name == "checksums.txt" {
			continue
		}
		if !assetNamePattern.MatchString(asset.Name) || digests[asset.Name] != "" {
			return nil, fmt.Errorf("invalid or duplicate release filename %q", asset.Name)
		}
		if asset.State != "uploaded" || asset.Size <= 0 ||
			!sha256Pattern.MatchString(asset.Digest) {
			return nil, fmt.Errorf(
				"incomplete release upload or missing SHA-256 for %s",
				asset.Name,
			)
		}
		digests[asset.Name] = strings.TrimPrefix(asset.Digest, "sha256:")
	}
	return digests, nil
}

func writeChecksums(input io.Reader, output io.Writer, tag string) error {
	var release releaseMetadata
	if err := json.NewDecoder(input).Decode(&release); err != nil {
		return fmt.Errorf("read release metadata: %w", err)
	}
	digests, err := releaseDigests(release.Assets)
	if err != nil {
		return err
	}
	for _, name := range requiredDownloads(tag) {
		if digests[name] == "" {
			return fmt.Errorf("release %s is missing %s", tag, name)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(digests)) {
		if _, err := fmt.Fprintf(output, "%s  %s\n", digests[name], name); err != nil {
			return err
		}
	}
	return nil
}
