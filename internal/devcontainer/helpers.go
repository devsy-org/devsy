package devcontainer

import (
	"context"
	"io/fs"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/internal/file"
	"github.com/devsy-org/devsy/internal/git"
	"github.com/devsy-org/devsy/internal/image"
	"github.com/devsy-org/devsy/pkg/log"
)

type GetWorkspaceConfigResult struct {
	IsImage         bool     `json:"isImage"`
	IsGitRepository bool     `json:"isGitRepository"`
	IsLocal         bool     `json:"isLocal"`
	ConfigPaths     []string `json:"configPaths"`
}

type gitRepoFindOptions struct {
	gitRepository         string
	gitPRReference        string
	gitBranch             string
	gitCommit             string
	gitSubDir             string
	tmpDirPath            string
	strictHostKeyChecking bool
	maxDepth              int
}

// FindOptions tunes how FindDevcontainerFiles searches a source.
type FindOptions struct {
	MaxDepth              int
	StrictHostKeyChecking bool
}

func FindDevcontainerFiles(
	ctx context.Context,
	rawSource, tmpDirPath string,
	opts FindOptions,
) (*GetWorkspaceConfigResult, error) {
	maxDepth, strictHostKeyChecking := opts.MaxDepth, opts.StrictHostKeyChecking
	// local path
	isLocalPath, _ := file.IsLocalDir(rawSource)
	if isLocalPath {
		return FindFilesInLocalDir(rawSource, maxDepth)
	}

	// git repo
	info := git.NormalizeRepository(rawSource)
	if strings.HasSuffix(rawSource, ".git") ||
		git.PingRepository(info.Repository, git.GetDefaultExtraEnv(strictHostKeyChecking)) {
		log.Debug("Git repository detected")
		opts := gitRepoFindOptions{
			gitRepository:         info.Repository,
			gitPRReference:        info.PR,
			gitBranch:             info.Branch,
			gitCommit:             info.Commit,
			gitSubDir:             info.SubPath,
			tmpDirPath:            tmpDirPath,
			strictHostKeyChecking: strictHostKeyChecking,
			maxDepth:              maxDepth,
		}
		return findFilesInGitRepo(ctx, opts)
	}

	result := &GetWorkspaceConfigResult{ConfigPaths: []string{}}

	// container image
	_, err := image.GetImage(ctx, rawSource)
	if err == nil {
		log.Debug("Container image detected")
		result.IsImage = true
		// Doesn't matter, we just want to know if it's an image
		// not going to poke around in the image fs
		return result, nil
	}

	return result, nil
}

func FindFilesInLocalDir(
	rawSource string,
	maxDepth int,
) (*GetWorkspaceConfigResult, error) {
	log.Debug("Local directory detected")
	result := &GetWorkspaceConfigResult{ConfigPaths: []string{}}
	result.IsLocal = true
	initialDepth := strings.Count(rawSource, string(filepath.Separator))
	err := filepath.WalkDir(rawSource, func(path string, info fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		depth := strings.Count(path, string(filepath.Separator)) - initialDepth
		if info.IsDir() && depth > maxDepth {
			return filepath.SkipDir
		}

		if isDevcontainerFilename(path) {
			relPath, err := filepath.Rel(rawSource, path)
			if err != nil {
				log.Warnf("Unable to get relative path for %s: %s", path, err.Error())
				return nil
			}
			result.ConfigPaths = append(result.ConfigPaths, relPath)
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return result, nil
}

func findFilesInGitRepo(
	ctx context.Context,
	opts gitRepoFindOptions,
) (*GetWorkspaceConfigResult, error) {
	result := &GetWorkspaceConfigResult{
		ConfigPaths:     []string{},
		IsGitRepository: true,
	}

	gitInfo := &git.GitInfo{
		Repository: opts.gitRepository,
		Branch:     opts.gitBranch,
		Commit:     opts.gitCommit,
		PR:         opts.gitPRReference,
		SubPath:    opts.gitSubDir,
	}
	log.Debugf("Cloning Git repository into %s", opts.tmpDirPath)
	err := git.At(opts.tmpDirPath, git.WithStrictHostKeyChecking(opts.strictHostKeyChecking)).
		CloneFromInfo(ctx, gitInfo, "", git.WithCloneStrategy(git.BareCloneStrategy))
	if err != nil {
		return nil, err
	}

	log.Debug("Listing git file tree")
	ref := "HEAD"
	// checkout on branch if available
	if opts.gitBranch != "" {
		ref = opts.gitBranch
	}
	repo := git.At(opts.tmpDirPath, git.WithStrictHostKeyChecking(opts.strictHostKeyChecking))
	paths, err := repo.LsTree(ctx, ref)
	if err != nil {
		return nil, err
	}

	for _, path := range paths {
		depth := strings.Count(path, string(filepath.Separator))
		if depth > opts.maxDepth {
			continue
		}
		if isDevcontainerFilename(path) {
			result.ConfigPaths = append(result.ConfigPaths, path)
		}
	}

	return result, nil
}

func isDevcontainerFilename(path string) bool {
	return filepath.Base(path) == ".devcontainer.json" || filepath.Base(path) == "devcontainer.json"
}
