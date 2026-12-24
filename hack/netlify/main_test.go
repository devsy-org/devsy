package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/suite"
)

const (
	restoreCmd  = "restore"
	deploysPath = "/sites/s1/deploys"
)

type restoreSuite struct {
	suite.Suite
	deploys  string
	restored []string
	out      bytes.Buffer
	server   *httptest.Server
}

func TestRestoreSuite(t *testing.T) { suite.Run(t, new(restoreSuite)) }

func (s *restoreSuite) SetupTest() {
	s.restored = nil
	s.out.Reset()
	s.server = httptest.NewServer(http.HandlerFunc(s.serve))
	s.T().Cleanup(s.server.Close)
}

func (s *restoreSuite) TestPicksTheLastDeployNetlifyBuilt() {
	s.deploys = `[{"id":"a","state":"ready","deploy_source":"cli"},` +
		`{"id":"b","state":"error","deploy_source":"git"},` +
		`{"id":"c","state":"ready","deploy_source":"git"}]`
	s.Require().NoError(s.restorer().run(context.Background(), []string{restoreCmd}))
	s.Equal([]string{deploysPath + "/c/restore"}, s.restored)
	s.Contains(s.out.String(), "is back online")
}

func (s *restoreSuite) TestRestoresTheNamedDeploy() {
	args := []string{restoreCmd, "--deploy-id=z"}
	s.Require().NoError(s.restorer().run(context.Background(), args))
	s.Equal([]string{deploysPath + "/z/restore"}, s.restored)
}

func (s *restoreSuite) TestFailsWithoutAGoodDeploy() {
	s.deploys = `[{"id":"a","state":"ready","deploy_source":"cli"}]`
	err := s.restorer().run(context.Background(), []string{restoreCmd})
	s.Require().ErrorIs(err, errNoDeploy)
	s.Empty(s.restored)
}

func (s *restoreSuite) TestReportsARejectedToken() {
	r := s.restorer()
	r.token = "wrong"
	err := r.run(context.Background(), []string{restoreCmd, "--deploy-id=z"})
	s.ErrorIs(err, errStatus)
}

func (s *restoreSuite) TestNeedsCredentials() {
	r := s.restorer()
	r.siteID = ""
	s.ErrorIs(r.run(context.Background(), []string{restoreCmd}), errMissing)
}

func (s *restoreSuite) serve(w http.ResponseWriter, req *http.Request) {
	if req.URL.Path == "/" {
		return
	}
	if req.Header.Get("Authorization") != "Bearer t" {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	if req.Method == http.MethodPost {
		s.restored = append(s.restored, req.URL.Path)
		return
	}
	_, _ = w.Write([]byte(s.deploys))
}

func (s *restoreSuite) restorer() restorer {
	return restorer{
		client: s.server.Client(),
		api:    s.server.URL,
		site:   s.server.URL,
		token:  "t",
		siteID: "s1",
		out:    &s.out,
	}
}
