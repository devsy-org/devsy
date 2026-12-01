package daemon

import (
	"bufio"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const pingJSON = `{"v":1,"op":"ping"}`

func parseRequest(input string) (request, error) {
	return readRequest(bufio.NewReaderSize(strings.NewReader(input), maxRequestLine+2))
}

func TestRequestLine(t *testing.T) {
	const wireCap = 64 << 10
	atCap := pingJSON + strings.Repeat(" ", wireCap-len(pingJSON))
	for name, input := range map[string]string{
		"oversize":     atCap + " \n",
		"no newline":   pingJSON,
		"invalid JSON": "{]\n",
		"unknown":      `{"v":1,"op":"ping","unknown":1}` + "\n",
		"trailing":     pingJSON + "{}\n",
		"invalid UTF8": `{"v":1,"op":"` + "\xff\"}\n",
		"version":      `{"v":2,"op":"ping"}` + "\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseRequest(input)
			require.ErrorIs(t, err, errRequest)
		})
	}
	got, err := parseRequest(atCap + "\n")
	require.NoError(t, err)
	require.Equal(t, "ping", got.Op)
}

func TestReservedRequestEnv(t *testing.T) {
	for _, name := range []string{
		"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy",
		"ALL_PROXY", "all_proxy", "NO_PROXY", "no_proxy", "DEVSY_X",
		"FTP_PROXY", "ftp_proxy", "Http_Proxy", "devsy_x",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := parseRequest(fmt.Sprintf(
				"{\"v\":1,\"op\":\"run\",\"agent\":{\"env\":{%q:\"value\"}}}\n", name,
			))
			require.ErrorIs(t, err, errReservedEnv)
			require.NotContains(t, err.Error(), name)
		})
	}
}

func TestInvalidRequestEnvNames(t *testing.T) {
	for name, envName := range map[string]string{
		"empty":         "",
		"equals":        "NAME=value",
		"leading equal": "=A",
		"nul":           "A\x00B",
		"control 0x01":  "A\x01B",
		"control 0x1f":  "A\x1fB",
		"newline":       "A\nB",
		"delete 0x7f":   "A\x7fB",
		"space":         "A B",
		"tab":           "A\tB",
		"nbsp":          "A\u00a0B",
		"dot":           "A.B",
		"dash":          "A-B",
		"leading digit": "1A",
		"non-ascii":     "\u00e9t\u00e9",
	} {
		t.Run(name, func(t *testing.T) {
			req := request{Agent: agentCommand{Env: map[string]string{envName: "value"}}}
			err := req.validateEnv()
			require.ErrorIs(t, err, errEnv)
		})
	}
}

func TestValidRequestEnvNames(t *testing.T) {
	for _, envName := range []string{"PATH", "A_1", "a_b", "_X", "x9"} {
		t.Run(envName, func(t *testing.T) {
			req := request{Agent: agentCommand{Env: map[string]string{envName: "value"}}}
			require.NoError(t, req.validateEnv())
		})
	}
}

func TestInvalidEnvNameOverTheWire(t *testing.T) {
	for _, wire := range []string{`""`, `"A\u0001B"`, `"A\u007fB"`, `"A=B"`, `"A\u0000B"`, `"A\u0085B"`, `"A\u00e9B"`} {
		_, err := parseRequest(
			`{"v":1,"op":"run","agent":{"env":{` + wire + `:"v"}}}` + "\n",
		)
		require.ErrorIs(t, err, errEnv, wire)
	}
}
