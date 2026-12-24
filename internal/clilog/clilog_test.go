package clilog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const secretValue = "s3cr3t-value-123456"

func read(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestRecordFailureRedactsSecrets(t *testing.T) {
	dir := t.TempDir()
	New(dir).RecordFailure(Failure{
		Command: "devsy workspace up",
		Code:    "UNKNOWN",
		Message: "clone https://user:" + secretValue + "@example.invalid/a.git: token=" +
			secretValue + " env " + secretValue,
	}, []string{"MY_API_TOKEN=" + secretValue})

	got := read(t, filepath.Join(Dir(dir), FileName))
	if strings.Contains(got, secretValue) {
		t.Fatalf("secret written to the log: %s", got)
	}
	for _, want := range []string{`"command":"devsy workspace up"`, `"level":"error"`} {
		if !strings.Contains(got, want) {
			t.Errorf("log %q lacks %q", got, want)
		}
	}
}

func TestWriteRotatesAtTheSizeLimit(t *testing.T) {
	dir := t.TempDir()
	file := New(dir)
	file.maxSize = 10

	for _, line := range []string{"first...\n", "second..\n", "third...\n"} {
		if _, err := file.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}

	if got := read(t, filepath.Join(Dir(dir), FileName)); got != "third...\n" {
		t.Errorf("current file = %q", got)
	}
	if got := read(t, filepath.Join(Dir(dir), RotatedName)); got != "second..\n" {
		t.Errorf("rotated file = %q", got)
	}
}

func TestNothingIsWrittenBeforeTheDataDirectoryExists(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "absent")
	New(dir).RecordFailure(Failure{Command: "devsy pool up", Message: "refused"}, nil)

	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("data directory was created: %v", err)
	}
}
