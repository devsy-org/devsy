package workspaceaddress

import (
	"fmt"
	"mime"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
)

const hostSuffix = "." + localhost

func parseHost(host string, routerPort int) (name, selector string, ok bool) {
	hostname, port, err := net.SplitHostPort(strings.ToLower(host))
	if err != nil || port != strconv.Itoa(routerPort) {
		return "", "", false
	}
	prefix, ok := strings.CutSuffix(strings.TrimSuffix(hostname, "."), hostSuffix)
	if !ok {
		return "", "", false
	}
	labels := strings.Split(prefix, ".")
	if len(labels) > 2 || slices.ContainsFunc(labels, func(label string) bool {
		return !dnsLabel.MatchString(label)
	}) {
		return "", "", false
	}
	if len(labels) == 2 {
		return labels[1], labels[0], true
	}
	return labels[0], "", true
}

func loopbackHost(host string, port int) bool {
	expected := strconv.Itoa(port)
	return slices.ContainsFunc([]string{"127.0.0.1", localhost, "::1"}, func(name string) bool {
		return strings.EqualFold(host, net.JoinHostPort(name, expected))
	})
}

func (e *endpoint) serve(
	w http.ResponseWriter,
	r *http.Request,
	selector string,
	routerPort int,
) {
	ports := SavedPorts(e.record)
	target, found := ports.Named(selector)
	if selector == "" {
		target, found = ports.Declared()
	}
	if !found && selector != "" {
		http.Error(w, "unknown port name "+selector, http.StatusNotFound)
		return
	}
	if !found {
		var ok bool
		scheme := requestScheme(r)
		if target, ok = e.detect(w, ports, scheme, routerPort); !ok {
			return
		}
	}
	e.forward(w, r, target)
}

func (e *endpoint) detect(
	w http.ResponseWriter,
	ports PortConfig,
	scheme string,
	routerPort int,
) (Target, bool) {
	listening, err := e.listeningPorts()
	if err != nil {
		e.unreachable(w, err)
		return Target{}, false
	}
	if target, ok := ports.Detected(listening); ok {
		return target, true
	}
	var message strings.Builder
	fmt.Fprintf(&message, "No default port for workspace %s. Listening ports:\n", e.record.Name)
	for _, number := range ports.Applications(listening) {
		selected := strconv.Itoa(number) + "." + e.record.Name
		fmt.Fprintf(&message, "  %s\n", URL(scheme, selected, routerPort))
	}
	http.Error(w, message.String(), http.StatusNotFound)
	return Target{}, false
}

func (e *endpoint) forward(w http.ResponseWriter, r *http.Request, target Target) {
	proxy := &httputil.ReverseProxy{
		Transport: e.transport,
		Rewrite: func(request *httputil.ProxyRequest) {
			request.SetURL(&url.URL{Scheme: "http", Host: target.Address()})
			request.Out.Host = request.In.Host
			request.SetXForwarded()
		},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			e.unreachable(w, err)
		},
	}
	if err := e.activity.begin(); err != nil {
		e.unreachable(w, err)
		return
	}
	finished := sync.OnceFunc(e.activity.end)
	defer finished()
	proxy.ModifyResponse = func(response *http.Response) error {
		if staysOpen(response) {
			finished()
		}
		return nil
	}
	proxy.ServeHTTP(w, r)
}

func staysOpen(response *http.Response) bool {
	kind, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	return response.StatusCode == http.StatusSwitchingProtocols || kind == "text/event-stream"
}

func (e *endpoint) unreachable(w http.ResponseWriter, err error) {
	http.Error(w, fmt.Sprintf(
		"Cannot reach the app in workspace %s: %v\nStart it with: devsy workspace up %s",
		e.record.Name, err, e.record.Workspace), http.StatusBadGateway)
}
