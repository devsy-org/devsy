package dependencies

import (
	"net"
	"path/filepath"
	"sync/atomic"
)

// Survey never reads these endpoint values, so this test only fails if code
// starts to dial a configured value. The import allow-list in the package guard is
// the real check against any network use.
func (s *surveySuite) TestEndpointOptionsNeverOpenAConnection() {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	s.Require().NoError(err)
	var accepted atomic.Int32
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}
			accepted.Add(1)
			_ = connection.Close()
		}
	}()
	endpoint := "tcp://" + listener.Addr().String()
	path := s.executable("tools/docker")
	for _, provider := range []string{toolDocker, surveyTestPodman, surveyTestKubernetes} {
		request := s.request(provider, filepath.Dir(path))
		request.Options[surveyTestEndpointOption] = SurveyOption{
			Value: endpoint, UserProvided: true,
		}
		request.Options["KUBERNETES_CONFIG"] = SurveyOption{Value: listener.Addr().String()}
		request.Options["KUBECONFIG"] = SurveyOption{Value: endpoint}
		s.survey(request)
	}

	s.Require().NoError(listener.Close())
	<-done

	s.Zero(accepted.Load())
}
