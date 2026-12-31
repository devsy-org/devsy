package hash

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

const (
	excludePatternLog         = "*.log"
	excludePatternTest        = "*.test"
	excludeDirNodeModules     = "node_modules"
	excludeDirVendor          = "vendor"
	includeDirScripts         = "scripts"
	includeDirSrc             = "src"
	includeFilePackageJSON    = "package.json"
	includeNameTest           = "test"
	includeNestedBracket      = "apps/[aw]pi/src"
	excludeFileScriptsInstall = "scripts/install.sh"
)

type HashTestSuite struct {
	suite.Suite
	tempDir string
}

func (s *HashTestSuite) SetupTest() {
	s.tempDir = s.T().TempDir()
}

func TestHashSuite(t *testing.T) {
	suite.Run(t, new(HashTestSuite))
}

func (s *HashTestSuite) TestDirectoryHash_EmptyDirectory() {
	hash, err := DirectoryHash(s.tempDir, nil, nil)
	require.NoError(s.T(), err)
	// dirhash.Hash1 returns a hash even for empty directories (hash of empty input)
	assert.NotEmpty(s.T(), hash)
	assert.Equal(s.T(), "h1:47DEQpj8HBSa+/TImW+5JCeuQeRkm5NMpJWZG3hSuFU=", hash)
}

func (s *HashTestSuite) TestDirectoryHash_SingleFile() {
	s.createFile("file.txt", "content")

	hash1, err := DirectoryHash(s.tempDir, nil, nil)
	require.NoError(s.T(), err)
	assert.NotEmpty(s.T(), hash1)

	hash2, err := DirectoryHash(s.tempDir, nil, nil)
	require.NoError(s.T(), err)
	assert.Equal(s.T(), hash1, hash2)
}

func (s *HashTestSuite) TestDirectoryHash_MultipleFiles() {
	s.createFile("file1.txt", "content1")
	s.createFile("file2.txt", "content2")

	hash1, err := DirectoryHash(s.tempDir, nil, nil)
	require.NoError(s.T(), err)
	assert.NotEmpty(s.T(), hash1)

	// Change content
	s.createFile("file1.txt", "changed")
	hash2, err := DirectoryHash(s.tempDir, nil, nil)
	require.NoError(s.T(), err)
	assert.NotEqual(s.T(), hash1, hash2)
}

func (s *HashTestSuite) TestDirectoryHash_NestedDirectories() {
	s.createFile("dir1/file1.txt", "content1")
	s.createFile("dir1/subdir/file2.txt", "content2")
	s.createFile("dir2/file3.txt", "content3")

	hash, err := DirectoryHash(s.tempDir, nil, nil)
	require.NoError(s.T(), err)
	assert.NotEmpty(s.T(), hash)
}

func (s *HashTestSuite) TestDirectoryHash_ExcludePatterns_Basic() {
	s.createFile("file.txt", "content")
	s.createFile("file.log", "log content")

	hash1, err := DirectoryHash(s.tempDir, []string{excludePatternLog}, nil)
	require.NoError(s.T(), err)

	// Change excluded file - hash should not change
	s.createFile("file.log", "changed log")
	hash2, err := DirectoryHash(s.tempDir, []string{excludePatternLog}, nil)
	require.NoError(s.T(), err)
	assert.Equal(s.T(), hash1, hash2)

	// Change included file - hash should change
	s.createFile("file.txt", "changed")
	hash3, err := DirectoryHash(s.tempDir, []string{excludePatternLog}, nil)
	require.NoError(s.T(), err)
	assert.NotEqual(s.T(), hash1, hash3)
}

func (s *HashTestSuite) TestDirectoryHash_ExcludePatterns_Directory() {
	s.createFile("src/main.go", "package main")
	s.createFile("node_modules/lib/index.js", "module.exports = {}")

	hash1, err := DirectoryHash(s.tempDir, []string{excludeDirNodeModules}, nil)
	require.NoError(s.T(), err)

	// Change excluded directory - hash should not change
	s.createFile("node_modules/lib/index.js", "changed")
	hash2, err := DirectoryHash(s.tempDir, []string{excludeDirNodeModules}, nil)
	require.NoError(s.T(), err)
	assert.Equal(s.T(), hash1, hash2)
}

