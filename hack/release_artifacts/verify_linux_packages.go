package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
)

type linuxPackages struct{ appImage, deb, rpm string }

func verifyLinuxPackagesCmd() *cobra.Command {
	var appID, releaseDir, workDir string
	cmd := &cobra.Command{
		Use:   "verify-linux-packages",
		Short: "extract the Linux desktop packages and verify their identity and icons",
		RunE: func(cmd *cobra.Command, _ []string) error {
			return verifyLinuxPackages(cmd.Context(), appID, releaseDir, workDir)
		},
	}
	cmd.Flags().StringVar(&appID, "app-id", "", "expected application ID")
	cmd.Flags().StringVar(&releaseDir, "release-dir", "", "directory holding the built packages")
	cmd.Flags().StringVar(&workDir, "work-dir", "", "directory to extract into; it is replaced")
	for _, f := range []string{"app-id", "release-dir", "work-dir"} {
		_ = cmd.MarkFlagRequired(f)
	}
	return cmd
}

func verifyLinuxPackages(ctx context.Context, appID, releaseDir, workDir string) error {
	pkgs, err := findLinuxPackages(releaseDir)
	if err != nil {
		return err
	}
	work, err := filepath.Abs(workDir)
	if err != nil {
		return err
	}
	if err := checkRPMSize(ctx, pkgs.rpm); err != nil {
		return err
	}
	if err := extractLinuxPackages(ctx, pkgs, work); err != nil {
		return err
	}
	return verifyExtractedPackages(ctx, appID, work)
}

func findLinuxPackages(dir string) (linuxPackages, error) {
	var found [3]string
	for i, pattern := range []string{"*.AppImage", "*.deb", "*.rpm"} {
		matches, err := filepath.Glob(filepath.Join(dir, pattern))
		if err != nil {
			return linuxPackages{}, err
		}
		if len(matches) == 0 {
			return linuxPackages{}, fmt.Errorf("missing %s package in %s", pattern, dir)
		}
		if found[i], err = filepath.Abs(matches[0]); err != nil {
			return linuxPackages{}, err
		}
	}
	return linuxPackages{appImage: found[0], deb: found[1], rpm: found[2]}, nil
}

func checkRPMSize(ctx context.Context, rpm string) error {
	out, err := exec.CommandContext(ctx, "rpm", "-qp", "--qf", "%{SIZE}", rpm).Output()
	if err != nil {
		return fmt.Errorf("read rpm header: %w", err)
	}
	if size, err := strconv.ParseInt(strings.TrimSpace(string(out)), 10, 64); err != nil ||
		size <= 0 {
		return fmt.Errorf("rpm header has no SIZE tag: %q", out)
	}
	return nil
}

func extractLinuxPackages(ctx context.Context, pkgs linuxPackages, work string) error {
	if err := os.RemoveAll(work); err != nil {
		return err
	}
	for _, name := range []string{"appimage", "deb", "rpm"} {
		if err := os.MkdirAll(filepath.Join(work, name), 0o750); err != nil {
			return err
		}
	}
	// #nosec G302 -- the AppImage has to be executable to extract itself
	if err := os.Chmod(pkgs.appImage, 0o755); err != nil {
		return err
	}
	self := exec.CommandContext(ctx, pkgs.appImage, "--appimage-extract")
	if err := runIn(filepath.Join(work, "appimage"), self); err != nil {
		return err
	}
	deb := exec.CommandContext(ctx, "dpkg-deb", "-x", pkgs.deb, filepath.Join(work, "deb"))
	if err := runIn(work, deb); err != nil {
		return err
	}
	return extractRPM(ctx, pkgs.rpm, filepath.Join(work, "rpm"))
}

func runIn(dir string, cmd *exec.Cmd) error {
	cmd.Dir, cmd.Stderr = dir, os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(cmd.Path), err)
	}
	return nil
}

