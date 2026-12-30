package config

import (
	"maps"
	"regexp"
	"slices"
	"strings"
)

func RemoteEnvironment(result *Result, probed map[string]string) map[string]string {
	env := make(map[string]string, len(probed))
	maps.Copy(env, probed)
	if result == nil || result.MergedConfig == nil {
		return env
	}
	remote := result.MergedConfig.RemoteEnv
	for key, value := range remote {
		if value == nil {
			delete(env, key)
		} else {
			env[key] = *value
		}
	}
	if result.DefaultRemotePath {
		MergePATH(env, remote, probed, GetRemoteUser(result))
	}
	return env
}

func MergePATH(
	retEnv map[string]string,
	remoteEnv map[string]*string,
	probedEnv map[string]string,
	remoteUser string,
) {
	remotePath, remoteOk := remoteEnv["PATH"]
	if !remoteOk {
		return
	}
	// nil PATH means unset - already handled by the delete above.
	if remotePath == nil {
		return
	}
	probedPath, probeOk := probedEnv["PATH"]
	if !probeOk {
		return
	}
	sbinRegex := regexp.MustCompile(`/sbin(/|$)`)
	probedTokens := strings.Split(probedPath, ":")
	insertAt := 0
	for e := range strings.SplitSeq(*remotePath, ":") {
		i := slices.Index(probedTokens, e)
		if i == -1 {
			if remoteUser == "root" || !sbinRegex.MatchString(e) {
				probedTokens = slices.Insert(probedTokens, insertAt, e)
				insertAt++
			}
		} else {
			insertAt = i + 1
		}
	}
	retEnv["PATH"] = strings.Join(probedTokens, ":")
}
