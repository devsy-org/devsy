package credstore

import (
	"testing"

	"github.com/stretchr/testify/require"
)

const urlProbe = "url-secret-4e7b"

func TestGatewayLabelShowsOnlyACheckedSchemeHostAndPort(t *testing.T) {
	const (
		plain    = "https://gw.test"
		loopback = "http://127.0.0.1:9"
		withPort = "https://gw.test:8443"
	)
	invalid := GatewayLabelFallback
	cases := map[string]string{
		plain:                                plain,
		plain + "/v1/x?a=1#frag":             plain,
		withPort:                             withPort,
		plain + "/":                          plain,
		"https://[2001:db8::1]":              "https://[2001:db8::1]",
		"https://[2001:db8::1]:8443":         "https://[2001:db8::1]:8443",
		loopback:                             loopback,
		"http://[::1]:9":                     "http://[::1]:9",
		"https://gw.test;X=Y":                invalid,
		"https://gw.test;X=Y:8443":           invalid,
		"https://gw.test:80;X=Y":             invalid,
		"https://gw.test:abc":                invalid,
		"https://gw.test,evil.test":          invalid,
		"https://gw.test\x1b[31m":            invalid,
		"https://[fe80::1%25eth0]":           invalid,
		"https://-bad.test":                  invalid,
		"https://user:" + urlProbe + "@a.te": "https://a.te",
		"https://u:p@gw.test:8443/x?y#z":     "https://gw.test:8443",
		"http://u:p@127.0.0.1:9":             "http://127.0.0.1:9",
		"https://a@evil.test@gw.test":        plain,
		"https://u:p@bad host/":              invalid,
		"https://u:p@gw.test;X=Y":            invalid,
		"https://gw.test:99999":              invalid,
		"https://gw.test:0":                  invalid,
		"https://gw.test:123456":             invalid,
		"":                                   invalid,
	}
	for stored, want := range cases {
		got := GatewayLabel(stored)
		require.Equal(t, want, got, stored)
		require.NotContains(t, got, ";", stored)
		require.NotContains(t, got, urlProbe, stored)
		require.NotContains(t, got, "evil", stored)
		require.NotContains(t, got, "@", stored)
	}
}
