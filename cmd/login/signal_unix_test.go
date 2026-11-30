//go:build !windows

package login

import (
	"net/http"
	"os"
	"syscall"
	"time"
)

func (s *LoginSuite) TestSignalWhileListingOrgsSavesNothingAndEndsTheNewSession() {
	s.gateway.onOrgs = func(r *http.Request) {
		_ = syscall.Kill(os.Getpid(), syscall.SIGINT)
		select {
		case <-r.Context().Done():
		case <-time.After(5 * time.Second):
		}
	}

	err := s.run()

	s.Require().Error(err)
	s.Empty(s.store.saved)
	s.Equal([]string{"Bearer " + probeSession}, s.gateway.logoutTokens)
	s.requireNoSecrets(err)
}
