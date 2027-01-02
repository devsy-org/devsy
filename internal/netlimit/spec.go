package netlimit

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
)

// Route is one API the proxy adds a held key to.
type Route = egress.Route

const (
	ProxyHost   = "devsy-proxy"
	Placeholder = "devsy-holds-this-key"

	proxyPort = 3128
	// SandboxPort is the loopback and vsock port of a microVM limit.
	SandboxPort = proxyPort
	routePort   = proxyPort + 1
	httpsPort   = 443
)

type preset struct {
	variable string
	upstream string
	header   string
	prefix   string
	keyNames []string
	baseURL  string
	basePath string
}

var presets = map[string]preset{
	"anthropic": {
		variable: "ANTHROPIC_API_KEY", upstream: "https://api.anthropic.com",
		header: "x-api-key", keyNames: []string{"ANTHROPIC_API_KEY"}, baseURL: "ANTHROPIC_BASE_URL",
	},
	"claude": {
		variable: "CLAUDE_CODE_OAUTH_TOKEN", upstream: "https://api.anthropic.com",
		header: "Authorization", prefix: "Bearer ",
		keyNames: []string{"CLAUDE_CODE_OAUTH_TOKEN"}, baseURL: "ANTHROPIC_BASE_URL",
	},
	"openai": {
		variable: "OPENAI_API_KEY", upstream: "https://api.openai.com",
		header: "Authorization", prefix: "Bearer ",
		keyNames: []string{"OPENAI_API_KEY"}, baseURL: "OPENAI_BASE_URL",
		basePath: "/v1",
	},
	"xai": {
		variable: "XAI_API_KEY", upstream: "https://api.x.ai",
		header: "Authorization", prefix: "Bearer ",
		keyNames: []string{"XAI_API_KEY"}, baseURL: "GROK_XAI_API_BASE_URL",
		basePath: "/v1",
	},
}

type Key struct {
	Provider string `json:"provider"`
	Secret   string `json:"secret,omitempty"`
}

func Providers() []string {
	names := make([]string, 0, len(presets))
	for name := range presets {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func ParseKeys(values []string) ([]Key, error) {
	var keys []Key
	used := map[string]string{}
	for _, value := range values {
		name, secret, named := strings.Cut(value, "=")
		p, ok := presets[name]
		if !ok {
			return nil, fmt.Errorf("unknown key %q: use one of %s",
				name, strings.Join(Providers(), ", "))
		}
		if named && strings.TrimSpace(secret) == "" {
			return nil, fmt.Errorf("%s key: provide a secret name after '='", name)
		}
		if other, taken := used[p.baseURL]; taken {
			return nil, fmt.Errorf("use only one of the %s and %s keys", other, name)
		}
		used[p.baseURL] = name
		keys = append(keys, Key{Provider: name, Secret: secret})
	}
	return keys, nil
}

func (k Key) Variable() string { return presets[k.Provider].variable }

func ParseHosts(values []string) ([]poolconfig.AllowRule, error) {
	ports := map[string][]int{}
	var hosts []string
	for _, value := range values {
		host, port := value, httpsPort
		if name, number, found := strings.Cut(value, ":"); found {
			parsed, err := strconv.Atoi(number)
			if err != nil {
				return nil, fmt.Errorf("allowed host %q: the port is not a number", value)
			}
			host, port = name, parsed
		}
		host = strings.ToLower(host)
		if _, seen := ports[host]; !seen {
			hosts = append(hosts, host)
		}
		if !slices.Contains(ports[host], port) {
			ports[host] = append(ports[host], port)
		}
	}
	rules := make([]poolconfig.AllowRule, 0, len(hosts))
	for _, host := range hosts {
		rules = append(rules, poolconfig.AllowRule{Host: host, Ports: ports[host]})
	}
	err := poolconfig.ValidateEgress(
		poolconfig.Egress{Default: poolconfig.EgressDeny, Allow: rules})
	if err != nil {
		return nil, fmt.Errorf("allowed hosts: %w", err)
	}
	return rules, nil
}

func Routes(keys []Key, value func(Key) (string, error)) ([]egress.Route, error) {
	routes := make([]egress.Route, 0, len(keys))
	for _, key := range keys {
		p := presets[key.Provider]
		secret, err := value(key)
		if err != nil {
			return nil, fmt.Errorf("%s key: %w", key.Provider, err)
		}
		secret = strings.TrimRight(secret, "\r\n")
		if secret == "" || strings.ContainsAny(secret, "\r\n\x00") {
			return nil, fmt.Errorf("%s key: the value must be one non-empty line", key.Provider)
		}
		routes = append(routes, egress.Route{
			Name: key.Provider, Upstream: p.upstream,
			Header: p.header, Prefix: p.prefix, Value: secret,
		})
	}
	return routes, nil
}

func Environment(keys []Key) map[string]string {
	return environment(keys, proxyAddress{host: ProxyHost, proxy: proxyPort, route: routePort})
}

// LocalEnvironment points a sandbox at a forwarder on its own loopback, which
// serves the proxy and the key routes on one port.
func LocalEnvironment(keys []Key, port int) map[string]string {
	return environment(keys, proxyAddress{host: "127.0.0.1", proxy: port, route: port})
}

type proxyAddress struct {
	host         string
	proxy, route int
}

func environment(keys []Key, at proxyAddress) map[string]string {
	proxy := "http://" + at.host + ":" + strconv.Itoa(at.proxy)
	direct := "localhost,127.0.0.1,::1," + ProxyHost
	env := map[string]string{
		"HTTP_PROXY": proxy, "HTTPS_PROXY": proxy, "http_proxy": proxy, "https_proxy": proxy,
		"NO_PROXY": direct, "no_proxy": direct,
	}
	for _, key := range keys {
		p := presets[key.Provider]
		for _, name := range p.keyNames {
			env[name] = Placeholder
		}
		env[p.baseURL] = "http://" + at.host + ":" + strconv.Itoa(at.route) +
			"/" + key.Provider + p.basePath
	}
	return env
}
