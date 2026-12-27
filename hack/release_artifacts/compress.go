package main

import (
	"compress/gzip"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/spf13/cobra"
)

var cliBinaryName = regexp.MustCompile(
	`^devsy-(linux|darwin|windows)-(amd64|arm64)(-homebrew)?(\.exe)?$`,
)

func compressCmd() *cobra.Command {
	var dir string
	cmd := &cobra.Command{
		Use:   "compress",
		Short: "write a gzip copy beside every CLI binary in --dir",
		RunE: func(_ *cobra.Command, _ []string) error {
			return compressBinaries(dir)
		},
	}
	cmd.Flags().StringVar(&dir, "dir", "", "directory containing the CLI binaries")
	_ = cmd.MarkFlagRequired("dir")
	return cmd
}

func compressBinaries(dir string) error {
	files, err := walkFiles(dir)
	if err != nil {
		return fmt.Errorf("walk %s: %w", dir, err)
	}
	count := 0
	for _, path := range files {
		if !cliBinaryName.MatchString(filepath.Base(path)) {
			continue
		}
		if err := gzipFile(path, path+config.CompressedAssetSuffix); err != nil {
			return fmt.Errorf("compress %s: %w", path, err)
		}
		count++
	}
	if count == 0 {
		return fmt.Errorf("no CLI binaries in %s", dir)
	}
	return nil
}

func gzipFile(src, dst string) error {
	in, err := os.Open(src) // #nosec G304 -- caller-controlled release tooling.
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.Create(dst) // #nosec G304 -- caller-controlled release tooling.
	if err != nil {
		return err
	}
	defer func() { _ = out.Close() }()
	writer, err := gzip.NewWriterLevel(out, gzip.BestCompression)
	if err != nil {
		return err
	}
	if _, err := io.Copy(writer, in); err != nil {
		return err
	}
	if err := writer.Close(); err != nil {
		return err
	}
	return out.Close()
}
