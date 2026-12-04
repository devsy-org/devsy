package credentials

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/devsy-org/devsy/pkg/agent/tunnel"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	grpcstatus "google.golang.org/grpc/status"
)

const DefaultPort = "12049"

const statusField = "status"

type CredentialsClient interface {
	GitCredentials(
		ctx context.Context, in *tunnel.Message, opts ...grpc.CallOption,
	) (*tunnel.Message, error)
	DockerCredentials(
		ctx context.Context, in *tunnel.Message, opts ...grpc.CallOption,
	) (*tunnel.Message, error)
	GitSSHSignature(
		ctx context.Context, in *tunnel.Message, opts ...grpc.CallOption,
	) (*tunnel.Message, error)
	GPGPublicKeys(
		ctx context.Context, in *tunnel.Message, opts ...grpc.CallOption,
	) (*tunnel.Message, error)
	DevsyConfig(
		ctx context.Context, in *tunnel.Message, opts ...grpc.CallOption,
	) (*tunnel.Message, error)
}

var _ CredentialsClient = tunnel.TunnelClient(nil)

func RunCredentialsServer(
	ctx context.Context,
	port int,
	client CredentialsClient,
	owner string,
) error {
	ln, err := net.Listen("tcp", net.JoinHostPort("localhost", strconv.Itoa(port)))
	if err != nil {
		return fmt.Errorf("listen on port %d: %w", port, err)
	}
	return RunCredentialsServerWithListener(ctx, ln, client, owner)
}

// RunCredentialsServerWithListener is like RunCredentialsServer, but takes an
// already-bound listener. Use this when the caller must hold the port
// exclusively (via net.Listen) from before startup through to serving, so no
// other process can bind the same port in between.
func RunCredentialsServerWithListener(
	ctx context.Context,
	ln net.Listener,
	client CredentialsClient,
	owner string,
) error {
	return runCredentialsServer(ctx, ln, client, Readiness{Owner: owner})
}

func RunPreparedCredentialsServer(
	ctx context.Context,
	ln net.Listener,
	client CredentialsClient,
	status Readiness,
) error {
	return runCredentialsServer(ctx, ln, client, status)
}

func runCredentialsServer(
	ctx context.Context,
	ln net.Listener,
	client CredentialsClient,
	status Readiness,
) error {
	srv := &http.Server{
		Handler:           newPreparedHandler(client, status.Owner, status),
		BaseContext:       func(net.Listener) context.Context { return ctx },
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	errChan := make(chan error, 1)
	go func() {
		log.Debugf("credentials server started: addr=%v", ln.Addr())
		if err := srv.Serve(ln); err != http.ErrServerClosed {
			errChan <- err // unexpected error, not a graceful shutdown
		} else {
			errChan <- nil // graceful shutdown, no error
		}
	}()

	select {
	case err := <-errChan:
		return err
	case <-ctx.Done():
		_ = srv.Close()
		return nil
	}
}

type credentialsHandlerFunc func(
	context.Context, http.ResponseWriter, *http.Request, CredentialsClient,
) error

// ownerPath reports the owner a losing session's port claim collided with.
const ownerPath = "/owner"

// newCredentialsHandler returns an http.Handler that routes requests to the
// appropriate handler function, which calls the CredentialsClient to get the
// credentials and writes them to the response.
//
// Root is a readiness probe (see waitForServer); it must return 200 so the
// server is detected as up. Unknown paths still 404 below.
func newCredentialsHandler(
	client CredentialsClient,
	owner string,
) http.Handler {
	return newPreparedHandler(client, owner, Readiness{})
}

func newPreparedHandler(
	client CredentialsClient,
	owner string,
	status Readiness,
) http.Handler {
	routes := map[string]credentialsHandlerFunc{
		"/ready": func(_ context.Context, w http.ResponseWriter, r *http.Request, client CredentialsClient) error {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			if r.Method != http.MethodGet {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return nil
			}
			if err := probeTransport(r.Context(), client); err != nil {
				w.WriteHeader(http.StatusServiceUnavailable)
				return nil
			}
			return json.NewEncoder(w).Encode(status)
		},
		"/": func(_ context.Context, writer http.ResponseWriter, _ *http.Request, _ CredentialsClient) error {
			writer.WriteHeader(http.StatusOK)
			return nil
		},
		ownerPath: func(_ context.Context, writer http.ResponseWriter, _ *http.Request, _ CredentialsClient) error {
			writer.Header().Set("Content-Type", "text/plain; charset=utf-8")
			writer.WriteHeader(http.StatusOK)
			_, err := writer.Write([]byte(owner))
			return err
		},
		"/git-credentials":            handleGitCredentialsRequest,
		"/github-credentials":         pinnedGitHubHandler(status),
		"/docker-credentials":         handleDockerCredentialsRequest,
		"/git-ssh-signature":          handleGitSSHSignatureRequest,
		"/devsy-platform-credentials": handleDevsyPlatformCredentialsRequest,
		"/gpg-public-keys": func(
			ctx context.Context, writer http.ResponseWriter, _ *http.Request, client CredentialsClient,
		) error {
			return handleGPGPublicKeysRequest(ctx, writer, client)
		},
	}

	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if !loopbackHost(request.Host) {
			http.Error(writer, "loopback Host required", http.StatusForbidden)
			return
		}
		log.Debugf("incoming client connection: path=%s", request.URL.Path)
		handler, ok := routes[request.URL.Path]
		if !ok {
			http.NotFound(writer, request)
			return
		}
		if err := handler(request.Context(), writer, request, client); err != nil {
			http.Error(writer, err.Error(), http.StatusInternalServerError)
		}
	})
}

