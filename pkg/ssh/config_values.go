package ssh

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"github.com/devsy-org/devsy/pkg/log"
)

var sshUserPattern = regexp.MustCompile(`^[\p{L}\p{N}_.][\p{L}\p{N}_.@:+-]*$`)

const proxyCommandMetaCharacters = "\"`$\\%"

func checkHostValues(params addHostParams) (addHostParams, error) {
	if params.user != "" && !isSafeSSHUser(params.user) {
		return params, fmt.Errorf("refusing to write user %q to the SSH config", params.user)
	}
	if !isSafeProxyCommandValue(params.workdir) {
		log.Warnf(
			"leaving the working directory %q out of the SSH config: it contains unsafe characters",
			params.workdir,
		)
		params.workdir = ""
	}
	if !isSafeHostName(params.preferredHost) {
		return params, fmt.Errorf(
			"refusing to write host %q to the SSH config", params.preferredHost)
	}
	return params, nil
}

func isSafeHostName(host string) bool {
	return isSafeProxyCommandValue(host) && !strings.ContainsFunc(host, unicode.IsSpace)
}

func isSafeSSHUser(user string) bool {
	return sshUserPattern.MatchString(user)
}

func isSafeProxyCommandValue(value string) bool {
	return !strings.ContainsAny(value, proxyCommandMetaCharacters) &&
		!strings.ContainsFunc(value, unicode.IsControl)
}
