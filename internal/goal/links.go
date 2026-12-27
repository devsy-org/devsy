package goal

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"golang.org/x/net/html"
)

const (
	fetchTimeout = 20 * time.Second
	fetchLimit   = 4 << 20
	crawlLimit   = 500
)

type fetched struct {
	status int
	body   string
	isHTML bool
	cut    bool
	final  *url.URL
}

func fetchPage(ctx context.Context, address string) (fetched, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, http.NoBody)
	if err != nil {
		return fetched{}, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fetched{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	page := fetched{
		status: resp.StatusCode,
		isHTML: strings.HasPrefix(strings.ToLower(resp.Header.Get("Content-Type")), "text/html"),
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, fetchLimit+1))
	page.cut = len(raw) > fetchLimit
	page.body = string(raw)
	page.final = resp.Request.URL
	return page, err
}

func fetch(ctx context.Context, address string) (status int, body string, err error) {
	page, err := fetchPage(ctx, address)
	return page.status, page.body, err
}

func references(body string) []string {
	tokens := html.NewTokenizer(strings.NewReader(body))
	var found []string
	for {
		kind := tokens.Next()
		if kind == html.ErrorToken {
			return found
		}
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken {
			continue
		}
		for _, attribute := range tokens.Token().Attr {
			if attribute.Key == "href" || attribute.Key == "src" {
				found = append(found, attribute.Val)
			}
		}
	}
}

func baseHref(token html.Token) string {
	if token.Data != "base" {
		return ""
	}
	for _, attribute := range token.Attr {
		if attribute.Key == "href" {
			return attribute.Val
		}
	}
	return ""
}

func documentBase(here *url.URL, body string) *url.URL {
	tokens := html.NewTokenizer(strings.NewReader(body))
	for {
		kind := tokens.Next()
		if kind == html.ErrorToken {
			return here
		}
		if kind != html.StartTagToken && kind != html.SelfClosingTagToken {
			continue
		}
		href := baseHref(tokens.Token())
		if resolved, err := here.Parse(href); href != "" && err == nil {
			return resolved
		}
	}
}

func linksOn(here *url.URL, body, base string) []string {
	var found []string
	here = documentBase(here, body)
	for _, reference := range references(body) {
		next, err := here.Parse(strings.TrimSpace(reference))
		if err != nil {
			continue
		}
		next.Fragment = ""
		if address := next.String(); strings.HasPrefix(address, base+"/") {
			found = append(found, address)
		}
	}
	return found
}

func visit(ctx context.Context, current, base string) (links []string, problem string) {
	shown := strings.TrimPrefix(current, base)
	page, err := fetchPage(ctx, current)
	if err != nil {
		return nil, fmt.Sprintf("%s (%v)", shown, err)
	}
	if page.status != http.StatusOK {
		return nil, fmt.Sprintf("%s (HTTP %d)", shown, page.status)
	}
	if !page.isHTML {
		return nil, ""
	}
	if page.cut {
		problem = fmt.Sprintf(
			"%s (larger than %d MiB, so its links were not all checked)",
			shown,
			fetchLimit>>20,
		)
	}
	return linksOn(page.final, page.body, base), problem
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
	if left := unseen(queue, seen); left > 0 {
		broken = append(broken, fmt.Sprintf(
			"%d more addresses were not checked, because only the first %d are followed",
			left,
			crawlLimit,
		))
	}
	return len(seen), broken
}

func unseen(queue []string, seen map[string]bool) int {
	left := map[string]bool{}
	for _, address := range queue {
		if !seen[address] {
			left[address] = true
		}
	}
	return len(left)
}
