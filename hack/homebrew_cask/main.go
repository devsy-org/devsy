// Generates the Homebrew cask for the Devsy desktop app from the released
// per-arch macOS disk images, embedding each image's sha256.
package main

import (
	"fmt"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/hack/internal/homebrew"
)

type arch struct {
	Cask   string // cask arch token: arm, intel
	DMG    string // release asset filename
	SHA256 string
}

var arches = []arch{
	{Cask: "arm", DMG: "Devsy_mac_arm64.dmg"},
	{Cask: "intel", DMG: "Devsy_mac_x64.dmg"},
}

const caskTmpl = `cask "devsy" do
  arch arm: "arm64", intel: "x64"

  version "{{ .Version }}"
  sha256 arm:   "{{ (index .Arches "arm").SHA256 }}",
         intel: "{{ (index .Arches "intel").SHA256 }}"

  url "https://github.com/{{ .Repo }}/releases/download/v#{version}/Devsy_mac_#{arch}.dmg"
  name "Devsy"
  desc "Standardized dev workspaces across Docker, Kubernetes, cloud, and SSH"
  homepage "https://www.devsy.sh"

  app "Devsy.app"

  zap trash: [
    "~/Library/Application Support/Devsy",
    "~/Library/Logs/Devsy",
    "~/Library/Preferences/sh.devsy.app.plist",
    "~/Library/Saved Application State/sh.devsy.app.savedState",
  ]
end
`

func render(dmgDir, repo, tag string) (string, error) {
	byKey := make(map[string]arch, len(arches))
	for _, a := range arches {
		sum, err := homebrew.FileSHA256(filepath.Join(dmgDir, a.DMG))
		if err != nil {
			return "", fmt.Errorf("checksum %s: %w", a.DMG, err)
		}
		a.SHA256 = sum
		byKey[a.Cask] = a
	}

	data := struct {
		Version string
		Repo    string
		Arches  map[string]arch
	}{Version: strings.TrimPrefix(tag, "v"), Repo: repo, Arches: byKey}
	return homebrew.RenderTemplate("cask", caskTmpl, data)
}

func main() {
	homebrew.RunCLI(homebrew.CLIConfig{
		DirFlag:    "dmg-dir",
		DirUsage:   "directory containing the Devsy_mac_<arch>.dmg release images",
		OutputDesc: "cask",
		Usage:      "usage: homebrew_cask --dmg-dir DIR --repo OWNER/REPO --tag TAG --out FILE",
		Render:     render,
	})
}
