package selfupdate

import (
	stderrs "errors"
	"fmt"
	"net/http"
	"testing"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/google/go-github/v92/github"
)

func TestClassifyGitHubError_RateLimit(t *testing.T) {
	rl := &github.RateLimitError{
		Message:  "API rate limit exceeded",
		Response: &http.Response{StatusCode: http.StatusForbidden},
	}
	err := classifyGitHubError(fmt.Errorf("list releases for o/r: %w", rl))

	if !stderrs.Is(err, clierr.ErrRateLimited) {
		t.Fatalf("expected ErrRateLimited, got %v", err)
	}
	if _, ok := stderrs.AsType[*github.RateLimitError](err); !ok {
		t.Fatal("original *github.RateLimitError should remain in the chain")
	}
}

func TestClassifyGitHubError_Passthrough(t *testing.T) {
	orig := fmt.Errorf("some other failure")
	if got := classifyGitHubError(orig); !stderrs.Is(got, orig) {
		t.Fatalf("non-rate-limit error should pass through unchanged; got %v", got)
	}
	if classifyGitHubError(nil) != nil {
		t.Fatal("nil should pass through as nil")
	}
}
