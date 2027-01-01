package ssh

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"time"

	"github.com/devsy-org/devsy/e2e/framework"
	"github.com/onsi/ginkgo/v2"
	"github.com/onsi/gomega"
)

const cmdCertificate = "certificate"

var _ = ginkgo.Describe("devsy certificate",
	ginkgo.Label("workspace-addresses"), func() {
		ginkgo.It(
			"serves an address over HTTPS until untrust",
			ginkgo.SpecTimeout(framework.TimeoutModerate()),
			func(ctx context.Context) {
				if runtime.GOOS != "linux" {
					ginkgo.Skip("trusting asks for confirmation on this system")
				}
				if _, err := exec.LookPath("certutil"); err != nil {
					ginkgo.Skip("certutil is not installed")
				}
				initialDir, err := os.Getwd()
				framework.ExpectNoError(err)
				home := ginkgo.GinkgoT().TempDir()
				ginkgo.GinkgoT().Setenv("HOME", home)
				ginkgo.GinkgoT().Setenv("DEVSY_HOME", filepath.Join(home, ".devsy"))
				ginkgo.GinkgoT().Setenv("XDG_DATA_HOME", filepath.Join(home, "data"))

				f := framework.NewDefaultFramework(initialDir + "/bin")
				_ = f.DevsyProviderAdd(ctx, "docker")
				framework.ExpectNoError(f.DevsyProviderUse(ctx, "docker"))
				dir := framework.CopyTestdataNoChdir(
					filepath.Join(initialDir, "tests", "ssh", "testdata", "workspace-addresses"),
				)
				ginkgo.DeferCleanup(func(cleanupCtx context.Context) {
					_ = f.DevsyWorkspaceDelete(cleanupCtx, dir)
				})
				framework.ExpectNoError(f.DevsyUp(ctx, dir))
				name := filepath.Base(dir)
				plain := workspaceAddress(ctx, f, name).URL
				body := expectApp(ctx, plain)

				certificate := trustAddresses(ctx, f)
				secure := workspaceAddress(ctx, f, name).URL
				gomega.Expect(secure).To(gomega.HavePrefix("https://"))
				gomega.Eventually(ctx, func() (string, error) {
					return secureBody(ctx, secure, certificate)
				}, 30*time.Second, time.Second).Should(gomega.Equal(body))
				gomega.Expect(expectApp(ctx, plain)).To(gomega.Equal(body))

				_, err = f.ExecCommandOutput(ctx,
					[]string{cmdCertificate, "untrust"})
				framework.ExpectNoError(err)
				gomega.Expect(workspaceAddress(ctx, f, name).URL).To(gomega.Equal(plain))
				_, err = secureBody(ctx, secure, certificate)
				gomega.Expect(err).To(gomega.HaveOccurred())
			},
		)
	})

func trustAddresses(ctx context.Context, f *framework.Framework) []byte {
	_, err := f.ExecCommandOutput(ctx, []string{cmdCertificate, "trust"})
	framework.ExpectNoError(err)
	out, err := f.ExecCommandOutput(ctx,
		[]string{cmdCertificate, "status", flagResultFormat, formatJSON})
	framework.ExpectNoError(err)
	var status struct {
		Certificate string `json:"certificate"`
	}
	framework.ExpectNoError(json.Unmarshal([]byte(out), &status))
	certificate, err := os.ReadFile(status.Certificate)
	framework.ExpectNoError(err)
	return certificate
}

func secureBody(ctx context.Context, address string, certificate []byte) (string, error) {
	parsed, err := url.Parse(address)
	if err != nil {
		return "", err
	}
	roots := x509.NewCertPool()
	roots.AppendCertsFromPEM(certificate)
	client := &http.Client{Transport: &http.Transport{
		DisableKeepAlives: true,
		TLSClientConfig:   &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, "127.0.0.1:"+parsed.Port())
		},
	}}
	get, err := http.NewRequestWithContext(ctx, http.MethodGet, address, http.NoBody)
	if err != nil {
		return "", err
	}
	response, err := client.Do(get)
	if err != nil {
		return "", err
	}
	defer func() { _ = response.Body.Close() }()
	body, err := io.ReadAll(response.Body)
	return string(body), err
}