func loopbackHost(authority string) bool {
	host, _, err := net.SplitHostPort(authority)
	if err != nil {
		host = authority
	}
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(strings.TrimPrefix(strings.TrimSuffix(host, "]"), "["))
	return ip != nil && ip.IsLoopback()
}

func pinnedGitHubHandler(status Readiness) credentialsHandlerFunc {
	return func(ctx context.Context, w http.ResponseWriter, r *http.Request, client CredentialsClient) error {
		if r.Method == http.MethodPost && status.validIdentity() &&
			(r.Header.Get(HeaderCredentialsInstance) != status.Instance ||
				r.Header.Get(HeaderCredentialsHostOwner) != status.HostOwner) {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusConflict)
			return json.NewEncoder(w).Encode(map[string]string{statusField: "relay_changed"})
		}
		return handleGitHubCredentialsRequest(ctx, w, r, client)
	}
}

func probeTransport(ctx context.Context, client CredentialsClient) error {
	if client == nil {
		return nil
	}
	ping, ok := client.(interface {
		Ping(context.Context, *tunnel.Empty, ...grpc.CallOption) (*tunnel.Empty, error)
	})
	if !ok {
		return fmt.Errorf("credentials readiness transport unavailable")
	}
	ctx, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	_, err := ping.Ping(ctx, &tunnel.Empty{})
	return err
}

func handleGitHubCredentialsRequest(
	_ context.Context,
	writer http.ResponseWriter,
	request *http.Request,
	client CredentialsClient,
) error {
	writer.Header().Set("Content-Type", "application/json")
	writer.Header().Set("Cache-Control", "no-store")
	if request.Method != http.MethodPost {
		writer.WriteHeader(http.StatusMethodNotAllowed)
		return nil
	}
	githubClient, ok := client.(interface {
		GitHubCredentials(context.Context, *tunnel.Empty, ...grpc.CallOption) (*tunnel.Message, error)
	})
	if !ok {
		return json.NewEncoder(writer).Encode(map[string]string{statusField: "rpc_unavailable"})
	}
	ctx, cancel := context.WithTimeout(request.Context(), 4*time.Second)
	defer cancel()
	response, err := githubClient.GitHubCredentials(ctx, &tunnel.Empty{})
	if err != nil {
		kind := "rpc_error"
		switch grpcstatus.Code(err) {
		case codes.Unimplemented:
			kind = "rpc_unavailable"
		case codes.PermissionDenied:
			kind = "rpc_denied"
		case codes.DeadlineExceeded:
			kind = "rpc_timeout"
		case codes.Canceled:
			kind = "rpc_cancelled"
		}
		return json.NewEncoder(writer).Encode(map[string]string{statusField: kind})
	}
	writer.Header().Set("Content-Type", "application/json")
	writer.Header().Set("Cache-Control", "no-store")
	_, err = io.WriteString(writer, response.Message)
	return err
}

const fetchOwnerTimeout = 2 * time.Second

// maxOwnerResponseSize bounds how much of the /owner response FetchOwner
// reads. Port claimPort failed to bind, so whatever is listening there
// isn't necessarily our own credentials server; cap the read instead of
// trusting it to behave.
const maxOwnerResponseSize = 4096

// fetchOwnerClient never follows redirects: /owner always answers 200 with
// a plain-text body, so a redirect means the port isn't ours to trust.
var fetchOwnerClient = &http.Client{
	CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	},
}

// FetchOwner returns "" without error if owner is unset or ownerPath is missing.
func FetchOwner(ctx context.Context, port int) (string, error) {
	timeoutCtx, cancel := context.WithTimeout(ctx, fetchOwnerTimeout)
	defer cancel()

	url := fmt.Sprintf("http://localhost:%d%s", port, ownerPath)
	req, err := http.NewRequestWithContext(timeoutCtx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}

	resp, err := fetchOwnerClient.Do(req)
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", nil
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOwnerResponseSize))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(body)), nil
}

func GetPort() (int, error) {
	strPort := cmp.Or(os.Getenv(config.EnvCredentialsServerPort), DefaultPort)
	port, err := strconv.Atoi(strPort)
	if err != nil {
		return 0, fmt.Errorf("convert port %s: %w", strPort, err)
	}

	return port, nil
}

