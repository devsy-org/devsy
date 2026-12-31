package hash

import (
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/docker/docker/pkg/longpath"
	"github.com/moby/patternmatcher"
	"golang.org/x/mod/sumdb/dirhash"
)

func DirectoryHash(srcPath string, excludePatterns, includeFiles []string) (string, error) {
	srcPath, err := validateAndPreparePath(srcPath)
	if err != nil {
		return "", err
	}

	pm, err := patternmatcher.New(excludePatterns)
	if err != nil {
		return "", err
	}

	files, err := collectFiles(srcPath, pm, withSymlinkTargets(srcPath, includeFiles))
	if err != nil {
		return "", err
	}

	return hashEntries(srcPath, files)
}

func hashEntries(srcPath string, files []string) (string, error) {
	metadata := sha256.New()
	var encoded [4]byte
	contents, err := dirhash.Hash1(files, func(name string) (io.ReadCloser, error) {
		entry := filepath.Join(srcPath, filepath.FromSlash(name))
		info, err := os.Lstat(entry)
		if err != nil {
			return nil, err
		}
		mode := info.Mode()
		kind := mode.Type()
		if mode.IsRegular() {
			kind = 1 + mode.Perm()
		}
		binary.BigEndian.PutUint32(encoded[:], uint32(kind))
		_, _ = metadata.Write(encoded[:])
		return openEntry(srcPath, entry, mode, metadata)
	})
	if err != nil || len(files) == 0 {
		return contents, err
	}
	return fmt.Sprintf("%s:tree1:%x", contents, metadata.Sum(nil)), nil
}

func openEntry(srcPath, entry string, mode os.FileMode, metadata io.Writer) (io.ReadCloser, error) {
	if mode.IsDir() {
		return io.NopCloser(strings.NewReader("")), nil
	}
	if mode&os.ModeSymlink != 0 {
		target, err := os.Readlink(entry)
		if err != nil {
			return nil, err
		}
		_, _ = io.WriteString(metadata, target)
		_, _ = metadata.Write([]byte{0})
		if !isRegularFileInside(srcPath, entry) {
			return io.NopCloser(strings.NewReader("")), nil
		}
	}
	// #nosec G304 - file path is constructed from validated srcPath and filtered file list
	return os.Open(entry)
}

func isRegularFileInside(srcPath, entry string) bool {
	resolved, err := filepath.EvalSymlinks(entry)
	if err != nil {
		return false
	}
	relative, err := filepath.Rel(srcPath, resolved)
	if err != nil || !filepath.IsLocal(relative) {
		return false
	}
	info, err := os.Stat(resolved)
	return err == nil && info.Mode().IsRegular()
}

func withSymlinkTargets(srcPath string, includeFiles []string) []string {
	expanded := slices.Clip(includeFiles)
	for _, include := range includeFiles {
		prefix, suffix := include, ""
		if i := strings.IndexAny(include, `*?[`); i >= 0 {
			prefix, _ = path.Split(include[:i])
			if prefix == "" {
				continue
			}
			suffix = include[len(prefix):]
		}
		if target := linkTarget(srcPath, prefix); target != "" {
			expanded = append(expanded, path.Join(target, suffix))
		}
	}
	return expanded
}

func linkTarget(root, name string) string {
	entry := filepath.Join(root, filepath.FromSlash(name))
	resolved, err := filepath.EvalSymlinks(entry)
	if err != nil || resolved == entry {
		return ""
	}
	relative, err := filepath.Rel(root, resolved)
	if err != nil || !filepath.IsLocal(relative) {
		return ""
	}
	return filepath.ToSlash(relative)
}

func validateAndPreparePath(srcPath string) (string, error) {
	srcPath, err := filepath.Abs(srcPath)
	if err != nil {
		return "", err
	}

	srcPath, err = filepath.EvalSymlinks(srcPath)
	if err != nil {
		return "", err
	}

	if runtime.GOOS == "windows" {
		srcPath = longpath.AddPrefix(srcPath)
	}

	fileInfo, err := os.Stat(srcPath)
	if err != nil {
		return "", err
	}

	if !fileInfo.IsDir() {
		return "", fmt.Errorf("path %s is not a directory", srcPath)
	}

	return srcPath, nil
}

func collectFiles(
	srcPath string,
	pm *patternmatcher.PatternMatcher,
	includeFiles []string,
) ([]string, error) {
	retFiles := []string{}

	// Normalize includeFiles once to forward slashes for consistent matching
	normalizedIncludes := make([]string, len(includeFiles))
	for i, f := range includeFiles {
		normalizedIncludes[i] = filepath.ToSlash(filepath.Clean(strings.TrimRight(f, "/\\")))
	}

	walker := &fileWalker{
		srcPath:      srcPath,
		pm:           pm,
		includeFiles: normalizedIncludes,
		retFiles:     &retFiles,
	}

	if err := filepath.WalkDir(srcPath, walker.walkDirFunc); err != nil {
		return nil, fmt.Errorf("failed to hash %s: %w", srcPath, err)
	}
	if len(walker.linkTargets) != 0 {
		walker.includeFiles = walker.linkTargets
		if err := filepath.WalkDir(srcPath, walker.walkDirFunc); err != nil {
			return nil, fmt.Errorf("failed to hash linked sources in %s: %w", srcPath, err)
		}
		slices.Sort(retFiles)
		retFiles = slices.Compact(retFiles)
	}

	return retFiles, nil
}