func (s *HashTestSuite) TestDirectoryHash_ExcludePatterns_Precedence() {
	s.createFile("scripts/build.sh", "build")
	s.createFile(excludeFileScriptsInstall, "install")

	// Exclude takes precedence over include
	hash1, err := DirectoryHash(
		s.tempDir,
		[]string{excludeFileScriptsInstall},
		[]string{includeDirScripts},
	)
	require.NoError(s.T(), err)

	// Change excluded file - hash should not change
	s.createFile(excludeFileScriptsInstall, "changed")
	hash2, err := DirectoryHash(
		s.tempDir,
		[]string{excludeFileScriptsInstall},
		[]string{includeDirScripts},
	)
	require.NoError(s.T(), err)
	assert.Equal(s.T(), hash1, hash2)

	// Change included file - hash should change
	s.createFile("scripts/build.sh", "changed")
	hash3, err := DirectoryHash(
		s.tempDir,
		[]string{excludeFileScriptsInstall},
		[]string{includeDirScripts},
	)
	require.NoError(s.T(), err)
	assert.NotEqual(s.T(), hash1, hash3)
}

func (s *HashTestSuite) TestDirectoryHash_IncludeFiles_Empty() {
	s.createFile("file1.txt", "content1")
	s.createFile("file2.txt", "content2")

	// Empty include list should include all files
	hash, err := DirectoryHash(s.tempDir, nil, []string{})
	require.NoError(s.T(), err)
	assert.NotEmpty(s.T(), hash)
}

func (s *HashTestSuite) TestDirectoryHash_IncludeFiles_ExactMatch() {
	s.createFile(includeNameTest, "test content")
	s.createFile("testing", "testing content")

	// Should only match "test", not "testing"
	hash1, err := DirectoryHash(s.tempDir, nil, []string{includeNameTest})
	require.NoError(s.T(), err)

	// Change "testing" - hash should not change (not included)
	s.createFile("testing", "changed")
	hash2, err := DirectoryHash(s.tempDir, nil, []string{includeNameTest})
	require.NoError(s.T(), err)
	assert.Equal(s.T(), hash1, hash2)

	// Change "test" - hash should change
	s.createFile(includeNameTest, "changed")
	hash3, err := DirectoryHash(s.tempDir, nil, []string{includeNameTest})
	require.NoError(s.T(), err)
	assert.NotEqual(s.T(), hash1, hash3)
}

func (s *HashTestSuite) TestDirectoryHash_IncludeFiles_DirectoryPrefix() {
	s.createFile("test/file.go", includeNameTest)
	s.createFile("testing/file.go", "testing")

	// Should only match "test/" directory, not "testing/"
	hash1, err := DirectoryHash(s.tempDir, nil, []string{includeNameTest})
	require.NoError(s.T(), err)

	// Change "testing/" - hash should not change
	s.createFile("testing/file.go", "changed")
	hash2, err := DirectoryHash(s.tempDir, nil, []string{includeNameTest})
	require.NoError(s.T(), err)
	assert.Equal(s.T(), hash1, hash2)

	// Change "test/" - hash should change
	s.createFile("test/file.go", "changed")
	hash3, err := DirectoryHash(s.tempDir, nil, []string{includeNameTest})
	require.NoError(s.T(), err)
	assert.NotEqual(s.T(), hash1, hash3)
}

func (s *HashTestSuite) TestDirectoryHash_IncludeFiles_TrailingSeparator() {
	s.createFile("src/main.go", "package main")

	hash1, err := DirectoryHash(s.tempDir, nil, []string{"src/"})
	require.NoError(s.T(), err)
	assert.NotEmpty(s.T(), hash1)

	// Should work the same without trailing separator
	hash2, err := DirectoryHash(s.tempDir, nil, []string{includeDirSrc})
	require.NoError(s.T(), err)
	assert.Equal(s.T(), hash1, hash2)
}

func (s *HashTestSuite) TestDirectoryHash_IncludeFiles_Multiple() {
	s.createFile("src/main.go", "main")
	s.createFile("test/test.go", includeNameTest)
	s.createFile("docs/readme.md", "docs")

	hash1, err := DirectoryHash(s.tempDir, nil, []string{includeDirSrc, includeNameTest})
	require.NoError(s.T(), err)

	// Change excluded directory - hash should not change
	s.createFile("docs/readme.md", "changed")
	hash2, err := DirectoryHash(s.tempDir, nil, []string{includeDirSrc, includeNameTest})
	require.NoError(s.T(), err)
	assert.Equal(s.T(), hash1, hash2)

	// Change included directory - hash should change
	s.createFile("src/main.go", "changed")
	hash3, err := DirectoryHash(s.tempDir, nil, []string{includeDirSrc, includeNameTest})
	require.NoError(s.T(), err)
	assert.NotEqual(s.T(), hash1, hash3)
}