type credentialsPostSpec struct {
	receivedLog string
	responseLog string
	errorPrefix string
	logError    func(error)
	call        func(context.Context, *tunnel.Message) (*tunnel.Message, error)
}

func handleCredentialsPost(
	ctx context.Context,
	writer http.ResponseWriter,
	request *http.Request,
	spec credentialsPostSpec,
) error {
	out, err := io.ReadAll(request.Body)
	if err != nil {
		return fmt.Errorf("read request body: %w", err)
	}

	log.Debugf(spec.receivedLog, len(out))
	response, err := spec.call(ctx, &tunnel.Message{Message: string(out)})
	if err != nil {
		if spec.logError != nil {
			spec.logError(err)
		}
		return fmt.Errorf("%s: %w", spec.errorPrefix, err)
	}

	writeJSONBytes(writer, http.StatusOK, []byte(response.Message))
	log.Debugf(spec.responseLog, len(response.Message))
	return nil
}

func writeJSONBytes(writer http.ResponseWriter, statusCode int, payload []byte) {
	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(statusCode)
	_, _ = writer.Write(payload)
}

func writeJSONError(writer http.ResponseWriter, message string) {
	errJSON, _ := json.Marshal(map[string]string{"error": message})
	writeJSONBytes(writer, http.StatusInternalServerError, errJSON)
}

func handleDockerCredentialsRequest(
	ctx context.Context,
	writer http.ResponseWriter,
	request *http.Request,
	client CredentialsClient,
) error {
	return handleCredentialsPost(ctx, writer, request, credentialsPostSpec{
		receivedLog: "received docker credentials post data: bytes=%d",
		responseLog: "wrote docker credentials response: bytes=%v",
		errorPrefix: "get docker credentials response",
		call: func(ctx context.Context, msg *tunnel.Message) (*tunnel.Message, error) {
			return client.DockerCredentials(ctx, msg)
		},
	})
}

func handleGitCredentialsRequest(
	ctx context.Context,
	writer http.ResponseWriter,
	request *http.Request,
	client CredentialsClient,
) error {
	return handleCredentialsPost(ctx, writer, request, credentialsPostSpec{
		receivedLog: "received git credentials post data: bytes=%d",
		responseLog: "wrote git credentials response: bytes=%v",
		errorPrefix: "get git credentials response",
		logError: func(err error) {
			log.Debugf("error receiving git credentials: error=%v", err)
		},
		call: func(ctx context.Context, msg *tunnel.Message) (*tunnel.Message, error) {
			return client.GitCredentials(ctx, msg)
		},
	})
}

func handleGitSSHSignatureRequest(
	ctx context.Context,
	writer http.ResponseWriter,
	request *http.Request,
	client CredentialsClient,
) error {
	out, err := io.ReadAll(request.Body)
	if err != nil {
		log.Errorf("error reading git SSH signature request body: %v", err)
		writeJSONError(writer, fmt.Sprintf("read request body: %v", err))
		return nil
	}

	log.Debugf("received git SSH signature post data: bytes=%d", len(out))
	response, err := client.GitSSHSignature(ctx, &tunnel.Message{Message: string(out)})
	if err != nil {
		log.Errorf("error receiving git SSH signature: error=%v", err)
		writeJSONError(writer, err.Error())
		return nil // error already written to response
	}

	writeJSONBytes(writer, http.StatusOK, []byte(response.Message))
	log.Debugf("wrote git SSH signature response: bytes=%v", len(response.Message))
	return nil
}

func handleDevsyPlatformCredentialsRequest(
	ctx context.Context,
	writer http.ResponseWriter,
	request *http.Request,
	client CredentialsClient,
) error {
	return handleCredentialsPost(ctx, writer, request, credentialsPostSpec{
		receivedLog: "received devsy platform credentials post data: bytes=%d",
		responseLog: "wrote platform credentials response: bytes=%v",
		errorPrefix: "get platform credentials",
		logError: func(err error) {
			log.Errorf("error receiving platform credentials: error=%v", err)
		},
		call: func(ctx context.Context, msg *tunnel.Message) (*tunnel.Message, error) {
			return client.DevsyConfig(ctx, msg)
		},
	})
}

func handleGPGPublicKeysRequest(
	ctx context.Context,
	writer http.ResponseWriter,
	client CredentialsClient,
) error {
	response, err := client.GPGPublicKeys(ctx, &tunnel.Message{})
	if err != nil {
		log.Errorf("error receiving GPG public keys: error=%v", err)
		return fmt.Errorf("get gpg public keys: %w", err)
	}

	writer.Header().Set("Content-Type", "application/json")
	writer.WriteHeader(http.StatusOK)
	_, _ = writer.Write([]byte(response.Message))
	log.Debugf("wrote GPG public keys response: bytes=%v", len(response.Message))
	return nil
}