type fileWalker struct {
	srcPath      string
	pm           *patternmatcher.PatternMatcher
	includeFiles []string
	linkTargets  []string
	retFiles     *[]string
}

func (w *fileWalker) walkDirFunc(filePath string, d os.DirEntry, err error) error {
	if err != nil {
		return fmt.Errorf("error walking %s: %w", filePath, err)
	}

	relFilePath, err := w.getRelativePath(filePath)
	if err != nil {
		return err
	}

	return w.processEntry(relFilePath, d)
}

func (w *fileWalker) processEntry(relFilePath string, d os.DirEntry) error {
	if shouldSkip, skipErr := w.shouldSkip(relFilePath, d); skipErr != nil {
		return skipErr
	} else if shouldSkip {
		return nil
	}

	if d.IsDir() {
		return w.visitDirectory(relFilePath)
	}
	if !w.shouldIncludeFile(relFilePath) {
		return nil
	}

	if d.Type()&os.ModeSymlink != 0 {
		w.includeGlobTarget(relFilePath)
	} else if !d.Type().IsRegular() {
		return nil
	}
	*w.retFiles = append(*w.retFiles, relFilePath)

	return nil
}

func (w *fileWalker) includeGlobTarget(name string) {
	for _, pattern := range w.includeFiles {
		if !strings.ContainsAny(pattern, `*?[`) {
			continue
		}
		if matched, _ := path.Match(pattern, name); !matched {
			continue
		}
		if target := linkTarget(w.srcPath, name); target != "" {
			w.linkTargets = append(w.linkTargets, target)
		}
		return
	}
}

func (w *fileWalker) shouldSkip(relFilePath string, d os.DirEntry) (bool, error) {
	skip, err := w.shouldSkipPath(relFilePath)
	if err != nil {
		return false, err
	}
	if skip {
		if d.IsDir() {
			return true, w.handleDirectorySkip(relFilePath)
		}
		return true, nil
	}
	return false, nil
}

func (w *fileWalker) getRelativePath(filePath string) (string, error) {
	relFilePath, err := filepath.Rel(w.srcPath, filePath)
	if err != nil {
		return "", err
	}
	return filepath.ToSlash(relFilePath), nil
}

func (w *fileWalker) shouldIncludeFile(relFilePath string) bool {
	if len(w.includeFiles) == 0 {
		return true
	}

	relFilePath = filepath.ToSlash(filepath.Clean(relFilePath))

	return slices.ContainsFunc(w.includeFiles, func(pattern string) bool {
		return matchesPathOrParent(pattern, relFilePath)
	})
}

func (w *fileWalker) visitDirectory(dir string) error {
	if dir == "." {
		return nil
	}
	if w.shouldIncludeFile(dir) {
		*w.retFiles = append(*w.retFiles, dir)
		return nil
	}
	if w.couldIncludeDescendant(dir) {
		return nil
	}
	return filepath.SkipDir
}

func (w *fileWalker) couldIncludeDescendant(dir string) bool {
	return slices.ContainsFunc(w.includeFiles, func(pattern string) bool {
		return couldMatchBelow(pattern, dir)
	})
}

func couldMatchBelow(pattern, dir string) bool {
	if i := strings.IndexAny(pattern, `[\`); i >= 0 {
		pattern = path.Dir(pattern[:i])
		if matchesPathOrParent(pattern, dir) {
			return true
		}
	}
	for prefix := path.Dir(pattern); prefix != "." && prefix != "/"; prefix = path.Dir(prefix) {
		if matched, _ := path.Match(prefix, dir); matched || prefix == dir {
			return true
		}
	}
	return false
}

func matchesPathOrParent(pattern, relFilePath string) bool {
	if pattern == "." {
		return true
	}
	for candidate := relFilePath; candidate != "."; candidate = path.Dir(candidate) {
		if candidate == pattern {
			return true
		}
		if matched, err := path.Match(pattern, candidate); err == nil && matched {
			return true
		}
	}
	return false
}

func (w *fileWalker) shouldSkipPath(relFilePath string) (bool, error) {
	if relFilePath == "." {
		return false, nil
	}

	skip, err := w.pm.MatchesOrParentMatches(relFilePath)
	if err != nil {
		return false, fmt.Errorf("failed to match %s: %w", relFilePath, err)
	}

	return skip, nil
}

func (w *fileWalker) handleDirectorySkip(relFilePath string) error {
	if !w.pm.Exclusions() {
		return filepath.SkipDir
	}
	if !w.shouldIncludeFile(relFilePath) && !w.couldIncludeDescendant(relFilePath) {
		return filepath.SkipDir
	}

	dirSlash := relFilePath + "/"
	for _, pat := range w.pm.Patterns() {
		if !pat.Exclusion() {
			continue
		}

		if couldRestoreBelow(filepath.ToSlash(pat.String()), dirSlash) {
			return nil
		}
	}

	return filepath.SkipDir
}

func couldRestoreBelow(pattern, dirSlash string) bool {
	wildcard := strings.IndexAny(pattern, `*?[\`)
	return strings.HasPrefix(pattern, dirSlash) ||
		(wildcard >= 0 && strings.HasPrefix(dirSlash, pattern[:wildcard]))
}
