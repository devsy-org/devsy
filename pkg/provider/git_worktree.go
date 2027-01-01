package provider

import "fmt"

type GitWorktreeAccess string

const (
	GitWorktreeAccessLimited GitWorktreeAccess = "limited"
	GitWorktreeAccessFull    GitWorktreeAccess = "full"
	GitWorktreeAccessNone    GitWorktreeAccess = "none"
)

func (a *GitWorktreeAccess) String() string {
	return string(*a)
}

func (a *GitWorktreeAccess) Set(value string) error {
	switch access := GitWorktreeAccess(value); access {
	case GitWorktreeAccessLimited, GitWorktreeAccessFull, GitWorktreeAccessNone:
		*a = access
		return nil
	default:
		return fmt.Errorf("must be limited, full or none, not %q", value)
	}
}

func (a *GitWorktreeAccess) Type() string {
	return "limited|full|none"
}
