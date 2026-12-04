package command

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/logging/redact"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	foldedToken       = "synthetic-folded-token"
	foldedPublic      = "public detail"
	foldedChildEnv    = "DEVSY_TEST_FOLDED_CHILD"
	foldedChildStdout = "DEVSY_TEST_FOLDED_STDOUT"
	foldedChildStderr = "DEVSY_TEST_FOLDED_STDERR"
	foldedChildArg    = "-test.run=^TestFoldedAuthorizationChild$"
	largeChildStdout  = "DEVSY_TEST_LARGE_STDOUT"
	largeChildStderr  = "DEVSY_TEST_LARGE_STDERR"
	largeChildFixture = "synthetic-oversized-stdout"
)

var foldedJSONString = "\"Authorization:\"\n Bearer " + foldedToken + "\n\n" + foldedPublic

type foldedCause struct {
	text string
	exit *exec.ExitError
}

func (e *foldedCause) Error() string { return e.text }

func (e *foldedCause) Unwrap() error { return e.exit }

func TestFoldedAuthorizationChild(t *testing.T) {
	if os.Getenv(foldedChildEnv) == "" {
		t.Skip("helper process")
	}
	stdout := os.Getenv(foldedChildStdout)
	if os.Getenv(largeChildStdout) == "1" {
		stdout = strings.Repeat("a", 4<<20) + largeChildFixture
	}
	_, _ = fmt.Fprint(os.Stdout, stdout)
	stderr := os.Getenv(foldedChildStderr)
	if os.Getenv(largeChildStderr) == "1" {
		stderr += strings.Repeat("ordinary stderr\n", maxCommandDiagnosticBytes/8)
	}
	_, _ = fmt.Fprint(os.Stderr, stderr)
	os.Exit(3)
}

func TestOutputOmitsOversizedFailureStdout(t *testing.T) {
	cmd := foldedChild(t, "", "public stderr")
	cmd.Env = append(cmd.Env, largeChildStdout+"=1")
	stdout, err := Output(cmd, IncludeFailureStdout)
	require.Error(t, err)
	assert.True(t, strings.HasSuffix(string(stdout), largeChildFixture))
	assert.Contains(t, err.Error(), omittedCommandDiagnostic)
	assert.Contains(t, err.Error(), "exit status 3")
	assert.NotContains(t, err.Error(), "public stderr")
	assert.NotContains(t, err.Error(), largeChildFixture)
}

func TestOutputKeepsStdoutAndCauseWhenStderrOverflows(t *testing.T) {
	const stdout = "public stdout"
	const fixture = "synthetic-stderr-value"
	const stdoutFixture = "synthetic-stdout-value"
	cmd := foldedChild(t, stdout+"\nCookie: "+stdoutFixture+"\n", "Cookie: "+fixture+"\n")
	cmd.Env = append(cmd.Env, largeChildStderr+"=1")

	_, err := Output(cmd, IncludeFailureStdout)
	require.Error(t, err)
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit)
	assert.Contains(t, err.Error(), exit.Error())
	assert.Contains(t, err.Error(), stdout)
	assert.Contains(t, err.Error(), omittedCommandDiagnostic)
	assert.NotContains(t, err.Error(), fixture)
	assert.NotContains(t, err.Error(), stdoutFixture)
}

func TestOutputMasksOversizedStructuredLineWhenStderrOverflows(t *testing.T) {
	const head, tail = `{"status":"`, `"}`
	const suffix = "\n" + omittedCommandDiagnostic + "\nexit status 3"
	const omissionStreamLimit = 16 << 10
	for _, delta := range []int{-1, 0, 1} {
		size := omissionStreamLimit + delta - len(head+tail)
		stdout := head + strings.Repeat("a", size) + tail
		cmd := foldedChild(t, stdout, "Cookie: "+foldedToken+"\n")
		cmd.Env = append(cmd.Env, largeChildStderr+"=1")
		_, err := Output(cmd, IncludeFailureStdout)
		require.Error(t, err)
		got := err.Error()
		want := stdout + suffix
		if delta > 0 {
			want = "***" + suffix
		}
		assert.Equal(t, len(want), len(got), "delta %d", delta)
		assert.True(t, got == want, "composition mismatch at delta %d", delta)
		assert.NotContains(t, got, foldedToken)
	}
}

