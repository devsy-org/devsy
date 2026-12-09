package client

import (
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Config defines the client config structure.
type Config struct {
	metav1.TypeMeta `json:",inline"`

	// host is the http endpoint of how to access devsy
	// +optional
	Host string `json:"host,omitempty"`

	// LastInstallContext is the last install context
	// +optional
	LastInstallContext string `json:"lastInstallContext,omitempty"`

	// insecure records that the login skipped TLS verification. Files written by
	// older versions carry insecure=true on every login, so it only takes effect
	// together with InsecureOptIn. Read it through SkipTLSVerify.
	// +optional
	Insecure bool `json:"insecure,omitempty"`

	// InsecureOptIn marks that the user explicitly asked to skip TLS verification
	// (--insecure or DEVSY_INSECURE_TLS). Absent in files from older versions.
	// +optional
	InsecureOptIn bool `json:"tlsInsecureOptIn,omitempty"`

	// access key is the access key for the given devsy host
	// +optional
	AccessKey string `json:"accesskey,omitempty"`

	// virtual cluster access key is the access key for the given devsy host to create virtual clusters
	// +optional
	VirtualClusterAccessKey string `json:"virtualClusterAccessKey,omitempty"`

	// map of cached certificates for "access point" mode virtual clusters
	// +optional
	VirtualClusterAccessPointCertificates map[string]VirtualClusterCertificatesEntry
}

type VirtualClusterCertificatesEntry struct {
	CertificateData string
	KeyData         string
	LastRequested   metav1.Time
	ExpirationTime  time.Time
}

// NewConfig creates a new config.
func NewConfig() *Config {
	return &Config{
		Kind:       "Config",
		APIVersion: "storage.devsy.sh/v1",
	}
}

// SkipTLSVerify reports whether stored credentials may be sent to a server
// without verifying its certificate. A stored insecure=true without the
// explicit opt-in marker is legacy data and does not count.
func (c *Config) SkipTLSVerify() bool {
	return c.Insecure && c.InsecureOptIn
}

// SetInsecure records the TLS choice of a login. Both fields always change
// together so a verified login clears an earlier opt-in.
func (c *Config) SetInsecure(insecure bool) {
	c.Insecure = insecure
	c.InsecureOptIn = insecure
}

func (c *Config) matchesInsecure(insecure bool) bool {
	return c.Insecure == insecure && c.InsecureOptIn == insecure
}
