package goal

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/internal/batch"
)

const noFetch = "GIT_NO_LAZY_FETCH=1"

func FullCommitID(value string) bool {
	const sha1Length, sha256Length = 40, 64
	return (len(value) == sha1Length || len(value) == sha256Length) && batch.IsObject(value)
}

func (v Verification) Accepts(requireDelivered bool, commit string) bool {
	if !v.Matches {
		return false
	}
	if commit != "" {
		return v.Outcome == OutcomeDelivered && v.Commit == commit
	}
	return !requireDelivered || v.Outcome == OutcomeDelivered
}

func VerifyRef(ctx context.Context, repo, id string) (Verification, error) {
	if problem := nameProblem(Task{ID: id}); problem != "" {
		return Verification{}, errors.New(problem)
	}
	ref := "refs/devsy/goals/" + id + "/evidence"
	oid, err := isolatedGit(ctx, repo, []string{noFetch}, "show-ref", "--verify", "--hash", ref)
	if err != nil {
		return Verification{}, fmt.Errorf("read evidence ref %s: %w", ref, err)
	}
	data, err := gitOutput(
		isolatedGitCommand(ctx, repo, []string{noFetch}, "cat-file", "blob", oid+":"+recordFile),
	)
	if err != nil {
		return Verification{}, fmt.Errorf("read saved goal record: %w", err)
	}
	var record Record
	if err := json.Unmarshal([]byte(data), &record); err != nil {
		return Verification{}, fmt.Errorf("decode saved goal record: %w", err)
	}
	if record.ID != id {
		return Verification{}, errors.New("saved record does not match the requested goal ID")
	}
	verdict, err := verifyRecord(refEvidence(ctx, repo, oid), &record)
	if ctx.Err() != nil {
		return Verification{}, ctx.Err()
	}
	return verdict, err
}

func refEvidence(ctx context.Context, repo, oid string) evidenceHash {
	return func(path string) (string, error) {
		path = filepath.ToSlash(path)
		if !fs.ValidPath(path) || strings.ContainsRune(path, 0) {
			return "", fs.ErrInvalid
		}
		cmd := isolatedGitCommand(ctx, repo, []string{noFetch}, "cat-file", "blob", oid+":"+path)
		h := sha256.New()
		cmd.Stdout = h
		if err := cmd.Run(); err != nil {
			return "", err
		}
		return hex.EncodeToString(h.Sum(nil)), nil
	}
}
