package devsy

import (
	"archive/tar"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

const (
	fakeDir   = "FAKE_DEVSY_DIR"
	fakeCalls = "calls"
	noop      = "true"
)

type fakeReply struct {
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
	Exit   int    `json:"exit"`
}

func TestMain(m *testing.M) {
	dir := os.Getenv(fakeDir)
	if dir == "" {
		os.Exit(m.Run())
	}
	reply, err := answer(dir, os.Args[1:])
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		os.Exit(2)
	}
	_, _ = fmt.Fprint(os.Stdout, reply.Stdout)
	_, _ = fmt.Fprint(os.Stderr, reply.Stderr)
	os.Exit(reply.Exit)
}

func answer(dir string, args []string) (fakeReply, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return fakeReply{}, err
	}
	defer func() { _ = root.Close() }()
	calls, err := root.ReadFile(fakeCalls)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fakeReply{}, err
	}
	if err := record(root, calls, args); err != nil {
		return fakeReply{}, err
	}
	return nthReply(root, bytes.Count(calls, []byte("\n")), args)
}

func record(root *os.Root, calls []byte, args []string) error {
	line, err := json.Marshal(args)
	if err != nil {
		return err
	}
	return root.WriteFile(fakeCalls, append(calls, append(line, '\n')...), 0o600)
}

func nthReply(root *os.Root, index int, args []string) (fakeReply, error) {
	data, err := root.ReadFile("replies.json")
	if err != nil {
		return fakeReply{}, err
	}
	var replies []fakeReply
	if err := json.Unmarshal(data, &replies); err != nil {
		return fakeReply{}, err
	}
	if index >= len(replies) {
		return fakeReply{}, fmt.Errorf("unexpected call %q", args)
	}
	return replies[index], nil
}

func newScript(t *testing.T, replies []fakeReply) string {
	t.Helper()
	dir := t.TempDir()
	data, err := json.Marshal(replies)
	check(t, err)
	check(t, os.WriteFile(filepath.Join(dir, "replies.json"), data, 0o600))
	return dir
}

func TestUnpackStaysInsideTheDestination(t *testing.T) {
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	header := &tar.Header{Name: "../escape", Typeflag: tar.TypeReg, Mode: 0o600, Size: 1}
	if err := errors.Join(
		writer.WriteHeader(header),
		second(writer.Write([]byte("x"))),
		writer.Close(),
	); err != nil {
		t.Fatal(err)
	}
	if err := unpack(&archive, t.TempDir()+"/out"); err == nil {
		t.Fatal("expected the path to be refused")
	}
}

func second(_ int, err error) error { return err }

func TestUnpackSkipsGitFolders(t *testing.T) {
	var archive bytes.Buffer
	writer := tar.NewWriter(&archive)
	for _, name := range []string{".git/config", "a/.GIT/hooks/pre-commit", ".git./config", "kept"} {
		header := &tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o700, Size: 1}
		if err := errors.Join(
			writer.WriteHeader(header),
			second(writer.Write([]byte("x"))),
		); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := unpack(&archive, dir); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 1 || entries[0].Name() != "kept" {
		t.Fatalf("entries = %v, %v", entries, err)
	}
}
