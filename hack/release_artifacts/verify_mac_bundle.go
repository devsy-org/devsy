package main

import (
	"debug/macho"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"
)

const flagGOARCH = "goarch"

func verifyMacBundleCmd() *cobra.Command {
	var app, goarch string
	cmd := &cobra.Command{
		Use:   "verify-mac-bundle",
		Short: "assert that every Mach-O file in the app at --app runs natively on --goarch",
		RunE: func(_ *cobra.Command, _ []string) error {
			return verifyMacBundle(app, goarch)
		},
	}
	cmd.Flags().StringVar(&app, "app", "", "path to the .app bundle")
	cmd.Flags().StringVar(&goarch, flagGOARCH, "", "expected GOARCH")
	for _, f := range []string{"app", flagGOARCH} {
		_ = cmd.MarkFlagRequired(f)
	}
	return cmd
}

func verifyMacBundle(app, goarch string) error {
	cpus := map[string]macho.Cpu{ArchAMD64: macho.CpuAmd64, ArchARM64: macho.CpuArm64}
	want, ok := cpus[goarch]
	if !ok {
		return fmt.Errorf("unsupported GOARCH %q", goarch)
	}
	checked, foreign, err := scanBundle(app, want)
	if err != nil {
		return err
	}
	if checked == 0 {
		return fmt.Errorf("::error::no Mach-O files found in %s", app)
	}
	if len(foreign) > 0 {
		return fmt.Errorf("::error::files without a %s build in %s:\n%s",
			goarch, app, strings.Join(foreign, "\n"))
	}
	fmt.Printf("app=%s arch=%s machOFiles=%d\n", app, goarch, checked)
	return nil
}

func scanBundle(app string, want macho.Cpu) (checked int, foreign []string, err error) {
	err = filepath.WalkDir(app, func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		got, err := machoCPUs(path)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if len(got) == 0 {
			return nil
		}
		checked++
		if !slices.Contains(got, want) {
			foreign = append(foreign, path)
		}
		return nil
	})
	return checked, foreign, err
}

func machoCPUs(path string) ([]macho.Cpu, error) {
	f, err := os.Open(path) // #nosec G304 G122 -- walks the bundle this pipeline just built.
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	var head [4]byte
	if _, err := io.ReadFull(f, head[:]); err != nil {
		if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
			return nil, nil
		}
		return nil, err
	}
	if !isMachO(head) {
		return nil, nil
	}
	if binary.BigEndian.Uint32(head[:]) == macho.MagicFat {
		return universalCPUs(f)
	}
	mf, err := macho.NewFile(f)
	if err != nil {
		return nil, fmt.Errorf("parse mach-o: %w", err)
	}
	return []macho.Cpu{mf.Cpu}, nil
}

func universalCPUs(r io.ReaderAt) ([]macho.Cpu, error) {
	fat, err := macho.NewFatFile(r)
	if err != nil {
		return nil, fmt.Errorf("parse universal mach-o: %w", err)
	}
	cpus := make([]macho.Cpu, 0, len(fat.Arches))
	for _, a := range fat.Arches {
		cpus = append(cpus, a.Cpu)
	}
	return cpus, nil
}
