package credstore

import (
	"bytes"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	formatToken = "canary-token-9a1e"
	formatUser  = "canary-user-1f"
	formatInfo  = "canary-word-2e"
	formatQuery = "canary-query-3d"
	formatFrag  = "canary-frag-4c"
	formatPath  = "canary-path-5b"
)

func formatCredential(gatewayURL string) Credential {
	return Credential{
		GatewayURL: gatewayURL,
		Token:      formatToken,
		ExpiresAt:  time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC),
		UserID:     "u1",
		OrgID:      "o1",
	}
}

// formattedOutputs renders a credential through every printing path.
func formattedOutputs(cred Credential) map[string]string {
	var text, jsonOut bytes.Buffer
	slog.New(slog.NewTextHandler(&text, nil)).Info("login", "credential", cred)
	slog.New(slog.NewJSONHandler(&jsonOut, nil)).Info("login", "credential", cred)
	return map[string]string{
		"%v":      fmt.Sprintf("%v", cred),
		"Sprint":  fmt.Sprint(cred),
		"%+v":     fmt.Sprintf("%+v", cred),
		"%#v":     fmt.Sprintf("%#v", cred),
		"pointer": fmt.Sprintf("%v", &cred),
		"slog":    text.String(),
		"json":    jsonOut.String(),
	}
}

func TestCredentialFormattingShowsOnlySchemeAndHost(t *testing.T) {
	cred := formatCredential("https://" + formatUser + ":" + formatInfo +
		"@gateway.example:8443/" + formatPath + "?token=" + formatQuery + "#" + formatFrag)

	for name, out := range formattedOutputs(cred) {
		require.Contains(t, out, "https://gateway.example:8443", name)
		for _, secret := range []string{
			formatUser, formatInfo, formatQuery, formatFrag, formatPath, formatToken,
		} {
			require.NotContains(t, out, secret, name)
		}
	}
}

func TestCredentialFormattingDropsPathQueryAndFragmentWithoutUserinfo(t *testing.T) {
	cred := formatCredential("https://gateway.example/" + formatPath +
		"?token=" + formatQuery + "#" + formatFrag)

	for name, out := range formattedOutputs(cred) {
		require.Contains(t, out, "https://gateway.example", name)
		for _, secret := range []string{formatQuery, formatFrag, formatPath, formatToken} {
			require.NotContains(t, out, secret, name)
		}
	}
}

func TestCredentialFormattingPointerMatchesValue(t *testing.T) {
	cred := formatCredential("https://gateway.example/" + formatPath)

	require.Equal(t, fmt.Sprintf("%v", cred), fmt.Sprintf("%v", &cred))
	require.Equal(t, cred.String(), cred.GoString())
}

func TestCredentialFormattingUsesAPlaceholderForAURLThatDoesNotCheckOut(t *testing.T) {
	for _, stored := range []string{
		"https://" + formatUser + ":" + formatInfo + "@bad host/" + formatPath,
		"https://gateway.example;" + formatQuery,
		"%zz" + formatQuery,
		formatQuery,
		"",
	} {
		for name, out := range formattedOutputs(formatCredential(stored)) {
			require.Contains(t, out, GatewayLabelFallback, name+" "+stored)
			for _, secret := range []string{
				formatUser, formatInfo, formatQuery, formatPath, formatToken,
			} {
				require.NotContains(t, out, secret, name+" "+stored)
			}
		}
	}
}

// %p on a Credential value is left out: fmt prints the fields raw for it before
// it looks for a Formatter, and go vet rejects that call.
func TestCredentialFormattingHidesFieldsForEveryVerb(t *testing.T) {
	cred := formatCredential("https://" + formatUser + ":" + formatInfo +
		"@gateway.example/" + formatPath)

	for _, verb := range []string{"%d", "%08d", "%t", "%e", "%x", "%q", "%c", "%U"} {
		for _, arg := range []any{cred, &cred, []Credential{cred}} {
			out := fmt.Sprintf(verb, arg)
			for _, secret := range []string{formatToken, formatUser, formatInfo, formatPath} {
				require.NotContains(t, out, secret, verb)
			}
		}
	}
}
