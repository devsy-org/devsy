package changes

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const (
	MaxPatch         = 16 << 20
	maxSnapshotBytes = 4 << 30
	maxSnapshotFiles = 500_000
	baseRef          = "base"
	afterRef         = "after"
	modeFile         = "100644"
	modeExecutable   = "100755"
	modeLink         = "120000"
)

var (
	ErrPatchTooLarge    = errors.New("the workspace changes exceed the 16 MiB patch limit")
	errSnapshotTooLarge = errors.New("the workspace is too large to compare")
	errNoBase           = errors.New("no starting snapshot of the workspace")
)

type Recorder struct {
	dir  string
	base bool
}

func New(ctx context.Context, parent string) (*Recorder, error) {
	dir, err := os.MkdirTemp(parent, "changes-")
	if err != nil {
		return nil, err
	}
	r := &Recorder{dir: dir}
	if _, err := r.git(ctx, nil, "init", "--quiet", "--bare", r.repo()); err != nil {
		return nil, errors.Join(err, r.Close())
	}
	return r, nil
}

func (r *Recorder) Close() error { return os.RemoveAll(r.dir) }

func (r *Recorder) Base(ctx context.Context, workspace io.Reader) error {
	err := r.record(ctx, baseRef, workspace)
	r.base = err == nil
	return err
}

func (r *Recorder) Patch(ctx context.Context, workspace io.Reader) ([]byte, error) {
	if !r.base {
		return nil, errNoBase
	}
	if err := r.record(ctx, afterRef, workspace); err != nil {
		return nil, err
	}
	tree, err := r.withoutIgnored(ctx)
	if err != nil {
		return nil, err
	}
	out := &limited{max: MaxPatch}
	err = r.run(ctx, command{stdout: out, args: []string{
		"diff", "--binary", "--full-index", "--no-ext-diff", "--no-textconv",
		"--no-color", "--find-renames", "--src-prefix=a/", "--dst-prefix=b/",
		baseRef, tree,
	}})
	if out.over {
		return nil, ErrPatchTooLarge
	}
	return out.Bytes(), err
}

func (r *Recorder) repo() string { return filepath.Join(r.dir, "repo") }

func (r *Recorder) record(ctx context.Context, ref string, workspace io.Reader) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	reader, writer := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := r.run(ctx, command{stdin: reader, args: []string{
			"fast-import", "--quiet", "--force",
		}})
		_ = reader.CloseWithError(cmpError(err))
		done <- err
	}()
	err := writeStream(writer, ref, tar.NewReader(workspace))
	if err != nil {
		cancel()
	}
	_ = writer.CloseWithError(err)
	importErr := <-done
	if err != nil {
		return err
	}
	return importErr
}

func cmpError(err error) error {
	if err == nil {
		return io.ErrClosedPipe
	}
	return err
}

type entry struct {
	mode string
	mark int
}

type stream struct {
	out   *bufio.Writer
	files map[string]entry
	marks int
	size  int64
}

func writeStream(w io.Writer, ref string, archive *tar.Reader) error {
	s := &stream{out: bufio.NewWriter(w), files: map[string]entry{}}
	for {
		header, err := archive.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("read workspace archive: %w", err)
		}
		if err := s.add(header, archive); err != nil {
			return err
		}
	}
	s.commit(ref)
	return s.out.Flush()
}

func (s *stream) add(header *tar.Header, content io.Reader) error {
	name, ok := workspacePath(header.Name)
	if !ok {
		return nil
	}
	if len(s.files) >= maxSnapshotFiles {
		return errSnapshotTooLarge
	}
	switch header.Typeflag {
	case tar.TypeReg:
		return s.blob(name, fileMode(header), header.Size, content)
	case tar.TypeSymlink:
		return s.blob(name, modeLink, int64(len(header.Linkname)),
			strings.NewReader(header.Linkname))
	case tar.TypeLink:
		return s.link(name, header.Linkname)
	}
	return nil
}

func fileMode(header *tar.Header) string {
	if header.Mode&0o111 != 0 {
		return modeExecutable
	}
	return modeFile
}

func (s *stream) link(name, linkname string) error {
	target, ok := workspacePath(linkname)
	linked, found := s.files[target]
	if !ok || !found {
		return fmt.Errorf("%q is a hard link to a file that a patch cannot include", name)
	}
	s.files[name] = linked
	return nil
}

func (s *stream) blob(name, mode string, size int64, content io.Reader) error {
	s.size += size
	if size < 0 || s.size > maxSnapshotBytes {
		return errSnapshotTooLarge
	}
	s.marks++
	s.files[name] = entry{mode: mode, mark: s.marks}
	if _, err := fmt.Fprintf(s.out, "blob\nmark :%d\ndata %d\n", s.marks, size); err != nil {
		return err
	}
	if _, err := io.CopyN(s.out, content, size); err != nil {
		return err
	}
	return s.out.WriteByte('\n')
}

func (s *stream) commit(ref string) {
	_, _ = fmt.Fprintf(s.out,
		"commit refs/heads/%s\ncommitter pool <pool@localhost> 0 +0000\ndata 0\n", ref)
	_, _ = s.out.WriteString("deleteall\n")
	for name, file := range s.files {
		_, _ = fmt.Fprintf(s.out, "M %s :%d %s\n", file.mode, file.mark, quote(name))
	}
}

