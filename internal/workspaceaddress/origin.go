package workspaceaddress

import (
	"net/http"
	"net/url"
	"slices"
)

func forbiddenOrigin(r *http.Request, record Record, routerPort int) bool {
	if !changesState(r) {
		return false
	}
	site := r.Header.Get("Sec-Fetch-Site")
	if site == "same-origin" || site == "none" {
		return false
	}
	origin := r.Header.Get("Origin")
	if origin == "" {
		return site != ""
	}
	return !ownOrigin(origin, record, routerPort)
}

func ownOrigin(origin string, record Record, routerPort int) bool {
	parsed, err := url.Parse(origin)
	if err != nil || (parsed.Scheme != schemeHTTP && parsed.Scheme != schemeHTTPS) {
		return false
	}
	name, _, ok := parseHost(parsed.Host, routerPort)
	return ok && name == record.Name || loopbackHost(parsed.Host, record.FallbackPort)
}

func changesState(r *http.Request) bool {
	safe := []string{http.MethodGet, http.MethodHead, http.MethodOptions}
	return r.Header.Get("Upgrade") != "" || !slices.Contains(safe, r.Method)
}