func extractRPM(ctx context.Context, rpm, dir string) error {
	convert := exec.CommandContext(ctx, "rpm2cpio", rpm)
	unpack := exec.CommandContext(ctx, "cpio", "-idm", "--quiet")
	pipe, err := convert.StdoutPipe()
	if err != nil {
		return err
	}
	convert.Stderr = os.Stderr
	unpack.Dir, unpack.Stdin, unpack.Stderr = dir, pipe, os.Stderr
	if err := convert.Start(); err != nil {
		return fmt.Errorf("rpm2cpio: %w", err)
	}
	if err := unpack.Run(); err != nil {
		return fmt.Errorf("cpio: %w", err)
	}
	if err := convert.Wait(); err != nil {
		return fmt.Errorf("rpm2cpio: %w", err)
	}
	return nil
}

func verifyExtractedPackages(ctx context.Context, appID, work string) error {
	appRoot := filepath.Join(work, "appimage", "squashfs-root")
	desktopName := appID + ".desktop"
	if err := verifyLinuxDesktop(
		appID,
		filepath.Join(appRoot, desktopName),
		filepath.Join(appRoot, "usr", "share", "icons", "hicolor"),
		[]string{
			filepath.Join(appRoot, "resources", "app-icon.png"),
			filepath.Join(appRoot, "devsy-desktop.png"),
		},
	); err != nil {
		return err
	}
	entries := []string{filepath.Join(appRoot, desktopName)}
	for _, name := range []string{"deb", "rpm"} {
		root := filepath.Join(work, name)
		entry := filepath.Join(root, "usr", "share", "applications", desktopName)
		if err := verifyLinuxDesktop(
			appID,
			entry,
			filepath.Join(root, "usr", "share", "icons", "hicolor"),
			[]string{filepath.Join(root, "opt", "Devsy", "resources", "app-icon.png")},
		); err != nil {
			return err
		}
		entries = append(entries, entry)
	}
	validate := exec.CommandContext(ctx, "desktop-file-validate", entries...)
	validate.Stdout = os.Stdout
	if err := runIn(work, validate); err != nil {
		return err
	}
	return verifyPackagedName(filepath.Join(appRoot, "resources", "app.asar"), desktopName)
}

func verifyPackagedName(archive, want string) error {
	data, err := readAsarFile(archive, "package.json")
	if err != nil {
		return fmt.Errorf("%s: %w", archive, err)
	}
	var manifest struct {
		DesktopName string `json:"desktopName"`
	}
	if err := json.Unmarshal(data, &manifest); err != nil {
		return fmt.Errorf("%s: package.json: %w", archive, err)
	}
	if manifest.DesktopName != want {
		return fmt.Errorf("bundled desktopName is %q, expected %s", manifest.DesktopName, want)
	}
	return nil
}

type asarEntry struct {
	Offset string `json:"offset"`
	Size   int64  `json:"size"`
}

func readAsarFile(archive, name string) ([]byte, error) {
	const maxFile = 1 << 20
	f, err := os.Open(filepath.Clean(archive))
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	files, dataStart, err := readAsarHeader(f)
	if err != nil {
		return nil, err
	}
	entry, ok := files[name]
	if !ok || entry.Size < 0 || entry.Size > maxFile {
		return nil, fmt.Errorf("no readable %s in the archive", name)
	}
	offset, err := strconv.ParseInt(entry.Offset, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("offset of %s: %w", name, err)
	}
	data := make([]byte, entry.Size)
	_, err = f.ReadAt(data, dataStart+offset)
	return data, err
}

func readAsarHeader(
	r io.Reader,
) (files map[string]asarEntry, dataStart int64, err error) {
	const prefixSize, maxHeader = 16, 64 << 20
	var prefix [prefixSize]byte
	if _, err = io.ReadFull(r, prefix[:]); err != nil {
		return nil, 0, err
	}
	headerSize := binary.LittleEndian.Uint32(prefix[4:8])
	jsonSize := binary.LittleEndian.Uint32(prefix[12:16])
	if jsonSize > maxHeader || headerSize > maxHeader {
		return nil, 0, fmt.Errorf("asar header of %d bytes is too large", headerSize)
	}
	raw := make([]byte, jsonSize)
	if _, err = io.ReadFull(r, raw); err != nil {
		return nil, 0, err
	}
	var header struct {
		Files map[string]asarEntry `json:"files"`
	}
	if err := json.Unmarshal(raw, &header); err != nil {
		return nil, 0, fmt.Errorf("asar header: %w", err)
	}
	return header.Files, 8 + int64(headerSize), nil
}
