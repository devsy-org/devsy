package main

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
	root, err := url.Parse(base)
	if err != nil {
		return 0, []string{err.Error()}
	}
	queue := append([]string{"/"}, start...)
	seen := map[string]bool{}
	var broken []string
	for len(queue) > 0 && len(seen) < 500 {
		current := queue[0]
		queue = queue[1:]
		if seen[current] {
			continue
		}
		seen[current] = true
		status, body, err := fetch(ctx, base+current)
		if err != nil {
			broken = append(broken, fmt.Sprintf("%s (%v)", current, err))
			continue
		}
		if status != http.StatusOK {
			broken = append(broken, fmt.Sprintf("%s (HTTP %d)", current, status))
			continue
		}
		if !strings.HasSuffix(current, ".html") && !strings.HasSuffix(current, "/") {
			continue
		}
		here, err := root.Parse(current)
		if err != nil {
			continue
		}
		for _, match := range linkPattern.FindAllStringSubmatch(body, -1) {
			next, err := here.Parse(strings.TrimSpace(match[1]))
			if err != nil || next.Host != root.Host || !strings.HasPrefix(next.Scheme, "http") {
				continue
			}
			if !seen[next.Path] {
				queue = append(queue, next.Path)
			}
		}
	}
	sort.Strings(broken)
	return len(seen), broken
}
