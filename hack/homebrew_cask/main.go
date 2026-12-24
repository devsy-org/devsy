// Generates the Homebrew cask for the Devsy desktop app from the released
// macOS disk images and Linux AppImage, embedding each file's sha256.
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

const appImage = "Devsy_linux_x86_64.AppImage"

const caskTmpl = `cask "devsy" do
  version "{{ .Version }}"

  name "Devsy"
  desc "Standardized dev workspaces across Docker, Kubernetes, cloud, and SSH"
  homepage "https://www.devsy.sh"

  on_macos do
    arch arm: "arm64", intel: "x64"

    sha256 arm:   "{{ (index .Arches "arm").SHA256 }}",
           intel: "{{ (index .Arches "intel").SHA256 }}"

    url "https://github.com/{{ .Repo }}/releases/download/v#{version}/Devsy_mac_#{arch}.dmg"

    app "Devsy.app"

    zap trash: [
      "~/Library/Application Support/Devsy",
      "~/Library/Logs/Devsy",
      "~/Library/Preferences/sh.devsy.app.plist",
      "~/Library/Saved Application State/sh.devsy.app.savedState",
    ]
  end

  on_linux do
    depends_on arch: :x86_64

    sha256 "{{ .AppImageSHA256 }}"

    url "https://github.com/{{ .Repo }}/releases/download/v#{version}/{{ .AppImage }}"

    app_image "{{ .AppImage }}", target: "Devsy.AppImage"

    zap trash: "~/.config/Devsy"
  end
end
`

func render(desktopDir, repo, tag string) (string, error) {
	byKey := make(map[string]arch, len(arches))
	for _, a := range arches {
		sum, err := homebrew.FileSHA256(filepath.Join(desktopDir, a.DMG))
		if err != nil {
			return "", fmt.Errorf("checksum %s: %w", a.DMG, err)
		}
		a.SHA256 = sum
		byKey[a.Cask] = a
	}

	appImageSum, err := homebrew.FileSHA256(filepath.Join(desktopDir, appImage))
	if err != nil {
		return "", fmt.Errorf("checksum %s: %w", appImage, err)
	}

	data := struct {
		Version        string
		Repo           string
		Arches         map[string]arch
		AppImage       string
		AppImageSHA256 string
	}{
		Version:        strings.TrimPrefix(tag, "v"),
		Repo:           repo,
		Arches:         byKey,
		AppImage:       appImage,
		AppImageSHA256: appImageSum,
	}
	return homebrew.RenderTemplate("cask", caskTmpl, data)
}

func main() {
	homebrew.RunCLI(homebrew.CLIConfig{
		DirFlag:    "desktop-dir",
		DirUsage:   "directory containing the macOS disk images and the Linux AppImage",
		OutputDesc: "cask",
		Usage:      "usage: homebrew_cask --desktop-dir DIR --repo OWNER/REPO --tag TAG --out FILE",
		Render:     render,
	})
}