var quoter = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

func quote(name string) string { return `"` + quoter.Replace(name) + `"` }

func workspacePath(name string) (string, bool) {
	_, rest, _ := strings.Cut(strings.TrimPrefix(name, "./"), "/")
	rest = strings.TrimSuffix(rest, "/")
	if rest == "" || path.Clean(rest) != rest || !filepath.IsLocal(rest) {
		return "", false
	}
	isGit := func(part string) bool { return strings.EqualFold(part, ".git") }
	return rest, !slices.ContainsFunc(strings.Split(rest, "/"), isGit)
}

func (r *Recorder) withoutIgnored(ctx context.Context) (string, error) {
	added, err := r.git(ctx, nil, "diff", "--no-renames", "--diff-filter=A", "--name-only", "-z",
		baseRef, afterRef)
	if err != nil || len(added) == 0 {
		return afterRef, err
	}
	rules := filepath.Join(r.dir, "rules")
	ignored, err := r.ignored(ctx, rules, added)
	if err != nil || len(ignored) == 0 {
		return afterRef, err
	}
	if _, err := r.git(ctx, nil, "read-tree", afterRef); err != nil {
		return "", err
	}
	if _, err := r.git(ctx, implicit(ignored), "-c", "core.bare=false", "--work-tree="+rules,
		"update-index", "--force-remove", "-z", "--stdin"); err != nil {
		return "", err
	}
	tree, err := r.git(ctx, nil, "write-tree")
	return strings.TrimSpace(string(tree)), err
}

func (r *Recorder) ignored(ctx context.Context, rules string, added []byte) ([]byte, error) {
	if err := r.writeIgnoreRules(ctx, rules); err != nil {
		return nil, err
	}
	ignored, err := r.git(ctx, explicit(added), "-c", "core.bare=false", "--work-tree="+rules,
		"check-ignore", "--no-index", "-z", "--stdin")
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 1 {
		return nil, nil
	}
	return ignored, err
}

func explicit(names []byte) []byte {
	var out bytes.Buffer
	for name := range bytes.SplitSeq(bytes.TrimSuffix(names, []byte{0}), []byte{0}) {
		out.WriteString("./")
		out.Write(name)
		out.WriteByte(0)
	}
	return out.Bytes()
}

func implicit(names []byte) []byte {
	var out bytes.Buffer
	for name := range bytes.SplitSeq(bytes.TrimSuffix(names, []byte{0}), []byte{0}) {
		out.Write(bytes.TrimPrefix(name, []byte("./")))
		out.WriteByte(0)
	}
	return out.Bytes()
}

func (r *Recorder) writeIgnoreRules(ctx context.Context, root string) error {
	if err := os.MkdirAll(root, 0o700); err != nil {
		return err
	}
	listing, err := r.git(ctx, nil, "ls-tree", "-r", "-z", "--full-tree", baseRef)
	if err != nil {
		return err
	}
	for line := range strings.SplitSeq(string(listing), "\x00") {
		info, name, found := strings.Cut(line, "\t")
		fields := strings.Fields(info)
		if !found || path.Base(name) != ".gitignore" || fields[0] == modeLink {
			continue
		}
		target := filepath.Join(root, filepath.FromSlash(name))
		if err := r.writeRule(ctx, target, fields[2]); err != nil {
			return err
		}
	}
	return nil
}

func (r *Recorder) writeRule(ctx context.Context, target, blob string) error {
	content, err := r.git(ctx, nil, "cat-file", "blob", blob)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return err
	}
	return os.WriteFile(target, content, 0o600)
}

type command struct {
	stdin  io.Reader
	stdout io.Writer
	args   []string
}

func (r *Recorder) git(ctx context.Context, stdin []byte, args ...string) ([]byte, error) {
	var out bytes.Buffer
	err := r.run(ctx, command{stdin: bytes.NewReader(stdin), stdout: &out, args: args})
	return out.Bytes(), err
}

func (r *Recorder) run(ctx context.Context, c command) error {
	args := append([]string{
		"-c", "core.excludesFile=" + os.DevNull,
		"-c", "core.attributesFile=" + os.DevNull,
		"-c", "core.quotePath=true",
	}, c.args...)
	cmd := exec.CommandContext(ctx, "git", args...) // #nosec G204 -- fixed git subcommands.
	cmd.Dir = r.dir
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(v string) bool {
		return strings.HasPrefix(v, "GIT_")
	}), "GIT_DIR="+r.repo(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull)
	var stderr limited
	stderr.max = 4 << 10
	cmd.Stdin, cmd.Stdout, cmd.Stderr = c.stdin, c.stdout, &stderr
	if err := cmd.Run(); err != nil {
		detail := strings.TrimSpace(stderr.String())
		return fmt.Errorf("compare workspace with git: %w: %s", err, detail)
	}
	return nil
}

type limited struct {
	bytes.Buffer
	max  int
	over bool
}

func (l *limited) Write(p []byte) (int, error) {
	if len(p) > l.max-l.Len() {
		l.over = true
		_, _ = l.Buffer.Write(p[:max(l.max-l.Len(), 0)])
		return len(p), nil
	}
	return l.Buffer.Write(p)
}
