package framework

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"k8s.io/apimachinery/pkg/util/wait"
)

const releaseURLExpiredStatus = 618

var (
	errReleaseURLExpired = errors.New("release asset download returned HTTP 618")
	errReleaseRequest    = errors.New("release asset request failed")
	errReleaseBodyRead   = errors.New("release asset body read failed")
)

var releaseDownloadBackoff = wait.Backoff{
	Steps:    3,
	Duration: 5 * time.Second,
	Factor:   3,
}

// DownloadReleaseAsset retries an expired release redirect from the original URL.
func DownloadReleaseAsset(ctx context.Context, releaseURL string, limit int64) ([]byte, error) {
	return downloadReleaseAsset(ctx, releaseURL, limit, releaseDownloadBackoff)
}

func downloadReleaseAsset(
	ctx context.Context,
	releaseURL string,
	limit int64,
	backoff wait.Backoff,
) ([]byte, error) {
	var body []byte
	res := runWithRetry(ctx, retryPolicy{
		backoff: backoff,
		retryable: func(err error, _ string) bool {
			return errors.Is(err, errReleaseURLExpired)
		},
		label: "[retry] release asset:",
		kind:  "expired release redirect",
	}, func(ctx context.Context) (string, string, error) {
		var err error
		body, err = readReleaseAsset(ctx, releaseURL, limit)
		return "", "", err
	})
	if res.gaveUp && errors.Is(res.err, errReleaseURLExpired) {
		return nil, fmt.Errorf("after %d attempts: %w", res.attempts, res.err)
	}
	return body, res.err
}

func readReleaseAsset(ctx context.Context, releaseURL string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, releaseURL, nil)
	if err != nil {
		return nil, errors.New("invalid release asset request")
	}
	response, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, safeReleaseError(err, errReleaseRequest)
	}
	defer func() { _ = response.Body.Close() }()
	switch response.StatusCode {
	case releaseURLExpiredStatus:
		return nil, errReleaseURLExpired
	case http.StatusOK:
		return readReleaseBody(response.Body, limit)
	default:
		return nil, fmt.Errorf("release asset download returned HTTP %d", response.StatusCode)
	}
}

func readReleaseBody(body io.Reader, limit int64) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(body, limit))
	if err != nil {
		return nil, safeReleaseError(err, errReleaseBodyRead)
	}
	return data, nil
}

func safeReleaseError(err, fallback error) error {
	// HTTP errors can contain signed URLs or server-supplied text.
	switch {
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return context.DeadlineExceeded
	default:
		return fallback
	}
}
