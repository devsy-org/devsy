package ssh

import (
	"errors"
	"fmt"
	"io/fs"
	"slices"
	"strings"
)

const (
	workdirOption    = ` --workdir "`
	userOption       = " --user "
	userLineKeyword  = "  User "
	proxyLineKeyword = "  ProxyCommand "
)

type RepairResult struct {
	Rewritten []string
	Removed   []string
}

func (r RepairResult) Changed() bool {
	return len(r.Rewritten)+len(r.Removed) > 0
}

func RepairConfig(path string) (RepairResult, error) {
	target, err := resolveSymlinkTarget(path)
	if err != nil {
		return RepairResult{}, err
	}

	lines, err := readConfigLines(target)
	if errors.Is(err, fs.ErrNotExist) {
		return RepairResult{}, nil
	}
	if err != nil {
		return RepairResult{}, fmt.Errorf("read ssh config: %w", err)
	}
	if _, result := repairLines(lines); !result.Changed() {
		return result, nil
	}

	unlock, err := lockConfigFile(target)
	if err != nil {
		return RepairResult{}, err
	}
	defer unlock()

	lines, err = readConfigLines(target)
	if err != nil {
		return RepairResult{}, fmt.Errorf("read ssh config: %w", err)
	}
	repaired, result := repairLines(lines)
	if !result.Changed() {
		return result, nil
	}
	if err := writeSSHConfig(target, strings.Join(repaired, "\n")); err != nil {
		return RepairResult{}, err
	}
	return result, nil
}

func repairLines(lines []string) ([]string, RepairResult) {
	var result RepairResult
	kept := make([]string, 0, len(lines))
	for i := 0; i < len(lines); i++ {
		host, isStart := strings.CutPrefix(strings.TrimSpace(lines[i]), MarkerStartPrefix)
		end := -1
		if isStart {
			end = lastBlockEnd(lines, i, host)
		}
		if end < 0 {
			kept = append(kept, lines[i])
			continue
		}

		block := slices.Clone(lines[i : end+1])
		switch {
		case isBrokenBlock(block, host):
			result.Removed = append(result.Removed, host)
		case removeUnsafeWorkdir(block):
			result.Rewritten = append(result.Rewritten, host)
			kept = append(kept, block...)
		default:
			kept = append(kept, block...)
		}
		i = end
	}
	return kept, result
}

func lastBlockEnd(lines []string, start int, host string) int {
	end := -1
	for i := start + 1; i < len(lines); i++ {
		switch strings.TrimSpace(lines[i]) {
		case MarkerEndPrefix + host:
			end = i
		case MarkerStartPrefix + host:
			return end
		}
	}
	return end
}

func isBrokenBlock(block []string, host string) bool {
	lines := make([]string, len(block))
	for i, line := range block {
		lines[i] = strings.TrimRight(line, "\r")
	}

	return countLines(lines, isSSHSectionStart) > 1 ||
		countLines(lines, hasPrefix(userLineKeyword)) > 1 ||
		countLines(lines, hasPrefix(proxyLineKeyword)) > 1 ||
		countLines(lines, func(line string) bool {
			return strings.TrimSpace(line) == MarkerEndPrefix+host
		}) > 1 ||
		hasUnsafeLine(lines)
}

func countLines(lines []string, match func(string) bool) int {
	count := 0
	for _, line := range lines {
		if match(line) {
			count++
		}
	}
	return count
}

func hasPrefix(prefix string) func(string) bool {
	return func(line string) bool { return strings.HasPrefix(line, prefix) }
}

func hasUnsafeLine(lines []string) bool {
	for i, line := range lines {
		if user, ok := strings.CutPrefix(line, userLineKeyword); ok && !isSafeSSHUser(user) {
			return true
		}
		if strings.HasPrefix(line, proxyLineKeyword) && isBrokenProxyCommand(line, lines[i+1:]) {
			return true
		}
	}
	return false
}

func isBrokenProxyCommand(line string, following []string) bool {
	if !strings.Contains(line, " workspace ssh --stdio ") {
		return false
	}
	if len(following) == 0 || !strings.HasPrefix(following[0], userLineKeyword) {
		return true
	}
	if _, value, ok := strings.Cut(line, workdirOption); ok && !strings.Contains(value, `"`) {
		return true
	}

	_, target, ok := strings.Cut(line, userOption)
	if !ok {
		return false
	}
	target, _, _ = strings.Cut(target, " --")
	fields := strings.Fields(target)
	return len(fields) != 2 || !isSafeSSHUser(fields[0])
}

func removeUnsafeWorkdir(block []string) bool {
	for i, line := range block {
		if !strings.HasPrefix(line, proxyLineKeyword) {
			continue
		}
		head, value, ok := strings.Cut(line, workdirOption)
		closing := strings.LastIndex(value, `"`)
		if !ok || closing < 0 || isSafeProxyCommandValue(value[:closing]) {
			continue
		}
		block[i] = head + value[closing+1:]
		return true
	}
	return false
}