func TestOutputMasksMultilineJSONAfterOversizedOpeningLine(t *testing.T) {
	const fixture = "synthetic-multiline-credential"
	padding := strings.Repeat("a", 16<<10)
	for _, record := range []string{
		`{"status":"` + padding + `","Cookie":[` + "\n\"" + fixture + "\"\n]}\n",
		"{\r\n" + `"Cookie":["` + padding + "\",\r\n\"" + fixture + "\"\r\n]}\r\n",
	} {
		assertOutputMasksOmittedFrame(t, record, fixture)
	}
}

func TestOmissionDoesNotReparseAnOpeningLineRewrittenByTheStream(t *testing.T) {
	const registered = "{\"context\":\"synthetic registered start\nend of registered context"
	const canary = "synthetic-omission-continuation"
	stdout := []byte(
		"public before\n" + registered + `", "Cookie":[` + "\n\"" + canary + "\"\n]}\n",
	)
	cause := &exec.ExitError{Stderr: make([]byte, maxCommandDiagnosticBytes+1)}
	err := WrapCommandErrorWithEnvironment(stdout, cause, []string{"TEST_TOKEN=" + registered})
	require.ErrorIs(t, err, cause)
	assert.Contains(t, err.Error(), "public before")
	assert.NotContains(t, err.Error(), canary)
}

func TestCommandKeepsTypedExitStatusAfterMaskingTheTail(t *testing.T) {
	const canary = "synthetic-typed-exit-credential"
	cmd := foldedChild(t, "", "")
	exit := cmd.Run()
	var process *exec.ExitError
	require.ErrorAs(t, exit, &process)
	cause := &foldedCause{text: " Bearer " + canary, exit: process}
	err := WrapCommandErrorWithEnvironment(
		[]byte(`note {"state":"ok"}`+"\nAuthorization:"),
		cause,
		nil,
	)
	require.ErrorIs(t, err, cause)
	require.ErrorAs(t, err, &process)
	assert.Contains(t, err.Error(), process.Error())
	assert.NotContains(t, err.Error(), canary)
}

func assertOutputMasksOmittedFrame(t *testing.T, record, fixture string) {
	t.Helper()
	stdout := "public prefix\n" + record
	cmd := foldedChild(t, stdout, "public stderr")
	cmd.Env = append(cmd.Env, largeChildStderr+"=1")
	raw, err := Output(cmd, IncludeFailureStdout)
	require.Error(t, err)
	assert.True(t, strings.Contains(string(raw), fixture))
	assert.True(t, strings.Contains(err.Error(), omittedCommandDiagnostic))
	assert.True(t, strings.Contains(err.Error(), "exit status 3"))
	assert.False(t, strings.Contains(err.Error(), fixture), "credential survived omission")
}

func BenchmarkCommandOmissionFraming(b *testing.B) {
	const start = "public prefix\n" + `{"status":"`
	const tail = `","Cookie":[` + "\n\"synthetic-benchmark-value\"\n]}\n"
	cause := &exec.ExitError{Stderr: make([]byte, maxCommandDiagnosticBytes+1)}
	for _, size := range []struct {
		name  string
		bytes int
	}{
		{"BelowStreamLimit", (16 << 10) - len(start) - len(tail)},
		{"AtCaptureLimit", maxCommandDiagnosticBytes - len(start) - len(tail)},
	} {
		b.Run(size.name, func(b *testing.B) {
			output := []byte(start + strings.Repeat("a", size.bytes) + tail)
			b.SetBytes(int64(len(output)))
			b.ReportAllocs()
			for b.Loop() {
				_ = WrapCommandErrorWithEnvironment(output, cause, nil).Error()
			}
		})
	}
}

