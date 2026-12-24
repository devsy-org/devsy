package devsy

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const (
	putFile = `mkdir -p -- "$(dirname -- "$1")" && cat > "$1" && chmod "$2" "$1"`
	putDir  = `mkdir -p -- "$1" && tar -xf - -C "$1"`
	getPath = `if [ -d "$1" ]; then printf d && tar -cf - -C "$1" .; else printf f && cat -- "$1"; fi`
)

func (c *Client) CopyTo(ctx context.Context, name, hostPath, workspacePath string) error {
	info, err := os.Stat(hostPath)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		file, err := os.Open(hostPath) //nolint:gosec // the caller chooses the file
		if err != nil {
			return err
		}
		defer func() { _ = file.Close() }()
		return c.Exec(ctx, name, Command{
			Args: []string{
				"sh", "-c", putFile, "sh",
				workspacePath, fmt.Sprintf("%o", info.Mode().Perm()),
			},
			Stdin: file,
		})
	}
	reader, writer := io.Pipe()
	packed := make(chan error, 1)
	go func() {
		err := pack(writer, hostPath)
		_ = writer.CloseWithError(err)
		packed <- err
	}()
	execErr := c.Exec(ctx, name, Command{
		Args:  []string{"sh", "-c", putDir, "sh", workspacePath},
		Stdin: reader,
	})
	_ = reader.Close()
	if packErr := <-packed; packErr != nil && !errors.Is(packErr, io.ErrClosedPipe) {
		return packErr
	}
	return execErr
}

func pack(out io.Writer, dir string) error {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	archive := tar.NewWriter(out)
	if err := archive.AddFS(root.FS()); err != nil {
		return err
	}
	return archive.Close()
}

func (c *Client) CopyFrom(ctx context.Context, name, workspacePath, hostPath string) error {
	reader, writer := io.Pipe()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		err := c.Exec(ctx, name, Command{
			Args:   []string{"sh", "-c", getPath, "sh", workspacePath},
			Stdout: writer,
		})
		_ = writer.CloseWithError(err)
		done <- err
	}()
	receiveErr := receive(reader, hostPath)
	if receiveErr == nil {
		_, receiveErr = io.Copy(io.Discard, reader)
	}
	_ = reader.CloseWithError(receiveErr)
	if receiveErr != nil {
		cancel()
	}
	execErr := <-done
	if receiveErr != nil {
		return receiveErr
	}
	return execErr
}

func receive(in io.Reader, hostPath string) error {
	kind := make([]byte, 1)
	if _, err := io.ReadFull(in, kind); err != nil {
		return fmt.Errorf("read from the workspace: %w", err)
	}
	if kind[0] == 'd' {
		return unpack(in, hostPath)
	}
	temp, err := os.CreateTemp(filepath.Dir(hostPath), ".devsy-copy-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(temp.Name()) }()
	_, err = io.Copy(temp, in)
	if err := errors.Join(err, temp.Chmod(0o644), temp.Close()); err != nil {
		return err
	}
	return os.Rename(temp.Name(), hostPath)
}

func unpack(in io.Reader, dir string) error {
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	archive := tar.NewReader(in)
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		if err := extract(root, header, archive); err != nil {
			return fmt.Errorf("copy %q from the workspace: %w", header.Name, err)
		}
	}
}

func inGitFolder(name string) bool {
	for part := range strings.SplitSeq(filepath.ToSlash(name), "/") {
		part = strings.TrimRight(part, " .")
		if strings.EqualFold(part, ".git") || strings.EqualFold(part, "git~1") {
			return true
		}
	}
	return false
}

func extract(root *os.Root, header *tar.Header, content io.Reader) error {
	name := filepath.FromSlash(path.Clean(header.Name))
	if !filepath.IsLocal(name) {
		return errors.New("path leaves the destination folder")
	}
	if inGitFolder(name) {
		return nil
	}
	mode := header.FileInfo().Mode().Perm()
	switch header.Typeflag {
	case tar.TypeDir:
		return root.MkdirAll(name, mode|0o700)
	case tar.TypeReg:
		if err := root.MkdirAll(filepath.Dir(name), 0o750); err != nil {
			return err
		}
		file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, mode)
		if err != nil {
			return err
		}
		_, err = io.Copy(file, content)
		return errors.Join(err, file.Close())
	default:
		return nil
	}
}
