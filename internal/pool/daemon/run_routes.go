package daemon

import (
	"maps"
	"regexp"
	"strconv"

	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/provider"
)

var routePlaceholder = regexp.MustCompile(`\{\{\s*route\.([^{}\s]+)\s*\}\}`)

func (r engineRunner) routesFor(agent string) []egress.Route {
	var routes []egress.Route
	for _, credential := range r.agentCredentials[agent] {
		if route, ok := r.routes[credential]; ok {
			routes = append(routes, route)
		}
	}
	return routes
}

func routeEnv(env map[string]string, routes []egress.Route) map[string]string {
	urls := make(map[string]string, len(routes))
	for _, route := range routes {
		urls[route.Name] = "http://" + provider.SidecarHost + ":" +
			strconv.Itoa(provider.RoutePort) + "/" + route.Name
	}
	out := maps.Clone(env)
	for key, value := range out {
		out[key] = routePlaceholder.ReplaceAllStringFunc(value, func(match string) string {
			if url, ok := urls[routePlaceholder.FindStringSubmatch(match)[1]]; ok {
				return url
			}
			return match
		})
	}
	return out
}