func TestWrapCommandErrorMasksContinuationAfterAllowanceExhaustion(t *testing.T) {
	const fixture = "synthetic-continuation-after-allowance"
	escaped := strings.Repeat(`\u0061`, 180)
	stdout := []byte("public prefix\n" + `{"state":"` + escaped + "\"}\nAuthorization:")
	cause := &exec.ExitError{Stderr: []byte(" Bearer " + fixture)}
	err := WrapCommandErrorWithEnvironment(stdout, cause, nil)
	require.ErrorIs(t, err, cause)
	assert.False(
		t,
		strings.Contains(err.Error(), fixture),
		"credential survived allowance exhaustion",
	)
}

func TestWrapCommandErrorMasksFoldAfterOmittedStdout(t *testing.T) {
	stdout := []byte(strings.Repeat("a", maxCommandDiagnosticBytes) + "\nAuthorization:")
	exit := &exec.ExitError{Stderr: []byte(" Bearer " + foldedToken)}
	wrapped := WrapCommandErrorWithEnvironment(stdout, exit, nil)
	require.ErrorIs(t, wrapped, exit)
	assert.Contains(t, wrapped.Error(), omittedCommandDiagnostic)
	assert.NotContains(t, wrapped.Error(), foldedToken)
}

func TestWrapCommandErrorDoesNotEmitRegisteredPrefixBeforeOmittedStderr(t *testing.T) {
	const head = "synthetic-first-registered-part"
	const tail = "synthetic-second-registered-part"
	stdout := []byte("public summary\n" + head)
	stderr := []byte(tail + "\n" + strings.Repeat("a", maxCommandDiagnosticBytes))
	cause := &exec.ExitError{Stderr: stderr}
	env := []string{"FIXTURE_TOKEN=" + head + "\n" + tail}
	wrapped := WrapCommandErrorWithEnvironment(stdout, cause, env)
	require.ErrorIs(t, wrapped, cause)
	assert.Contains(t, wrapped.Error(), "public summary")
	assert.Contains(t, wrapped.Error(), omittedCommandDiagnostic)
	assert.NotContains(t, wrapped.Error(), head)
	assert.NotContains(t, wrapped.Error(), tail)
}

func TestCommandDiagnosticsDoNotEmitPrefixBeforeOmittedCause(t *testing.T) {
	const head = "synthetic-cause-first-part"
	const tail = "synthetic-cause-second-part"
	output := "public summary\n" + head
	cause := errors.New(tail + "\n" + strings.Repeat("a", maxCommandDiagnosticBytes))
	env := []string{"FIXTURE_TOKEN=" + head + "\n" + tail}
	for _, wrapped := range []error{
		WrapCommandErrorWithEnvironment([]byte(output), cause, env),
		WrapCombinedOutputError(output, cause, env),
	} {
		require.ErrorIs(t, wrapped, cause)
		assert.Contains(t, wrapped.Error(), "public summary")
		assert.Contains(t, wrapped.Error(), omittedCommandDiagnostic)
		assert.NotContains(t, wrapped.Error(), head)
	}
}

func foldedChild(t *testing.T, stdout, stderr string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], foldedChildArg) //nolint:gosec // re-executes this test binary
	cmd.Env = append(
		os.Environ(),
		foldedChildEnv+"=1",
		foldedChildStdout+"="+stdout,
		foldedChildStderr+"="+stderr,
	)
	return cmd
}

func TestWrapCommandErrorMasksFoldedAuthorizationAfterJSONString(t *testing.T) {
	cause := errors.New("fixture failure")
	wrapped := WrapCommandErrorWithEnvironment([]byte(foldedJSONString), cause, nil)
	require.ErrorIs(t, wrapped, cause)
	assert.NotContains(t, wrapped.Error(), foldedToken)
	assert.Contains(t, wrapped.Error(), foldedPublic)
}