func (s *HashTestSuite) TestDirectoryHash_LargeDirectoryHashesEveryFile() {
	for i := range 5001 {
		s.createFile(filepath.Join("files", fmt.Sprintf("file%04d.txt", i)), "content")
	}

	before, err := DirectoryHash(s.tempDir, nil, nil)
	s.Require().NoError(err)

	s.createFile(filepath.Join("files", "file5000.txt"), "changed")
	after, err := DirectoryHash(s.tempDir, nil, nil)
	s.Require().NoError(err)

	s.NotEqual(before, after)
}

func (s *HashTestSuite) TestDirectoryHash_Symlinks() {
	s.createFile("assets/one.txt", "1")
	s.Require().NoError(os.Symlink("assets", filepath.Join(s.tempDir, "current")))
	s.Require().NoError(os.Symlink("missing", filepath.Join(s.tempDir, "dangling")))

	for _, include := range [][]string{nil, {"current"}} {
		before, err := DirectoryHash(s.tempDir, nil, include)
		s.Require().NoError(err)

		s.createFile("assets/one.txt", fmt.Sprint("changed", include))
		after, err := DirectoryHash(s.tempDir, nil, include)
		s.Require().NoError(err)

		s.NotEqual(before, after, include)
	}
}

func (s *HashTestSuite) TestDirectoryHash_IncludePatterns() {
	const sourceFile = "src/main.go"
	s.createFile(includeFilePackageJSON, "1")
	s.createFile(sourceFile, "1")

	for include, changed := range map[string]string{
		".":                    sourceFile,
		"pack*.json":           includeFilePackageJSON,
		"s?c":                  sourceFile,
		"src/*.go":             sourceFile,
		includeFilePackageJSON: includeFilePackageJSON,
	} {
		before, err := DirectoryHash(s.tempDir, nil, []string{include})
		s.Require().NoError(err)

		s.createFile(changed, "changed for "+include)
		after, err := DirectoryHash(s.tempDir, nil, []string{include})
		s.Require().NoError(err)

		s.NotEqual(before, after, include)
	}
}

func (s *HashTestSuite) TestDirectoryHash_PrunesUnreadableUnselectedDirectories() {
	const nestedFile = "apps/api/src/main.go"
	const keepFile = excludeDirNodeModules + "/keep.txt"
	s.createFile(includeFilePackageJSON, "manifest")
	s.createFile(nestedFile, "nested")
	s.createFile(keepFile, "dependency")
	s.makeDirectoryUnreadable(excludeDirNodeModules)

	cases := []struct {
		name     string
		include  string
		selected string
		changed  string
		excludes []string
	}{
		{
			name:     "root manifest with negated ignore",
			include:  includeFilePackageJSON,
			selected: includeFilePackageJSON,
			changed:  includeFilePackageJSON,
			excludes: []string{excludeDirNodeModules, "!" + keepFile},
		},
		{
			name:     "nested bracket glob",
			changed:  nestedFile,
			include:  includeNestedBracket,
			selected: "apps/api/src",
		},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			want, err := DirectoryHash(s.tempDir, nil, []string{tc.selected})
			s.Require().NoError(err)
			got, err := DirectoryHash(s.tempDir, tc.excludes, []string{tc.include})
			s.Require().NoError(err)
			s.Equal(want, got)

			s.createFile(tc.changed, "changed")
			changed, err := DirectoryHash(s.tempDir, tc.excludes, []string{tc.include})
			s.Require().NoError(err)
			s.NotEqual(got, changed)
		})
	}
}

func (s *HashTestSuite) TestDirectoryHash_NegatedIgnoreKeepsSelectedDescendants() {
	const keepFile = "apps/api/src/keep.txt"
	s.createFile(keepFile, "selected")
	s.createFile("apps/api/src/drop.txt", "ignored")
	s.createFile("apps/wpi/src/other.txt", "ignored")
	want, err := DirectoryHash(s.tempDir, nil, []string{keepFile})
	s.Require().NoError(err)

	for _, includes := range [][]string{nil, {"."}, {includeNestedBracket}} {
		got, err := DirectoryHash(s.tempDir, []string{"apps", "!" + keepFile}, includes)
		s.Require().NoError(err)
		s.Equal(want, got, includes)
	}
}

