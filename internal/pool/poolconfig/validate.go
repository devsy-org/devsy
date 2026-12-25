package poolconfig

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/devsy-org/devsy/internal/git"
	"github.com/devsy-org/devsy/internal/secrets"
)

const (
	// maxPoolNameLength keeps "p-<pool>-<10 chars>" within the 48 character
	// workspace ID limit.
	maxPoolNameLength = 32
	maxNameLength     = 63

	errRepoCredentials = "must not contain credentials; use a credential grant"
	errRepoURL         = "must be a valid repository URL"
	errRepoQuery       = "must not contain a query or fragment"
	scpPrefix          = "git@"
	errEnvName         = "names must start with a letter or underscore and contain only " +
		"letters, digits and underscores"
)

var (
	namePattern       = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	rootedPathPattern = regexp.MustCompile(`^([A-Za-z]:|/)`)
	// A lowercase login name of at most 32 characters, so mixed-case or long
	// pasted tokens do not pass.
	sshUserPattern = regexp.MustCompile(`^[a-z_][a-z0-9._-]{0,31}$`)
	// badRefPattern follows git check-ref-format with one-level names
	// allowed, and also refuses a leading - that git would read as an option.
	badRefPattern = regexp.MustCompile(`[\x00-\x20\x7f~^:?*[\\]|\.\.|@\{|^-|^@$|\.$`)
	// reservedEnvNames are set by the pool or would break credential delivery,
	// egress or TLS trust.
	reservedEnvNames = []string{
		"HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY", "FTP_PROXY",
		"GH_TOKEN", "GITHUB_TOKEN", "GH_ENTERPRISE_TOKEN", "GITHUB_ENTERPRISE_TOKEN", "GH_HOST",
		"GH_CONFIG_DIR", "GITHUB_API_URL", "GITHUB_SERVER_URL",
		"GIT_ASKPASS", "SSH_ASKPASS", "GIT_PROXY_COMMAND", "GIT_SSH_COMMAND", "GIT_SSH",
		"GIT_EXEC_PATH", "SSL_CERT_FILE", "SSL_CERT_DIR", "CURL_CA_BUNDLE", "REQUESTS_CA_BUNDLE",
		"NODE_EXTRA_CA_CERTS", "NODE_TLS_REJECT_UNAUTHORIZED",
		"DEVSY_SESSION_ID",
	}
	reservedEnvPrefixes = []string{"GIT_CONFIG", "GIT_SSL"}
)

type fieldError struct {
	at  fieldPath
	msg string
}

// fieldErrors collects every problem so one validate run reports them all.
type fieldErrors []fieldError

func (e *fieldErrors) add(path, format string, args ...any) {
	e.addAt(fieldPath{key: path, shown: path}, format, args...)
}

func (e *fieldErrors) addAt(at fieldPath, format string, args ...any) {
	*e = append(*e, fieldError{at: at, msg: fmt.Sprintf(format, args...)})
}

// join adds the source line of each path that has one.
func (e *fieldErrors) join(lines map[string]int) error {
	errs := make([]error, 0, len(*e))
	for _, f := range *e {
		if line, ok := lines[f.at.key]; ok {
			errs = append(errs, fmt.Errorf("%s (line %d): %s", f.at.shown, line, f.msg))
		} else {
			errs = append(errs, fmt.Errorf("%s: %s", f.at.shown, f.msg))
		}
	}
	return errors.Join(errs...)
}

// Validate checks a defaulted pool and returns every problem found.
func (p *Pool) Validate() error {
	return p.validate(nil)
}

func (p *Pool) validate(lines map[string]int) error {
	var errs fieldErrors
	if p.APIVersion != APIVersion {
		errs.add("apiVersion", "must be %q", APIVersion)
	}
	if p.Kind != Kind {
		errs.add("kind", "must be %q", Kind)
	}
	validateName(&errs, "metadata.name", p.Metadata.Name, maxPoolNameLength)
	p.Spec.validateSource(&errs)
	p.Spec.validateCapacity(&errs)
	p.Spec.validateLifecycle(&errs)
	p.Spec.validateEgress(&errs)
	p.Spec.validateAgents(&errs)
	routes := p.Spec.validateCredentials(&errs)
	p.Spec.validateAgentGrants(&errs, routes)
	p.Spec.validateAudit(&errs)
	_, limitErr := resolveLimits(p.Spec.Workspace.Limits, lines)
	return errors.Join(errs.join(lines), limitErr)
}

// ValidPoolName reports whether name is a valid pool name, which is also the
// directory name of the pool's state and part of every session ID.
func ValidPoolName(name string) bool {
	return namePattern.MatchString(name) && len(name) <= maxPoolNameLength
}

