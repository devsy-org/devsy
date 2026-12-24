package devsy

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	fakeStdout = "FAKE_DEVSY_STDOUT"
	fakeStderr = "FAKE_DEVSY_STDERR"
	fakeExit   = "FAKE_DEVSY_EXIT"
	fakeArgs   = "FAKE_DEVSY_ARGS"
	noop       = "true"
)

func TestMain(m *testing.M) {
	code, faking := os.LookupEnv(fakeExit)
	if !faking {
		os.Exit(m.Run())
	}
	if path := os.Getenv(fakeArgs); path != "" {
		data, _ := json.Marshal(os.Args[1:])
		_ = os.WriteFile(path, data, 0o600) //nolint:gosec // test helper process
	}
	_, _ = fmt.Fprint(os.Stdout, os.Getenv(fakeStdout))
	_, _ = fmt.Fprint(os.Stderr, os.Getenv(fakeStderr))
	status, _ := strconv.Atoi(code)
	os.Exit(status)
}

type fake struct {
	stdout, stderr string
	exit           int
	argsFile       string
	share          bool
}

func (f fake) client(t *testing.T) *Client {
	t.Helper()
	client, err := New(Options{
		Binary:               os.Args[0],
		ShareHostCredentials: f.share,
		Env: append(os.Environ(),
			fakeStdout+"="+f.stdout,
			fakeStderr+"="+f.stderr,
			fakeExit+"="+strconv.Itoa(f.exit),
			fakeArgs+"="+f.argsFile,
		),
	})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func (f fake) args(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile(f.argsFile)
	if err != nil {
		t.Fatal(err)
	}
	var args []string
	if err := json.Unmarshal(data, &args); err != nil {
		t.Fatal(err)
	}
	return args
}

func errorLine(code, message string) string {
	return fmt.Sprintf(
		`{"kind":"error","outcome":"error","code":%q,"message":%q}`+"\n",
		code,
		message,
	)
}

func TestExecReportsTheCommandStatusAndCleanStderr(t *testing.T) {
	var stderr bytes.Buffer
	client := fake{
		exit:   7,
		stderr: "partial" + errorLine("UNKNOWN", "SSH command failed with exit code 7"),
	}.client(t)

	err := client.Exec(
		context.Background(),
		"ws",
		Command{Args: []string{"false"}, Stderr: &stderr},
	)

	var exit *ExitError
	if !errors.As(err, &exit) || exit.Code != 7 {
		t.Fatalf("got %v", err)
	}
	if stderr.String() != "partial" {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestExecKeepsOutputThatLooksLikeAnEnvelope(t *testing.T) {
	var stderr bytes.Buffer
	text := `{"kind":"other"}` + "\n" + `tail {"ki`
	client := fake{stderr: text}.client(t)

	if err := client.Exec(
		context.Background(),
		"ws",
		Command{Args: []string{noop}, Stderr: &stderr},
	); err != nil {
		t.Fatal(err)
	}
	if stderr.String() != text {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestFailuresMapToSentinels(t *testing.T) {
	for code, want := range map[string]error{
		CodeWorkspaceNotFound:   ErrNotFound,
		CodeWorkspaceNotRunning: ErrNotRunning,
	} {
		client := fake{exit: 1, stderr: errorLine(code, "nope")}.client(t)
		if err := client.Stop(context.Background(), "ws"); !errors.Is(err, want) {
			t.Fatalf("%s: got %v", code, err)
		}
	}
}

func TestOldCLIFailsClosed(t *testing.T) {
	client := fake{
		exit:   1,
		stderr: errorLine("UNKNOWN", "unknown flag: --no-host-credentials"),
	}.client(t)

	if err := client.Stop(context.Background(), "ws"); !errors.Is(err, ErrCLITooOld) {
		t.Fatalf("got %v", err)
	}
}

func TestHostCredentialsStayHomeUnlessShared(t *testing.T) {
	for _, share := range []bool{false, true} {
		f := fake{share: share, argsFile: t.TempDir() + "/args"}
		client := f.client(t)
		if err := client.Exec(
			context.Background(),
			"ws",
			Command{Args: []string{noop}},
		); err != nil {
			t.Fatal(err)
		}
		args := f.args(t)
		if !slices.Contains(args, "--no-host-credentials="+strconv.FormatBool(!share)) {
			t.Fatalf("share=%v args=%q", share, args)
		}
		for _, flag := range []string{"--no-host-credentials=true", "--agent-forwarding=false", "--start-services=false"} {
			if slices.Contains(args, flag) == share {
				t.Fatalf("share=%v args=%q", share, args)
			}
		}
	}
}

func TestCommandsAreQuotedForTheRemoteShell(t *testing.T) {
	script, err := Command{
		Args: []string{"echo", "it's $HOME; rm"},
		Dir:  "/a b",
		Env:  map[string]string{"K": "v w"},
	}.script()
	if err != nil {
		t.Fatal(err)
	}
	want := `cd -- '/a b' && exec env 'K=v w' 'echo' 'it'\''s $HOME; rm'`
	if script != want {
		t.Fatalf("script = %s", script)
	}
	if _, err := (Command{Args: []string{"x"}, Env: map[string]string{"A B": ""}}).script(); err == nil {
		t.Fatal("expected an invalid name error")
	}
}

func TestNamesCannotBecomeFlags(t *testing.T) {
	client := fake{}.client(t)
	for _, name := range []string{"", "--force", "a b", "../x"} {
		if err := client.Delete(context.Background(), name, DeleteOptions{}); err == nil ||
			!strings.Contains(err.Error(), "invalid workspace name") {
			t.Fatalf("%q: got %v", name, err)
		}
	}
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
