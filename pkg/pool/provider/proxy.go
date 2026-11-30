package provider

const (
	HTTPProxy  = "HTTP_PROXY"
	HTTPSProxy = "HTTPS_PROXY"
	NoProxy    = "NO_PROXY"
)

// WorkspaceProxyNames lists proxy names that egress sets or clears in both cases.
func WorkspaceProxyNames() []string {
	return []string{HTTPProxy, HTTPSProxy, NoProxy, "ALL_PROXY", "FTP_PROXY"}
}