func validateName(errs *fieldErrors, path, name string, maxLen int) {
	validateNameAt(errs, fieldPath{key: path, shown: path}, name, maxLen)
}

func validateNameAt(errs *fieldErrors, at fieldPath, name string, maxLen int) {
	if !namePattern.MatchString(name) || len(name) > maxLen {
		errs.addAt(at, "must be 1 to %d lowercase letters, digits or dashes, starting and "+
			"ending with a letter or digit", maxLen)
	}
}

// escapesRepo also refuses rooted and drive paths, which filepath.IsAbs
// accepts as relative on Windows, and backslashes, which name a different
// file on Linux than on Windows.
func escapesRepo(path string) bool {
	clean := filepath.ToSlash(filepath.Clean(path))
	return strings.Contains(path, `\`) || filepath.IsAbs(path) ||
		rootedPathPattern.MatchString(path) || clean == ".." || strings.HasPrefix(clean, "../")
}

// repoError finds a token pasted into the repository reference, which would
// otherwise reach the policy hash, audit records and logs. It checks the
// reference the way workspaces read it, after git.NormalizeRepository strips
// git: and the @branch suffix and reads a bare host as https, so
// user@host/repo carries https userinfo. Only an ssh login name such as git
// may come before an @. Messages never include the value.
func repoError(repo string) string {
	if strings.IndexFunc(repo, isSpaceOrControl) >= 0 {
		return errRepoURL
	}
	normalized := git.NormalizeRepository(repo).Repository
	if rest, ok := strings.CutPrefix(normalized, scpPrefix); ok {
		if msg := scpError(repo, rest); msg != "" {
			return msg
		}
		return repoTargetError(repo, normalized)
	}
	// The raw text is checked too: NormalizeRepository reads
	// https://user:token@host/a as repository https://user:token and branch
	// host/a.
	if hasURLCredentials(normalized) || hasURLCredentials(strings.TrimPrefix(repo, "git:")) {
		return errRepoCredentials
	}
	if strings.ContainsAny(repo, "?#") {
		return errRepoQuery
	}
	if !isRepoURL(normalized) {
		return errRepoURL
	}
	return repoTargetError(repo, normalized)
}

// isRepoURL refuses backslashes, which git and url.Parse read differently,
// so https:/\user@host/x cannot pass as a URL for host https, and a host
// ending in a colon, left by a mis-cased or single-slash scheme.
func isRepoURL(ref string) bool {
	u, err := url.Parse(ref)
	return err == nil && !strings.Contains(ref, `\`) && !strings.HasSuffix(u.Host, ":") &&
		(u.Host != "" || u.Scheme == "file")
}

func isSpaceOrControl(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsControl(r)
}

// hasURLCredentials reads the text directly, since a token can make the
// reference fail to parse as a URL. Only an @ in the authority counts, so
// paths such as /scm/@team/repo stay valid. Extra leading slashes are
// skipped because //user@host normalizes to https:////user@host. A nested
// or mis-cased prefix such as git:git:https://user@host or SSH://user@host
// leaves a scheme other than ssh in front of the userinfo.
func hasURLCredentials(ref string) bool {
	scheme, rest, found := strings.Cut(ref, "://")
	if !found {
		scheme, rest = "https", ref
	}
	if scheme != "file" {
		rest = strings.TrimLeft(rest, "/")
	}
	authority, _, _ := strings.Cut(rest, "/")
	userinfo, _, found := strings.CutLast(authority, "@")
	if !found {
		return false
	}
	if scheme != "ssh" {
		return true
	}
	// git decodes the login before handing it to ssh.
	user, err := url.PathUnescape(userinfo)
	return err != nil || !sshUserPattern.MatchString(user)
}

// scpError checks host:path after the git@ of an scp-style reference.
func scpError(repo, rest string) string {
	host, path, ok := strings.Cut(rest, ":")
	if strings.Contains(host, "@") {
		return errRepoCredentials
	}
	if strings.ContainsAny(repo, "?#") {
		return errRepoQuery
	}
	if !ok || host == "" || path == "" || strings.Contains(host, `\`) {
		return errRepoURL
	}
	return ""
}

func isValidRef(ref string) bool {
	if badRefPattern.MatchString(ref) {
		return false
	}
	for part := range strings.SplitSeq(ref, "/") {
		if part == "" || strings.HasPrefix(part, ".") || strings.HasSuffix(part, ".lock") {
			return false
		}
	}
	return true
}

func (s *Spec) validateSource(errs *fieldErrors) {
	if s.Source.Repo == "" {
		errs.add("spec.source.repo", "is required")
	} else if msg := repoError(s.Source.Repo); msg != "" {
		errs.add("spec.source.repo", "%s", msg)
	}
	if ref := s.Source.Ref; ref != "" && !isValidRef(ref) {
		errs.add("spec.source.ref", "must be a valid git ref name and must not start with -")
	}
	if path := s.Source.DevcontainerPath; path != "" && escapesRepo(path) {
		errs.add(
			"spec.source.devcontainerPath",
			"must be a relative path with / separators that stays inside the repository",
		)
	}
	if s.Provider.Name == "" {
		errs.add("spec.provider.name", "is required")
	}
}

func (s *Spec) validateCapacity(errs *fieldErrors) {
	c := s.Capacity
	if c.MaxConcurrent < 1 {
		errs.add("spec.capacity.maxConcurrent", "must be at least 1")
	}
	if c.MaxQueued < 0 {
		errs.add("spec.capacity.maxQueued", "must not be negative")
	}
	if c.Warm < 0 || c.Warm > c.MaxConcurrent {
		errs.add("spec.capacity.warm", "must be between 0 and maxConcurrent")
	}
}

func (s *Spec) validateLifecycle(errs *fieldErrors) {
	l := s.Lifecycle
	if l.TTL.Duration <= 0 {
		errs.add("spec.lifecycle.ttl", "must be positive")
	}
	checks := []struct {
		path  string
		value Duration
	}{
		{"spec.lifecycle.spawnTimeout", l.SpawnTimeout},
		{"spec.lifecycle.idleTimeout", l.IdleTimeout},
		{"spec.lifecycle.jobTimeout", l.JobTimeout},
	}
	for _, c := range checks {
		if c.value.Duration <= 0 || c.value.Duration > l.TTL.Duration {
			errs.add(c.path, "must be positive and not longer than ttl")
		}
	}
}

func (s *Spec) validateAgents(errs *fieldErrors) {
	if len(s.Agents) == 0 {
		errs.add("spec.agents", "must define at least one agent")
	}
	for _, name := range sortedKeys(s.Agents) {
		agent := s.Agents[name]
		path := agentPath(name)
		validateNameAt(errs, path, name, maxNameLength)
		if len(agent.Command) == 0 || agent.Command[0] == "" {
			errs.addAt(path.field("command"), "is required")
		}
		for _, key := range sortedKeys(agent.Env) {
			switch {
			case secrets.ValidateName(key) != nil:
				errs.addAt(envPath(path, key), errEnvName)
			case isReservedEnvName(key):
				errs.addAt(reservedEnvPath(path, key),
					"is set by the pool and cannot be overridden")
			}
		}
	}
}

// duplicates lists the index of each item whose key repeats an earlier one.
func duplicates[T any](items []T, key func(T) string) []int {
	var out []int
	seen := make(map[string]bool, len(items))
	for i, item := range items {
		k := key(item)
		if seen[k] {
			out = append(out, i)
		}
		seen[k] = true
	}
	return out
}

// addDuplicates never shows the repeated value.
func addDuplicates(errs *fieldErrors, at fieldPath, indexes []int, what string) {
	for _, i := range indexes {
		errs.addAt(at.index(i), "duplicates another %s", what)
	}
}

func plainPath(path string) fieldPath {
	return fieldPath{key: path, shown: path}
}

func identity(s string) string {
	return s
}

// sortedKeys keeps the error order the same from run to run.
func sortedKeys[V any](m map[string]V) []string {
	return slices.Sorted(maps.Keys(m))
}

// agentPath never shows the name: a pasted token can be a valid agent name.
// The line still points at the agent.
func agentPath(name string) fieldPath {
	return fieldPath{key: "spec.agents", shown: "spec.agents"}.entry(name, hiddenKey)
}

// reservedEnvPath shows only an exact reserved name, which cannot be a
// secret; a name that matched a prefix may carry pasted text after it.
func reservedEnvPath(agent fieldPath, key string) fieldPath {
	if slices.Contains(reservedEnvNames, strings.ToUpper(key)) {
		return agent.field("env").entry(key, key)
	}
	return envPath(agent, key)
}

// envPath never shows the name: a token can look like a valid env name.
func envPath(agent fieldPath, key string) fieldPath {
	return agent.field("env").entry(key, hiddenKey)
}

func isReservedEnvName(name string) bool {
	upper := strings.ToUpper(name)
	return slices.Contains(reservedEnvNames, upper) ||
		slices.ContainsFunc(reservedEnvPrefixes, func(p string) bool {
			return strings.HasPrefix(upper, p)
		})
}

func (s *Spec) validateAudit(errs *fieldErrors) {
	if s.Audit.RetainDays < 1 {
		errs.add("spec.audit.retainDays", "must be at least 1")
	}
	if s.Audit.Dir != "" && !filepath.IsAbs(s.Audit.Dir) {
		errs.add("spec.audit.dir", "must be an absolute path")
	}
}
