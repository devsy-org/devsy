package platformlist

import (
	"testing"

	storagev1 "github.com/devsy-org/api/pkg/apis/storage/v1"
	"github.com/stretchr/testify/suite"
)

const (
	v100       = "1.0.0"
	v100Prefix = "v1.0.0"
	v1210      = "1.2.10"
	v123       = "1.2.3"
	v123Prefix = "v1.2.3"
	badVersion = "bad"
	v201       = "2.0.1"
	v200Prefix = "v2.0.0"
)

type fakeVersion string

func (v fakeVersion) GetVersion() string { return string(v) }

type fakeVersions []string

func (f fakeVersions) GetVersions() []storagev1.VersionAccessor {
	out := make([]storagev1.VersionAccessor, 0, len(f))
	for _, v := range f {
		out = append(out, fakeVersion(v))
	}

	return out
}

func versionOf(accessor storagev1.VersionAccessor) string {
	if accessor == nil {
		return ""
	}

	return accessor.GetVersion()
}

type versionsSuite struct {
	suite.Suite
}

func TestVersionsSuite(t *testing.T) {
	suite.Run(t, new(versionsSuite))
}

func (s *versionsSuite) TestGetLatestVersion() {
	tests := []struct {
		name     string
		versions fakeVersions
		want     string
	}{
		{name: "empty", versions: nil, want: ""},
		{name: "single", versions: fakeVersions{v100}, want: v100},
		{name: "highest wins", versions: fakeVersions{"1.2.0", "1.10.0", "1.9.9"}, want: "1.10.0"},
		{name: "v prefix", versions: fakeVersions{v100Prefix, v200Prefix}, want: v200Prefix},
		{name: "invalid skipped", versions: fakeVersions{"nope", v100, ""}, want: v100},
		{name: "all invalid", versions: fakeVersions{"nope", "1.0"}, want: ""},
		{
			name:     "release beats prerelease",
			versions: fakeVersions{"1.0.0-rc.1", v100},
			want:     v100,
		},
		{name: "first of equal", versions: fakeVersions{v100Prefix, v100}, want: v100Prefix},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			s.Equal(tt.want, versionOf(GetLatestVersion(tt.versions)))
		})
	}
}

func (s *versionsSuite) TestGetLatestMatchedVersion() {
	versions := fakeVersions{badVersion, v100, v123Prefix, v123, v1210, "1.3.0", v201}
	tests := []struct {
		name        string
		pattern     string
		wantLatest  string
		wantMatched string
	}{
		{name: "exact", pattern: v123, wantLatest: v201, wantMatched: v123Prefix},
		{name: "patch wildcard", pattern: "1.2.x", wantLatest: v201, wantMatched: v1210},
		{name: "minor wildcard", pattern: "1.x.x", wantLatest: v201, wantMatched: "1.3.0"},
		{name: "upper case wildcard", pattern: "2.X.X", wantLatest: v201, wantMatched: v201},
		{name: "v prefix", pattern: "v1.2.x", wantLatest: v201, wantMatched: v1210},
		{name: "no match", pattern: "3.x.x", wantLatest: v201, wantMatched: ""},
	}
	for _, tt := range tests {
		s.Run(tt.name, func() {
			latest, matched, err := GetLatestMatchedVersion(versions, tt.pattern)
			s.Require().NoError(err)
			s.Equal(tt.wantLatest, versionOf(latest))
			s.Equal(tt.wantMatched, versionOf(matched))
		})
	}
}

func (s *versionsSuite) TestGetLatestMatchedVersionTrimsCandidatePrefix() {
	versions := fakeVersions{v123Prefix, "v1.2.10", v200Prefix}
	latest, matched, err := GetLatestMatchedVersion(versions, "1.2.x")
	s.Require().NoError(err)
	s.Equal(v200Prefix, versionOf(latest))
	s.Equal("v1.2.10", versionOf(matched))
}

func (s *versionsSuite) TestGetLatestMatchedVersionRejectsBadPatterns() {
	for _, pattern := range []string{"", "1", "1.2", "1.2.3.4", "latest"} {
		s.Run(pattern, func() {
			latest, matched, err := GetLatestMatchedVersion(fakeVersions{v100}, pattern)
			s.Require().Error(err)
			s.Contains(err.Error(), "expected version in format: 0.0.0")
			s.Nil(latest)
			s.Nil(matched)
		})
	}
}

func (s *versionsSuite) TestGetLatestMatchedVersionWithoutVersions() {
	latest, matched, err := GetLatestMatchedVersion(fakeVersions{badVersion}, "1.x.x")
	s.Require().NoError(err)
	s.Nil(latest)
	s.Nil(matched)
}

func (s *versionsSuite) TestVersionSegmentMatches() {
	s.True(versionSegmentMatches("x", 7))
	s.True(versionSegmentMatches("X", 7))
	s.True(versionSegmentMatches("7", 7))
	s.False(versionSegmentMatches("7", 70))
	s.False(versionSegmentMatches("07", 7))
}
