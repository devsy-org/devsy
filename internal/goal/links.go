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

var linkPattern = regexp.MustCompile(`(?i)(?:href|src)\s*=\s*["']([^"'#]+)`)

func fetch(ctx context.Context, address string) (int, string, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return 0, "", err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return resp.StatusCode, "", err
	}
	return resp.StatusCode, string(body), nil
}

func crawl(ctx context.Context, base string, start []string) (int, []string) {
	base = strings.TrimSuffix(base, "/")
	queue := []string{base + "/"}
	for _, page := range start {
		queue = append(queue, base+page)
	}
	seen := map[string]bool{}
	var broken []string
	for len(queue) > 0 && len(seen) < 500 {
		current := queue[0]
		queue = queue[1:]
		if seen[current] {
			continue
		}
		seen[current] = true
		shown := strings.TrimPrefix(current, base)
		status, body, err := fetch(ctx, current)
		if err != nil {
			broken = append(broken, fmt.Sprintf("%s (%v)", shown, err))
			continue
		}
		if status != http.StatusOK {
			broken = append(broken, fmt.Sprintf("%s (HTTP %d)", shown, status))
			continue
		}
		here, err := url.Parse(current)
		if err != nil || (!strings.HasSuffix(here.Path, ".html") && !strings.HasSuffix(here.Path, "/")) {
			continue
		}
		for _, match := range linkPattern.FindAllStringSubmatch(body, -1) {
			next, err := here.Parse(strings.TrimSpace(match[1]))
			if err != nil {
				continue
			}
			next.Fragment = ""
			next.RawQuery = ""
			address := next.String()
			if strings.HasPrefix(address, base+"/") && !seen[address] {
				queue = append(queue, address)
			}
		}
	}
	sort.Strings(broken)
	return len(seen), broken
}
