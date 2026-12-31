package goal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/internal/batch"
)

var ErrBundleShallowClone = errors.New(
	"the repository is a shallow clone, so a bundle would miss history: " +
		"run git fetch --unshallow there, then try again",
)

type BundleRequest struct {
	ID     string
	Commit string
	Output string
}

type DeliveryBundle struct {
	ID             string `json:"id"`
	Commit         string `json:"commit"`
	EvidenceRef    string `json:"evidenceRef"`
	EvidenceCommit string `json:"evidenceCommit"`
	Branch         string `json:"branch"`
	Path           string `json:"path"`
}

func ExportDelivery(
	ctx context.Context,
	repository string,
	req BundleRequest,
) (*DeliveryBundle, error) {
	if err := req.validate(repository); err != nil {
		return nil, err
	}
	path, err := filepath.Abs(req.Output)
	if err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "devsy-delivery-")
	if err != nil {
		return nil, err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	bundle := &DeliveryBundle{
		ID: req.ID, Commit: req.Commit, Path: path,
		EvidenceRef: "refs/devsy/goals/" + req.ID + "/evidence", Branch: "goal/" + req.ID,
	}
	if err := bundle.prepare(ctx, repository, dir); err != nil {
		return nil, err
	}
	if err := bundle.publish(ctx, dir); err != nil {
		return nil, err
	}
	return bundle, nil
}

func (req BundleRequest) validate(repository string) error {
	if problem := nameProblem(Task{ID: req.ID}); problem != "" {
		return errors.New(problem)
	}
	if repository == "" || req.Output == "" {
		return errors.New("a local repository and output file are required")
	}
	if !batch.IsObject(req.Commit) || (len(req.Commit) != 40 && len(req.Commit) != 64) {
		return errors.New("supply the full delivered commit ID with --require-commit")
	}
	return nil
}

func (b *DeliveryBundle) prepare(ctx context.Context, repo, dir string) error {
	if err := requireFullHistory(ctx, repo); err != nil {
		return err
	}
	objects, err := isolatedGit(
		ctx,
		repo,
		[]string{noFetch},
		"rev-parse",
		"--path-format=absolute",
		"--git-path",
		"objects",
	)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(objects) || strings.ContainsAny(objects, "\r\n") {
		return errors.New("invalid Git object path")
	}
	oid, err := isolatedGit(
		ctx,
		repo,
		[]string{noFetch},
		"show-ref",
		"--verify",
		"--hash",
		b.EvidenceRef,
	)
	if err != nil {
		return err
	}
	b.EvidenceCommit = oid
	if err := b.linkObjects(ctx, dir, objects); err != nil {
		return err
	}
	return b.verifyDelivery(ctx, dir)
}

func requireFullHistory(ctx context.Context, repo string) error {
	shallow, err := isolatedGit(
		ctx,
		repo,
		[]string{noFetch},
		"rev-parse",
		"--is-shallow-repository",
	)
	if err != nil {
		return err
	}
	if shallow == "true" {
		return ErrBundleShallowClone
	}
	return nil
}

func (b *DeliveryBundle) verifyDelivery(ctx context.Context, dir string) error {
	v, err := VerifyRef(ctx, dir, b.ID)
	if err != nil {
		return err
	}
	if !v.Matches || v.Outcome != OutcomeDelivered || v.Commit != b.Commit {
		return errors.New("evidence does not verify delivery of the required commit")
	}
	parents, err := isolatedGit(
		ctx,
		dir,
		[]string{noFetch},
		"show",
		"-s",
		"--format=%P",
		b.EvidenceCommit,
		"--",
	)
	if err != nil {
		return err
	}
	if parents != b.Commit {
		return errors.New("evidence must be attached directly to the required delivery")
	}
	_, err = isolatedGit(ctx, dir, []string{noFetch}, "update-ref", headsPrefix+b.Branch, b.Commit)
	return err
}

func (b *DeliveryBundle) linkObjects(ctx context.Context, dir, objects string) error {
	format := "sha1"
	if len(b.EvidenceCommit) == 64 {
		format = "sha256"
	}
	if _, err := isolatedGit(
		ctx,
		dir,
		nil,
		"init",
		"--quiet",
		"--template=",
		"--bare",
		"--object-format="+format,
	); err != nil {
		return err
	}
	path := filepath.Join(dir, "objects", "info", "alternates")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path, []byte(filepath.ToSlash(objects)+"\n"), 0o600); err != nil {
		return err
	}
	_, err := isolatedGit(
		ctx,
		dir,
		[]string{noFetch},
		"update-ref",
		b.EvidenceRef,
		b.EvidenceCommit,
	)
	return err
}

func (b *DeliveryBundle) publish(ctx context.Context, dir string) error {
	out, err := os.CreateTemp(filepath.Dir(b.Path), ".devsy-bundle-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(out.Name()) }()
	cmd := isolatedGitCommand(
		ctx,
		dir,
		[]string{noFetch},
		"bundle",
		"create",
		"--quiet",
		"-",
		headsPrefix+b.Branch,
		b.EvidenceRef,
	)
	cmd.Stdout = out
	if err := errors.Join(cmd.Run(), out.Close(), ctx.Err()); err != nil {
		return fmt.Errorf("write delivery bundle: %w", err)
	}
	if _, err := isolatedGit(
		ctx,
		dir,
		[]string{noFetch},
		"bundle",
		"verify",
		out.Name(),
	); err != nil {
		return err
	}
	if err := os.Link(out.Name(), b.Path); err != nil {
		return fmt.Errorf("publish without replacing an existing file: %w", err)
	}
	return nil
}
