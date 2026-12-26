package land

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
)

func (l *lander) checkedOut(ref string) bool {
	worktrees, _ := git(l.req.Repo, "worktree", "list", "--porcelain")
	return slices.Contains(strings.Split(worktrees, "\n"), "branch "+ref)
}

func (l *lander) fitsBatch(tip, commit string) bool {
	base, err := git(l.req.Repo, "merge-base", tip, commit)
	if err != nil || base == commit {
		return false
	}
	return l.req.AllowContract || !l.touchesChecks(base, commit)
}

func (l *lander) touchesChecks(base, commit string) bool {
	changed, err := git(l.req.Repo, "diff", "--no-renames", "--name-only", "-z", base, commit)
	return err != nil || slices.ContainsFunc(
		strings.Split(changed, "\x00"),
		func(f string) bool { return strings.HasPrefix(f, ".devsy/") },
	)
}

func (l *lander) checks(tip string) ([]Check, error) {
	if len(l.req.Checks) > 0 {
		return l.req.Checks, nil
	}
	raw, err := git(l.req.Repo, "show", tip+":.devsy/delivery.json")
	if err != nil {
		return nil, err
	}
	var contract struct {
		Test   string  `json:"test"`
		Checks []Check `json:"checks"`
	}
	if err := json.Unmarshal([]byte(raw), &contract); err != nil {
		return nil, err
	}
	var checks []Check
	if contract.Test != "" {
		checks = append(checks, Check{Name: "test", Run: contract.Test})
	}
	for _, check := range contract.Checks {
		if check.Stage != "live" {
			checks = append(checks, check)
		}
	}
	return checks, nil
}

func (l *lander) since(base, tip string) []Landing {
	commits, err := git(l.req.Repo, "rev-list", "--first-parent", "--reverse", tip, "^"+base)
	if err != nil || commits == "" {
		return nil
	}
	var since []Landing
	for commit := range strings.SplitSeq(commits, "\n") {
		landing := Landing{Tip: commit}
		message, _ := git(l.req.Repo, "log", "-1", "--format=%B", commit)
		subject, body, _ := strings.Cut(message, "\n")
		landing.Task = strings.TrimPrefix(subject, "Add ")
		landing.Goal = strings.TrimSpace(body)
		if second, err := git(l.req.Repo, "rev-parse", "--verify", "-q", commit+"^2"); err == nil {
			landing.Result = second
		}
		if when, err := git(l.req.Repo, "log", "-1", "--format=%cI", commit); err == nil {
			landing.At, _ = time.Parse(time.RFC3339, when)
		}
		files, _ := git(l.req.Repo, "diff", "--name-only", commit+"^1", commit)
		if files != "" {
			landing.Files = strings.Split(files, "\n")
		}
		since = append(since, landing)
	}
	return since
}

func (l *lander) whoTouched(files []string) string {
	var who []string
	for _, landing := range l.record.Since {
		if slices.ContainsFunc(
			landing.Files,
			func(f string) bool { return slices.Contains(files, f) },
		) {
			who = append(who, landing.Task)
		}
	}
	if len(who) == 0 {
		return ""
	}
	return " (by " + strings.Join(who, ", ") + ")"
}

func (l *lander) refSpace() string {
	digest := sha256.Sum256([]byte(l.req.Onto))
	return "refs/devsy/land/" + hex.EncodeToString(digest[:16]) + "/"
}

func (l *lander) prepare(tip string, results ...string) error {
	repo := l.req.Repo
	for i, result := range results {
		if _, err := git(
			repo,
			"update-ref",
			fmt.Sprintf("%sresult-%d", l.refSpace(), i),
			result,
		); err != nil {
			return err
		}
	}
	if _, err := git(repo, "update-ref", l.refSpace()+"tip", tip); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(l.scratch, ".git")); err != nil {
		_ = os.RemoveAll(l.scratch)
		top, topErr := git(repo, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if topErr != nil {
			return topErr
		}
		if _, err := git(l.dir, "clone", "-q", "--no-checkout", top, l.scratch); err != nil {
			return err
		}
	}
	_, _ = git(l.scratch, "merge", "--abort")
	if _, err := git(
		l.scratch,
		"fetch",
		"-q",
		"origin",
		"+"+l.refSpace()+"*:"+l.refSpace()+"*",
	); err != nil {
		return err
	}
	return l.reset(tip)
}

func (l *lander) reset(commit string) error {
	if _, err := git(l.scratch, "checkout", "-q", "-f", "--detach", commit); err != nil {
		return err
	}
	_, err := git(l.scratch, "clean", "-qfdx")
	return err
}

func (l *lander) merge(result string) []string {
	label := l.req.Task
	if label == "" {
		label = short(result)
	}
	if _, err := git(
		l.scratch,
		"merge",
		"-q",
		"--no-ff",
		"--no-edit",
		"-m",
		"Add "+label,
		"-m",
		l.req.Goal,
		result,
	); err == nil {
		return nil
	}
	files, _ := git(l.scratch, "diff", "--name-only", "--diff-filter=U")
	_, _ = git(l.scratch, "merge", "--abort")
	if files == "" {
		return []string{"(the merge failed without naming a file)"}
	}
	return strings.Split(files, "\n")
}

func (l *lander) runChecks(
	ctx context.Context,
	checks []Check,
	label string,
) (failed Check, out string, ok bool) {
	for _, check := range checks {
		name := fmt.Sprintf(
			"%s-%s-%s.log",
			time.Now().UTC().Format("150405.000"),
			label,
			fileSafe(check.Name),
		)
		logFile := filepath.Join(l.dir, "logs", name)
		l.record.Evidence = append(l.record.Evidence, logFile)
		out, code, err := l.run(ctx, check.Run, logFile)
		if err != nil || code != 0 {
			return check, out, false
		}
	}
	return Check{}, "", true
}

func fileSafe(name string) string {
	return strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsDigit(r) {
			return r
		}
		return '_'
	}, name)
}

func (l *lander) advance(tip string) (candidate string, moved bool, err error) {
	if candidate, err = git(l.scratch, "rev-parse", "HEAD"); err != nil {
		return "", false, err
	}
	if _, err = git(
		l.scratch,
		"push",
		"-q",
		"-f",
		"origin",
		candidate+":"+l.refSpace()+"candidate",
	); err != nil {
		return "", false, err
	}
	if _, err = git(l.req.Repo, "merge-base", "--is-ancestor", tip, candidate); err != nil {
		return "", false, fmt.Errorf("the checked result does not contain %s: %w", short(tip), err)
	}
	return candidate, l.swap(candidate, tip), nil
}

func (l *lander) swap(candidate, tip string) bool {
	_, err := git(l.req.Repo, "update-ref", "refs/heads/"+l.req.Onto, candidate, tip)
	return err == nil
}