func (s *HashTestSuite) TestDirectoryHash_WildcardIgnoreExceptions() {
	const recursiveException = "!**/keep.txt"
	const keepFile = "apps/api/src/keep.txt"
	cases := []struct {
		name     string
		excludes []string
		included bool
	}{
		{"recursive", []string{"apps", recursiveException}, true},
		{"partial component", []string{"apps", "!apps/a*/src/keep.txt"}, true},
		{"bracket component", []string{"apps", "!apps/[aw]pi/src/keep.txt"}, true},
		{"later exclusion", []string{"apps", recursiveException, keepFile}, false},
	}
	for _, tc := range cases {
		s.Run(tc.name, func() {
			s.createFile(keepFile, "before")
			s.createFile("apps/api/src/drop.txt", "before")
			before, err := DirectoryHash(s.tempDir, tc.excludes, []string{"."})
			s.Require().NoError(err)
			s.createFile("apps/api/src/drop.txt", "after")
			ignored, err := DirectoryHash(s.tempDir, tc.excludes, []string{"."})
			s.Require().NoError(err)
			s.Equal(before, ignored)
			s.createFile(keepFile, "after")
			after, err := DirectoryHash(s.tempDir, tc.excludes, []string{"."})
			s.Require().NoError(err)
			if tc.included {
				s.NotEqual(before, after)
			} else {
				s.Equal(before, after)
			}
		})
	}
}

func (s *HashTestSuite) TestDirectoryHash_WildcardExceptionsPruneUnrelatedDirectories() {
	const other = "other"
	const keepFile = "apps/api/src/keep.txt"
	s.createFile(keepFile, "selected")
	s.createFile("other/hidden.txt", "unreadable")
	s.makeDirectoryUnreadable(other)
	for _, tc := range []struct {
		excludes []string
		includes []string
	}{
		{[]string{other, "apps", "!apps/a*/src/keep.txt"}, []string{"."}},
		{[]string{other, "apps", "!apps/api/src/keep.txt"}, []string{"."}},
		{[]string{other, "apps", "!**/keep.txt"}, []string{"apps/api/src"}},
	} {
		_, err := DirectoryHash(s.tempDir, tc.excludes, tc.includes)
		s.Require().NoError(err)
	}
}

func (s *HashTestSuite) TestDirectoryHash_IncludeClassesAndEscapesAcrossSeparators() {
	const selected = "apps/a/pi/src/main.go"
	s.createFile(selected, "selected")
	s.createFile("apps/api/src/main.go", "not selected")
	want, err := DirectoryHash(s.tempDir, nil, []string{"apps/a/pi/src"})
	s.Require().NoError(err)

	patterns := []string{"apps/a[/]pi/src", "*/a[/]pi/src"}
	if runtime.GOOS != "windows" {
		patterns = append(patterns, `apps/a\/pi/src`)
	}
	for _, pattern := range patterns {
		got, err := DirectoryHash(s.tempDir, nil, []string{pattern})
		s.Require().NoError(err)
		s.Equal(want, got, pattern)
	}
}

func (s *HashTestSuite) TestDirectoryHash_NestedIncludesKeepSelectedSubtrees() {
	s.createFile("apps/api/src/main.go", "initial")
	s.createFile("apps/api/src/vendor/dependency.go", "vendored")
	s.createFile("apps/web/main.go", "other")
	s.createSymlink("shared", "apps/api/src")
	excludes := []string{"**/vendor"}
	for _, include := range []string{"apps/*/src", "a?ps/api/src/*.go", includeNestedBracket, "shared"} {
		before, err := DirectoryHash(s.tempDir, excludes, []string{include})
		s.Require().NoError(err)
		s.createFile("apps/api/src/main.go", "selected by "+include)
		after, err := DirectoryHash(s.tempDir, excludes, []string{include})
		s.Require().NoError(err)
		s.NotEqual(before, after, include)
		s.createFile("apps/api/src/vendor/dependency.go", "ignored by "+include)
		s.createFile("apps/web/main.go", "not selected by "+include)
		unchanged, err := DirectoryHash(s.tempDir, excludes, []string{include})
		s.Require().NoError(err)
		s.Equal(after, unchanged, include)
	}
}

