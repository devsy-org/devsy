package workspaceaddress

import "fmt"

type Address struct {
	Workspace   string      `json:"workspace"`
	Context     string      `json:"context"`
	URL         string      `json:"url"`
	FallbackURL string      `json:"fallbackUrl"`
	Ports       []NamedPort `json:"ports,omitempty"`
}

type NamedPort struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

func URL(scheme, name string, port int) string {
	return fmt.Sprintf("%s://%s%s:%d", scheme, name, hostSuffix, port)
}

func Describe(record Record, router RunningRouter, ports PortConfig) Address {
	address := Address{
		Workspace: record.Workspace,
		Context:   record.Context,
		URL:       URL(router.Scheme, record.Name, router.Port),
	}
	if record.FallbackPort != 0 {
		address.FallbackURL = fmt.Sprintf("http://127.0.0.1:%d", record.FallbackPort)
	}
	for _, entry := range ports.names() {
		address.Ports = append(address.Ports, NamedPort{
			Name: entry.name, URL: URL(router.Scheme, entry.name+"."+record.Name, router.Port),
		})
	}
	return address
}
