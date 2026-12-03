package framework

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/stretchr/testify/require"
	"k8s.io/apimachinery/pkg/util/wait"
)

func TestReleaseDownloadRefreshesRedirect(t *testing.T) {
	var redirects atomic.Int32
	var requests atomic.Int32
	var forwardedHeaders atomic.Bool
	mux := http.NewServeMux()
	mux.HandleFunc("/release", func(w http.ResponseWriter, r *http.Request) {
		if r.Referer() != "" ||
			r.Header.Get("Authorization") != "" ||
			r.Header.Get("Cookie") != "" {
			forwardedHeaders.Store(true)
		}
		n := redirects.Add(1)
		http.Redirect(w, r, fmt.Sprintf("/asset?signature=%d", n), http.StatusFound)
	})
	mux.HandleFunc("/asset", func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.URL.Query().Get("signature") != "3" {
			w.WriteHeader(releaseURLExpiredStatus)
			return
		}
		_, _ = w.Write([]byte("downloaded asset"))
	})
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)

	body, err := downloadReleaseAsset(
		t.Context(), server.URL+"/release", 64, wait.Backoff{Steps: 3},
	)
	require.NoError(t, err)
	require.Equal(t, "downloaded asset", string(body))
	require.EqualValues(t, 3, redirects.Load())
	require.EqualValues(t, 3, requests.Load())
	require.False(
		t,
		forwardedHeaders.Load(),
		"a new release request must not forward headers from a redirect",
	)
}

func TestReleaseDownloadRetryLimits(t *testing.T) {
	for _, tc := range []struct {
		name     string
		status   int
		attempts int
		message  string
	}{
		{"expired", releaseURLExpiredStatus, 3, "after 3 attempts: release asset download returned HTTP 618"},
		{"not found", http.StatusNotFound, 1, "release asset download returned HTTP 404"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attempts atomic.Int32
			server := httptest.NewServer(
				http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					attempts.Add(1)
					w.WriteHeader(tc.status)
				}),
			)
			t.Cleanup(server.Close)

			body, err := downloadReleaseAsset(
				t.Context(), server.URL, 64, wait.Backoff{Steps: 3},
			)
			require.EqualError(t, err, tc.message)
			require.Nil(t, body)
			require.EqualValues(t, tc.attempts, attempts.Load())
		})
	}
}

func TestReleaseDownloadBackoff(t *testing.T) {
	require.Equal(t, 3, releaseDownloadBackoff.Steps)
	require.Equal(t, 5*time.Second, nextBackoffDelay(releaseDownloadBackoff, 1))
	require.Equal(t, 15*time.Second, nextBackoffDelay(releaseDownloadBackoff, 2))
}

func TestReleaseDownloadStopsOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		attempts.Add(1)
		w.WriteHeader(releaseURLExpiredStatus)
		cancel()
	}))
	t.Cleanup(server.Close)

	_, err := DownloadReleaseAsset(ctx, server.URL, 64)
	require.ErrorIs(t, err, context.Canceled)
	require.EqualValues(t, 1, attempts.Load())
}

func TestReleaseDownloadDoesNotExposeInvalidRedirect(t *testing.T) {
	const signature = "synthetic-signature"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "/bad%zz?signature="+signature)
		w.WriteHeader(http.StatusFound)
	}))
	t.Cleanup(server.Close)

	_, err := DownloadReleaseAsset(t.Context(), server.URL, 64)
	require.Error(t, err)
	require.NotContains(t, err.Error(), signature)
	require.NotContains(t, err.Error(), server.URL)
	require.EqualError(t, err, "release asset request failed")
}

func TestReleaseDownloadDoesNotExposeInvalidTrailer(t *testing.T) {
	const response = "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n" +
		"4\r\nbody\r\n0\r\nsynthetic-malformed-trailer\r\n\r\n"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		conn, rw, err := http.NewResponseController(w).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = rw.WriteString(response)
		if err := rw.Flush(); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)

	body, err := DownloadReleaseAsset(t.Context(), server.URL, 64)
	require.EqualError(t, err, "release asset body read failed")
	require.Nil(t, body)
}

func TestReadReleaseBodyPreservesContextErrors(t *testing.T) {
	for _, sentinel := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(sentinel.Error(), func(t *testing.T) {
			raw := fmt.Errorf("synthetic-response-data: %w", sentinel)
			body, err := readReleaseBody(iotest.ErrReader(raw), 64)
			require.Equal(t, sentinel, err)
			require.Nil(t, body)
		})
	}
}
