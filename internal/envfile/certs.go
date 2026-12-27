package envfile

import "os"

const certDirEnvVar = "SSL_CERT_DIR"

// builderCertDir is set by the kaniko image, and so in every process of a
// container that was built in it.
var builderCertDir = "/kaniko/ssl/certs"

// previousBuilderCertDir is the same for containers built in the previous builder image.
const previousBuilderCertDir = "/.dockerless/ssl/certs"

var systemCertFiles = []string{
	"/etc/ssl/certs/ca-certificates.crt", // Debian, Alpine, Arch
	"/etc/pki/tls/certs/ca-bundle.crt",   // Fedora, RHEL
	"/etc/ssl/ca-bundle.pem",             // openSUSE
	"/etc/ssl/cert.pem",                  // Alpine without ca-certificates
}

// unsetBuilderCertDir makes programs use the certificates of the image. OpenSSL
// can't read the builder's, because the directory has no hashed names. Without
// any in the image, the agent still needs the builder's for its own downloads.
func unsetBuilderCertDir() {
	if dir := os.Getenv(certDirEnvVar); dir != builderCertDir && dir != previousBuilderCertDir {
		return
	}
	for _, name := range systemCertFiles {
		if info, err := os.Stat(name); err == nil && info.Size() > 0 {
			_ = os.Unsetenv(certDirEnvVar)
			return
		}
	}
}