func TestWrapCommandErrorMasksFoldedAuthorizationInEveryComponent(t *testing.T) {
	cases := map[string]error{
		"stderr": &exec.ExitError{Stderr: []byte(foldedJSONString)},
		"cause":  errors.New(foldedJSONString),
	}
	for name, cause := range cases {
		t.Run(name, func(t *testing.T) {
			wrapped := WrapCommandErrorWithEnvironment(nil, cause, nil)
			assert.NotContains(t, wrapped.Error(), foldedToken)
			assert.Contains(t, wrapped.Error(), foldedPublic)
		})
	}
}

func TestOutputMasksFoldedAuthorizationAfterJSONString(t *testing.T) {
	for name, streams := range map[string][2]string{
		"stderr": {"", foldedJSONString},
		"stdout": {foldedJSONString, ""},
		"split":  {"\"Authorization:\"", " Bearer " + foldedToken + "\n\n" + foldedPublic},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := Output(foldedChild(t, streams[0], streams[1]), IncludeFailureStdout)
			require.Error(t, err)
			assert.NotContains(t, err.Error(), foldedToken)
			assert.Contains(t, err.Error(), foldedPublic)
		})
	}
}

func TestTaskkillDiagnosticMasksFoldedAuthorizationAfterJSONString(t *testing.T) {
	err := formatTaskkillDiagnostic(43, errors.New("fixture failure"), []byte(foldedJSONString))
	assert.NotContains(t, err.Error(), foldedToken)
	assert.Contains(t, err.Error(), foldedPublic)
}

func TestFoldedAuthorizationSplitsMatchTheDiagnosticStream(t *testing.T) {
	lines := []string{
		`"Authorization:"`, `{"a":"Authorization:"}`, `Authorization:`,
		" Bearer " + foldedToken, ``, `public`, `"Authorization: Bearer"`,
		`  {"k":"` + foldedToken + `"}`,
	}
	var checked int
	var walk func(prefix []string)
	walk = func(prefix []string) {
		if len(prefix) > 0 {
			checked += checkFoldedSplits(t, prefix)
		}
		if len(prefix) == 3 {
			return
		}
		for _, line := range lines {
			walk(append(append([]string{}, prefix...), line))
		}
	}
	walk(nil)
	assert.Positive(t, checked)
}

func checkFoldedSplits(t *testing.T, parts []string) int {
	t.Helper()
	checked := 0
	for i := 0; i <= len(parts); i++ {
		for j := i; j <= len(parts); j++ {
			stdout := strings.Join(parts[:i], "\n")
			stderr := strings.Join(parts[i:j], "\n")
			cause := strings.Join(parts[j:], "\n")
			joined := foldedJoin(stdout, stderr, cause)
			if !strings.Contains(joined, foldedToken) {
				continue
			}
			stream := redact.NewDiagnosticStream(redact.New(redact.Options{}))
			if strings.Contains(stream.RedactChunk(joined)+stream.Flush(), foldedToken) {
				continue
			}
			checked++
			failure := errors.New(cause)
			if stderr != "" {
				failure = &foldedCause{text: cause, exit: &exec.ExitError{Stderr: []byte(stderr)}}
			}
			wrapped := WrapCommandErrorWithEnvironment([]byte(stdout), failure, nil)
			if strings.Contains(wrapped.Error(), foldedToken) {
				t.Fatalf("token visible for stdout=%q stderr=%q cause=%q", stdout, stderr, cause)
			}
		}
	}
	return checked
}

func foldedJoin(stdout, stderr, cause string) string {
	joined := ""
	if stdout != "" {
		joined += stdout + "\n"
	}
	if stderr != "" {
		joined += stderr + "\n"
	}
	return joined + cause
}