func (s *HashTestSuite) TestDirectoryHash_SymlinkDirectory() {
	s.createFile("target/file.txt", "content")
	s.createSymlink("link", "target")

	hash, err := DirectoryHash(filepath.Join(s.tempDir, "link"), nil, nil)
	require.NoError(s.T(), err)
	assert.NotEmpty(s.T(), hash)
}

func (s *HashTestSuite) TestDirectoryHash_SymlinkFile() {
	s.createFile("target.txt", "content")
	s.createSymlink("link.txt", "target.txt")

	hash, err := DirectoryHash(s.tempDir, nil, nil)
	require.NoError(s.T(), err)
	assert.NotEmpty(s.T(), hash)
}

func (s *HashTestSuite) TestDirectoryHash_NonExistentPath() {
	hash, err := DirectoryHash(filepath.Join(s.tempDir, "nonexistent"), nil, nil)
	require.Error(s.T(), err)
	assert.Empty(s.T(), hash)
}

func (s *HashTestSuite) TestDirectoryHash_FileNotDirectory() {
	s.createFile("file.txt", "content")

	hash, err := DirectoryHash(filepath.Join(s.tempDir, "file.txt"), nil, nil)
	require.Error(s.T(), err)
	assert.Contains(s.T(), err.Error(), "not a directory")
	assert.Empty(s.T(), hash)
}

func (s *HashTestSuite) TestDirectoryHash_InvalidExcludePattern() {
	s.createFile("file.txt", "content")

	hash, err := DirectoryHash(s.tempDir, []string{"["}, nil)
	require.Error(s.T(), err)
	assert.Empty(s.T(), hash)
}

func (s *HashTestSuite) TestDirectoryHash_Deterministic() {
	s.createFile("file1.txt", "content1")
	s.createFile("file2.txt", "content2")

	hash1, err := DirectoryHash(s.tempDir, nil, nil)
	require.NoError(s.T(), err)

	hash2, err := DirectoryHash(s.tempDir, nil, nil)
	require.NoError(s.T(), err)

	assert.Equal(s.T(), hash1, hash2)
}

func (s *HashTestSuite) TestDirectoryHash_OrderIndependent() {
	// Create files in one order
	tempDir1 := s.T().TempDir()
	require.NoError(s.T(), os.WriteFile(filepath.Join(tempDir1, "a.txt"), []byte("a"), 0o600))
	require.NoError(s.T(), os.WriteFile(filepath.Join(tempDir1, "b.txt"), []byte("b"), 0o600))
	require.NoError(s.T(), os.WriteFile(filepath.Join(tempDir1, "c.txt"), []byte("c"), 0o600))

	// Create files in different order
	tempDir2 := s.T().TempDir()
	require.NoError(s.T(), os.WriteFile(filepath.Join(tempDir2, "c.txt"), []byte("c"), 0o600))
	require.NoError(s.T(), os.WriteFile(filepath.Join(tempDir2, "a.txt"), []byte("a"), 0o600))
	require.NoError(s.T(), os.WriteFile(filepath.Join(tempDir2, "b.txt"), []byte("b"), 0o600))

	hash1, err := DirectoryHash(tempDir1, nil, nil)
	require.NoError(s.T(), err)

	hash2, err := DirectoryHash(tempDir2, nil, nil)
	require.NoError(s.T(), err)

	assert.Equal(s.T(), hash1, hash2)
}

func (s *HashTestSuite) TestDirectoryHash_ContentSensitive() {
	s.createFile("file.txt", "A")

	hash1, err := DirectoryHash(s.tempDir, nil, nil)
	require.NoError(s.T(), err)

	s.createFile("file.txt", "B")

	hash2, err := DirectoryHash(s.tempDir, nil, nil)
	require.NoError(s.T(), err)

	assert.NotEqual(s.T(), hash1, hash2)
}

func (s *HashTestSuite) TestDirectoryHash_SpecialCharacters() {
	s.createFile("file (1).txt", "content")
	s.createFile("file[2].txt", "content")
	s.createFile("file{3}.txt", "content")

	hash, err := DirectoryHash(s.tempDir, nil, nil)
	require.NoError(s.T(), err)
	assert.NotEmpty(s.T(), hash)
}

func (s *HashTestSuite) TestDirectoryHash_DotFiles() {
	s.createFile(".hidden", "content")
	s.createFile("visible.txt", "content")

	hash1, err := DirectoryHash(s.tempDir, nil, nil)
	require.NoError(s.T(), err)

	// Change hidden file - hash should change
	s.createFile(".hidden", "changed")
	hash2, err := DirectoryHash(s.tempDir, nil, nil)
	require.NoError(s.T(), err)
	assert.NotEqual(s.T(), hash1, hash2)
}

