package goal

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	fetchTimeout = 20 * time.Second
	fetchLimit   = 4 << 20
	crawlLimit   = 500
)

var linkPattern = regexp.MustCompile(`(?i)(?:href|src)\s*=\s*["']([^"'#]+)`)

func fetch(ctx context.Context, address string) (status int, body string, err error) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, http.NoBody)
	if err != nil {
		return 0, "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, fetchLimit))
	if err != nil {
		return resp.StatusCode, "", err
	}
	return resp.StatusCode, string(raw), nil
}

func isPage(address *url.URL) bool {
	return strings.HasSuffix(address.Path, ".html") || strings.HasSuffix(address.Path, "/")
}

func linksOn(here *url.URL, body, base string) []string {
	var found []string
	for _, match := range linkPattern.FindAllStringSubmatch(body, -1) {
		next, err := here.Parse(strings.TrimSpace(match[1]))
		if err != nil {
			continue
		}
		next.Fragment = ""
		next.RawQuery = ""
		if address := next.String(); strings.HasPrefix(address, base+"/") {
			found = append(found, address)
		}
	}
	return found
}

func visit(ctx context.Context, current, base string) (links []string, problem string) {
	shown := strings.TrimPrefix(current, base)
	status, body, err := fetch(ctx, current)
	if err != nil {
		return nil, fmt.Sprintf("%s (%v)", shown, err)
	}
	if status != http.StatusOK {
		return nil, fmt.Sprintf("%s (HTTP %d)", shown, status)
	}
	here, err := url.Parse(current)
	if err != nil || !isPage(here) {
		return nil, ""
	}
	return linksOn(here, body, base), ""
}

func crawl(ctx context.Context, base string, start []string) (visited int, broken []string) {
	base = strings.TrimSuffix(base, "/")
	queue := []string{base + "/"}
	for _, page := range start {
		queue = append(queue, base+page)
	}
	seen := map[string]bool{}
	for len(queue) > 0 && len(seen) < crawlLimit {
		current := queue[0]
		queue = queue[1:]
		if seen[current] {
			continue
		}
		seen[current] = true
		links, problem := visit(ctx, current, base)
		if problem != "" {
			broken = append(broken, problem)
		}
		queue = append(queue, links...)
	}
	sort.Strings(broken)
	return len(seen), broken
}
