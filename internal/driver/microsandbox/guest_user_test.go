package microsandbox

import "testing"

func TestRootReachesTheGuestAsItsNumber(t *testing.T) {
	for user, want := range map[string]string{rootUser: "0", testUser: testUser, "1000:1000": "1000:1000"} {
		if got := guestUser(user); got != want {
			t.Errorf("guestUser(%q) = %q, want %q", user, got, want)
		}
	}
}