func (s *HashTestSuite) TestDirectoryHash_RelativePath() {
	s.createFile("subdir/file.txt", "content")

	// Save current directory and change to tempDir to test relative path
	origDir, err := os.Getwd()
	require.NoError(s.T(), err)
	defer func() { _ = os.Chdir(origDir) }()
	require.NoError(s.T(), os.Chdir(s.tempDir))

	hash, err := DirectoryHash("subdir", nil, nil)
	require.NoError(s.T(), err)
	assert.NotEmpty(s.T(), hash)
}

func (s *HashTestSuite) TestDirectoryHash_RealWorldScenario_NodeProject() {
	s.createFile("src/index.js", "console.log('hello')")
	s.createFile("src/utils.js", "module.exports = {}")
	s.createFile(includeFilePackageJSON, "{}")
	s.createFile("node_modules/lib/index.js", "module.exports = {}")
	s.createFile("build.log", "build output")

	hash1, err := DirectoryHash(
		s.tempDir,
		[]string{excludeDirNodeModules, excludePatternLog},
		[]string{includeDirSrc, includeFilePackageJSON},
	)
	require.NoError(s.T(), err)

	// Change excluded files - hash should not change
	s.createFile("node_modules/lib/index.js", "changed")
	s.createFile("build.log", "changed")
	hash2, err := DirectoryHash(
		s.tempDir,
		[]string{excludeDirNodeModules, excludePatternLog},
		[]string{includeDirSrc, includeFilePackageJSON},
	)
	require.NoError(s.T(), err)
	assert.Equal(s.T(), hash1, hash2)

	// Change included file - hash should change
	s.createFile("src/index.js", "changed")
	hash3, err := DirectoryHash(
		s.tempDir,
		[]string{excludeDirNodeModules, excludePatternLog},
		[]string{includeDirSrc, includeFilePackageJSON},
	)
	require.NoError(s.T(), err)
	assert.NotEqual(s.T(), hash1, hash3)
}

func (s *HashTestSuite) TestDirectoryHash_RealWorldScenario_GoProject() {
	s.createFile("main.go", "package main")
	s.createFile("pkg/util/helper.go", "package util")
	s.createFile("vendor/lib/lib.go", "package lib")
	s.createFile("main.test", "test binary")

	hash1, err := DirectoryHash(s.tempDir, []string{excludeDirVendor, excludePatternTest}, nil)
	require.NoError(s.T(), err)

	// Change excluded files - hash should not change
	s.createFile("vendor/lib/lib.go", "changed")
	s.createFile("main.test", "changed")
	hash2, err := DirectoryHash(s.tempDir, []string{excludeDirVendor, excludePatternTest}, nil)
	require.NoError(s.T(), err)
	assert.Equal(s.T(), hash1, hash2)

	// Change included file - hash should change
	s.createFile("main.go", "changed")
	hash3, err := DirectoryHash(s.tempDir, []string{excludeDirVendor, excludePatternTest}, nil)
	require.NoError(s.T(), err)
	assert.NotEqual(s.T(), hash1, hash3)
}

func (s *HashTestSuite) makeDirectoryUnreadable(relPath string) {
	t := s.T()
	t.Helper()
	dir := filepath.Join(s.tempDir, relPath)
	info, err := os.Stat(dir)
	require.NoError(t, err)
	require.NoError(t, os.Chmod(dir, 0))
	t.Cleanup(func() { require.NoError(t, os.Chmod(dir, info.Mode().Perm())) })
	_, err = os.ReadDir(dir)
	if err == nil {
		t.Skip("directory remains readable after chmod")
	}
	require.ErrorIs(t, err, os.ErrPermission)
}

func (s *HashTestSuite) createFile(relPath, content string) {
	fullPath := filepath.Join(s.tempDir, relPath)
	dir := filepath.Dir(fullPath)
	require.NoError(s.T(), os.MkdirAll(dir, 0o750))
	require.NoError(s.T(), os.WriteFile(fullPath, []byte(content), 0o600))
}

func (s *HashTestSuite) createSymlink(link, target string) {
	linkPath := filepath.Join(s.tempDir, link)
	targetPath := filepath.Join(s.tempDir, target)
	require.NoError(s.T(), os.Symlink(targetPath, linkPath))
}
