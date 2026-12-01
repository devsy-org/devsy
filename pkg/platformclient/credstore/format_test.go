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

var formatSecrets = []string{
	formatToken, formatUser, formatInfo, formatQuery, formatFrag, formatPath, "token=x",
}

func formatCredential(gatewayURL string) Credential {
	return Credential{
		GatewayURL: NewGatewayURL(gatewayURL),
		Token:      NewSecret(formatToken),
		ExpiresAt:  time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC),
		UserID:     "u1",
		OrgID:      "o1",
	}
}

func canaryURL() string {
	return "https://" + formatUser + ":" + formatInfo + "@gateway.example:8443/" +
		formatPath + "?token=x&q=" + formatQuery + "#" + formatFrag
}

// formattedOutputs renders a value through every printing path.
func formattedOutputs(value any) map[string]string {
	var text, jsonOut bytes.Buffer
	slog.New(slog.NewTextHandler(&text, nil)).Info("login", "credential", value)
	slog.New(slog.NewJSONHandler(&jsonOut, nil)).Info("login", "credential", value)
	outputs := map[string]string{
		"Sprint": fmt.Sprint(value),
		"slog":   text.String(),
		"json":   jsonOut.String(),
	}
	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q"} {
		outputs[verb] = fmt.Sprintf(verb, value)
	}
	return outputs
}

func requireNoSecrets(t *testing.T, outputs map[string]string, label string) {
	t.Helper()
	for name, out := range outputs {
		for _, secret := range formatSecrets {
			require.NotContains(t, out, secret, label+" "+name)
		}
	}
}

func TestCredentialFormattingShowsOnlySchemeAndHost(t *testing.T) {
	for name, out := range formattedOutputs(formatCredential(canaryURL())) {
		require.Contains(t, out, "https://gateway.example:8443", name)
	}
	requireNoSecrets(t, formattedOutputs(formatCredential(canaryURL())), "value")
	cred := formatCredential(canaryURL())
	requireNoSecrets(t, formattedOutputs(&cred), "pointer")
}

func TestCredentialFormattingDropsPathQueryAndFragmentWithoutUserinfo(t *testing.T) {
	cred := formatCredential("https://gateway.example/" + formatPath +
		"?token=" + formatQuery + "#" + formatFrag)

	for name, out := range formattedOutputs(cred) {
		require.Contains(t, out, "https://gateway.example", name)
	}
	requireNoSecrets(t, formattedOutputs(cred), "value")
	requireNoSecrets(t, formattedOutputs(&cred), "pointer")
}

func TestCredentialFormattingPointerMatchesValue(t *testing.T) {
	cred := formatCredential("https://gateway.example/" + formatPath)

	require.Equal(t, cred.String(), cred.GoString())
	require.Equal(t, cred.String(), fmt.Sprintf("%v", &cred))
}

func TestCredentialFormattingUsesAPlaceholderForAURLThatDoesNotCheckOut(t *testing.T) {
	for _, stored := range []string{
		"https://" + formatUser + ":" + formatInfo + "@bad host/" + formatPath,
		"https://gateway.example;" + formatQuery,
		"%zz" + formatQuery,
		formatQuery,
		"",
	} {
		cred := formatCredential(stored)
		for name, out := range formattedOutputs(&cred) {
			require.Contains(t, out, GatewayLabelFallback, name+" "+stored)
		}
		requireNoSecrets(t, formattedOutputs(cred), stored)
		requireNoSecrets(t, formattedOutputs(&cred), stored)
	}
}

func TestCredentialFormattingHidesFieldsForEveryVerb(t *testing.T) {
	cred := formatCredential(canaryURL())

	for _, verb := range []string{"%d", "%08d", "%t", "%e", "%x", "%q", "%c", "%U", "%v", "%+v"} {
		for _, arg := range []any{cred, &cred, []Credential{cred}, map[string]Credential{"k": cred}} {
			out := fmt.Sprintf(verb, arg)
			for _, secret := range formatSecrets {
				require.NotContains(t, out, secret, verb)
			}
		}
	}
}

type holder struct {
	Name string
	Cred Credential
}

type quietHolder struct {
	name string
	cred Credential
	ptr  *Credential
	tok  Secret
	url  GatewayURL
}

