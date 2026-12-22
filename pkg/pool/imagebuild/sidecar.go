package imagebuild

import (
	"context"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

const sidecarDockerfile = "FROM scratch\nCOPY devsy /devsy\nENV PATH=/\n"

func (b Builder) Sidecar(ctx context.Context, binary string) (string, error) {
	if err := checkStatic(binary); err != nil {
		return "", err
	}
	contextDir := filepath.Join(b.Dir, "sidecar")
	if err := os.MkdirAll(contextDir, 0o750); err != nil {
		return "", err
	}
	digest, err := copyBinary(binary, filepath.Join(contextDir, "devsy"))
	if err != nil {
		return "", err
	}
	tag := "devsy-pool-sidecar:" + digest[:12]
	if details, err := b.inspect(ctx, tag); err == nil {
		return details.ID, nil
	}
	dockerfile := filepath.Join(contextDir, "Dockerfile")
	if err := os.WriteFile(dockerfile, []byte(sidecarDockerfile), 0o600); err != nil {
		return "", err
	}
	if err := b.Docker.Stream(
		ctx,
		"build",
		"--tag",
		tag,
		"--file",
		dockerfile,
		contextDir,
	); err != nil {
		return "", fmt.Errorf("build egress sidecar image: %w", err)
	}
	details, err := b.inspect(ctx, tag)
	if err != nil {
		return "", err
	}
	return details.ID, nil
}

func checkStatic(binary string) error {
	const hint = "pass --local-sidecar-image, or use a statically linked Linux devsy binary"
	file, err := elf.Open(binary)
	if err != nil {
		return errors.New("this devsy binary is not a Linux binary; " + hint)
	}
	defer func() { _ = file.Close() }()
	for _, prog := range file.Progs {
		if prog.Type == elf.PT_INTERP {
			return errors.New("this devsy binary is dynamically linked; " + hint)
		}
	}
	return nil
}

func copyBinary(from, to string) (string, error) {
	in, err := os.Open(filepath.Clean(from))
	if err != nil {
		return "", err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(filepath.Clean(to), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, hash), in)
	if err := errors.Join(err, out.Chmod(0o755), out.Close()); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}
