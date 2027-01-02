package imagebuild

import (
	"archive/tar"
	"bytes"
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

const (
	sidecarDockerfile = "FROM scratch\nCOPY devsy /devsy\nENV PATH=/\n"
	caName            = "ca.crt"
	caCopy            = "COPY " + caName + " /etc/ssl/certs/ca-certificates.crt\n"
)

var hostCAFiles = []string{
	"/etc/ssl/certs/ca-certificates.crt",
	"/etc/pki/tls/certs/ca-bundle.crt",
	"/etc/ssl/cert.pem",
	"/etc/ssl/ca-bundle.pem",
}

func (b Builder) Sidecar(ctx context.Context, binary string) (string, error) {
	if err := checkStatic(binary); err != nil {
		return "", err
	}
	contextDir := filepath.Join(b.Dir, "sidecar")
	dockerfileText, tag, err := stageSidecar(contextDir, binary)
	if err != nil {
		return "", err
	}
	if details, err := b.inspect(ctx, tag); err == nil {
		return details.ID, nil
	}
	dockerfile := filepath.Join(contextDir, "Dockerfile")
	if err := os.WriteFile(dockerfile, []byte(dockerfileText), 0o600); err != nil {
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

// SidecarArchive is the build context of the sidecar image, for a Docker that
// cannot read this computer's files.
func (b Builder) SidecarArchive(binary string) (archive []byte, tag string, err error) {
	if err := checkStatic(binary); err != nil {
		return nil, "", err
	}
	contextDir := filepath.Join(b.Dir, "sidecar")
	dockerfile, tag, err := stageSidecar(contextDir, binary)
	if err != nil {
		return nil, "", err
	}
	if err := os.WriteFile(filepath.Join(contextDir, "Dockerfile"),
		[]byte(dockerfile), 0o600); err != nil {
		return nil, "", err
	}
	archive, err = archiveContext(contextDir)
	return archive, tag, err
}

func archiveContext(contextDir string) ([]byte, error) {
	entries, err := os.ReadDir(contextDir)
	if err != nil {
		return nil, err
	}
	var buffer bytes.Buffer
	writer := tar.NewWriter(&buffer)
	for _, entry := range entries {
		content, err := os.ReadFile(filepath.Clean(filepath.Join(contextDir, entry.Name())))
		if err != nil {
			return nil, err
		}
		header := &tar.Header{Name: entry.Name(), Mode: 0o644, Size: int64(len(content))}
		if entry.Name() == "devsy" {
			header.Mode = 0o755
		}
		if err := writer.WriteHeader(header); err != nil {
			return nil, err
		}
		if _, err := writer.Write(content); err != nil {
			return nil, err
		}
	}
	if err := writer.Close(); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}

func stageSidecar(contextDir, binary string) (dockerfile, tag string, err error) {
	if err := os.MkdirAll(contextDir, 0o750); err != nil {
		return "", "", err
	}
	digest, err := copyBinary(binary, filepath.Join(contextDir, "devsy"))
	if err != nil {
		return "", "", err
	}
	dockerfile, certs, err := stageCerts(contextDir)
	sum := sha256.Sum256(append([]byte(digest+dockerfile), certs...))
	return dockerfile, "devsy-pool-sidecar:" + hex.EncodeToString(sum[:])[:12], err
}

func stageCerts(contextDir string) (dockerfile string, certs []byte, err error) {
	certs, err = hostCerts()
	if err != nil || len(certs) == 0 {
		return sidecarDockerfile, nil, err
	}
	path := filepath.Join(contextDir, caName)
	if err := os.WriteFile(path, certs, 0o600); err != nil {
		return "", nil, err
	}
	err = os.Chmod(path, 0o644) // #nosec G302 G703 -- public certificates the sidecar user reads.
	return sidecarDockerfile + caCopy, certs, err
}

func hostCerts() ([]byte, error) {
	for _, name := range append([]string{os.Getenv("SSL_CERT_FILE")}, hostCAFiles...) {
		if name == "" {
			continue
		}
		data, err := os.ReadFile(filepath.Clean(name)) // #nosec G304 G703
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		return data, err
	}
	return nil, nil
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

const controllerDockerfile = "FROM alpine/git:v2.49.1\nCOPY devsy /devsy\nENTRYPOINT [\"/devsy\"]\n"

func (b Builder) Controller(ctx context.Context, binary string) (string, error) {
	if err := checkStatic(binary); err != nil {
		return "", err
	}
	contextDir := filepath.Join(b.Dir, "controller")
	if err := os.MkdirAll(contextDir, 0o750); err != nil {
		return "", err
	}
	digest, err := copyBinary(binary, filepath.Join(contextDir, "devsy"))
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(digest + controllerDockerfile))
	tag := "devsy-pool-controller:" + hex.EncodeToString(sum[:])[:12]
	dockerfile := filepath.Join(contextDir, "Dockerfile")
	if err := os.WriteFile(dockerfile, []byte(controllerDockerfile), 0o600); err != nil {
		return "", err
	}
	err = b.Docker.Stream(ctx, "build", "--tag", tag, "--file", dockerfile, contextDir)
	if err != nil {
		return "", fmt.Errorf("build pool controller image: %w", err)
	}
	details, err := b.inspect(ctx, tag)
	if err != nil {
		return "", err
	}
	return details.ID, nil
}