// TestNestedCredentialsPrintSafely covers the paths that never call a method
// on the Credential: elements of slices and maps, fields of structs, and
// unexported fields, which fmt walks by reflection.
func TestNestedCredentialsPrintSafely(t *testing.T) {
	cred := formatCredential(canaryURL())
	shared := &cred
	var nilCred *Credential
	cases := map[string]any{
		"slice":              []Credential{cred, cred},
		"pointer slice":      []*Credential{shared, nilCred},
		"map of values":      map[string]Credential{"a": cred},
		"map of pointers":    map[string]*Credential{"a": shared, "b": nilCred},
		"map keyed by value": map[Secret]string{NewSecret(formatToken): "x"},
		"exported struct":    holder{Name: "n", Cred: cred},
		"struct pointer":     &holder{Name: "n", Cred: cred},
		"unexported struct": quietHolder{
			name: "n", cred: cred, ptr: shared,
			tok: NewSecret(formatToken), url: NewGatewayURL(canaryURL()),
		},
		"unexported pointer": &quietHolder{
			cred: cred, ptr: shared, tok: NewSecret(formatToken), url: NewGatewayURL(canaryURL()),
		},
		"nested slice in struct": struct{ Logins []Credential }{Logins: []Credential{cred}},
		"stored":                 Stored{Logins: []Credential{cred}},
		"secret":                 NewSecret(formatToken),
		"gateway url":            NewGatewayURL(canaryURL()),
		"any slice":              []any{cred, shared, NewSecret(formatToken)},
	}
	for name, value := range cases {
		requireNoSecrets(t, formattedOutputs(value), name)
	}
}

func TestNilCredentialPrintsAFixedPlaceholder(t *testing.T) {
	var cred *Credential

	require.Equal(t, nilPlaceholder, cred.String())
	require.Equal(t, nilPlaceholder, cred.GoString())
	require.Equal(t, nilPlaceholder, fmt.Sprintf("%v", cred))
	require.Equal(t, nilPlaceholder, fmt.Sprintf("%+v", cred))
	require.Equal(t, nilPlaceholder, fmt.Sprintf("%d", cred))
	require.Equal(t, slog.StringValue(nilPlaceholder), cred.LogValue())

	for name, out := range formattedOutputs(cred) {
		require.NotContains(t, out, "panic", name)
		require.NotContains(t, out, "PANIC", name)
		require.NotContains(t, out, "nil pointer", name)
		require.Contains(t, out, nilPlaceholder, name)
	}
}

func TestSecretAndGatewayURLKeepTheRawValueForReveal(t *testing.T) {
	require.Equal(t, formatToken, NewSecret(formatToken).Reveal())
	require.Equal(t, canaryURL(), NewGatewayURL(canaryURL()).Reveal())
	require.Empty(t, Secret{}.Reveal())
	require.True(t, Secret{}.IsZero())
	require.True(t, GatewayURL{}.IsZero())
	require.False(t, NewSecret("a").IsZero())
	require.True(t, NewSecret("a").Equal(NewSecret("a")))
	require.False(t, NewSecret("a").Equal(NewSecret("b")))
	require.False(t, NewSecret("a").Equal(Secret{}))
	require.True(t, NewGatewayURL("https://a").Equal(NewGatewayURL("https://a")))
	require.False(t, NewGatewayURL("https://a").Equal(NewGatewayURL("https://b")))
}

func TestZeroValuesPrintSafely(t *testing.T) {
	requireNoSecrets(t, formattedOutputs(Credential{}), "zero credential")
	requireNoSecrets(t, formattedOutputs(Secret{}), "zero secret")
	requireNoSecrets(t, formattedOutputs(GatewayURL{}), "zero url")
}

func TestEncodingACredentialNeverCarriesTheRawValues(t *testing.T) {
	cred := formatCredential(canaryURL())

	for name, out := range formattedOutputs([]Credential{cred}) {
		require.NotContains(t, out, formatToken, name)
	}
	text, err := NewSecret(formatToken).MarshalText()
	require.NoError(t, err)
	require.Equal(t, secretPlaceholder, string(text))
	text, err = NewGatewayURL(canaryURL()).MarshalText()
	require.NoError(t, err)
	require.Equal(t, "https://gateway.example:8443", string(text))
}

func TestDirectStringCallsHideTheValues(t *testing.T) {
	secret, url := NewSecret(formatToken), NewGatewayURL(canaryURL())

	require.Equal(t, secretPlaceholder, secret.String())
	require.Equal(t, secretPlaceholder, secret.GoString())
	require.Equal(t, "https://gateway.example:8443", url.String())
	require.Equal(t, "https://gateway.example:8443", url.GoString())
	require.Equal(t, slog.StringValue(secretPlaceholder), secret.LogValue())
	require.Equal(t, slog.StringValue("https://gateway.example:8443"), url.LogValue())
}

func TestCredentialLogValueOfAPointerHasNoToken(t *testing.T) {
	cred := formatCredential(canaryURL())
	value := cred.LogValue()

	require.Equal(t, slog.KindGroup, value.Kind())
	for _, attr := range value.Group() {
		require.NotContains(t, attr.Key, "token")
		require.NotContains(t, attr.Value.Resolve().String(), formatToken)
	}
}
