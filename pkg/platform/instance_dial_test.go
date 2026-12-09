package platform

import (
	"crypto/tls"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	managementv1 "github.com/devsy-org/api/pkg/apis/management/v1"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/platform/client"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"k8s.io/client-go/rest"
)

// restOnlyClient implements only the client methods DialInstance calls.
type restOnlyClient struct {
	client.Client
	rest *rest.Config
}

func (c restOnlyClient) ManagementConfig() (*rest.Config, error) { return c.rest, nil }

func TestDialInstanceVerifiesCertificate(t *testing.T) {
	var hits atomic.Int32
	upgrader := websocket.Upgrader{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		conn, err := upgrader.Upgrade(w, r, nil)
		if err == nil {
			_ = conn.Close()
		}
	}))
	defer server.Close()
	workspace := &managementv1.DevsyWorkspaceInstance{}
	workspace.Namespace, workspace.Name = "ns", "ws"
	dial := func(restInsecure bool) (*websocket.Conn, error) {
		restConfig := &rest.Config{Host: server.URL, BearerToken: "token"}
		restConfig.Insecure = restInsecure
		return DialInstance(restOnlyClient{rest: restConfig}, workspace, "ssh", nil)
	}

	t.Run("rejects an untrusted certificate by default", func(t *testing.T) {
		t.Setenv(config.EnvInsecureTLS, "")

		_, err := dial(false)

		var certErr *tls.CertificateVerificationError
		require.True(t, errors.As(err, &certErr), "got %v", err)
		assert.Zero(t, hits.Load(), "bearer token was sent to an untrusted server")
	})

	t.Run("accepts it when the login was insecure", func(t *testing.T) {
		conn, err := dial(true)

		require.NoError(t, err)
		_ = conn.Close()
		assert.EqualValues(t, 1, hits.Load())
	})

	t.Run("accepts it with DEVSY_INSECURE_TLS", func(t *testing.T) {
		t.Setenv(config.EnvInsecureTLS, "true")

		conn, err := dial(false)

		require.NoError(t, err)
		_ = conn.Close()
	})
}
