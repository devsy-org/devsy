package envelope

import (
	"encoding/json"
	"io/fs"
	"os"
	"path"
	"regexp"
	"testing"
)

const maxSessionIDLength = 45

var (
	poolSessionID = regexp.MustCompile(`^p-[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?-[a-z2-7]{10}$`)
	oldSessionID  = regexp.MustCompile(`"s_[0-9A-Z]{26}"`)
)

// The fixtures carry the session ID format the pool issues. The schema does
// not pin the pattern, so this test is the only check on the fixtures.
func TestFixtureSessionIDsUseThePoolFormat(t *testing.T) {
	t.Parallel()
	fixtures := os.DirFS(path.Join("..", "fixtures"))
	seen := 0
	err := fs.WalkDir(fixtures, ".", func(name string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || path.Ext(name) != ".json" {
			return err
		}
		raw, err := fs.ReadFile(fixtures, name)
		if err == nil && checkFixtureSession(t, name, raw) {
			seen++
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if seen == 0 {
		t.Fatal("no fixture carries a session")
	}
}

// checkFixtureSession reports whether the fixture carries a session.
func checkFixtureSession(t *testing.T, name string, raw []byte) bool {
	t.Helper()
	if oldSessionID.Match(raw) {
		t.Errorf("%s: holds a session ID in the old s_ form", name)
	}
	var record struct {
		Session *string `json:"session"`
	}
	if json.Unmarshal(raw, &record) != nil || record.Session == nil {
		return false
	}
	if id := *record.Session; !poolSessionID.MatchString(id) || len(id) > maxSessionIDLength {
		t.Errorf("%s: session %q is not a pool session ID", name, id)
	}
	return true
}
