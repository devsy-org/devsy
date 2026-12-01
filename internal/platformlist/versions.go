package platformlist

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/blang/semver/v4"
	storagev1 "github.com/devsy-org/api/pkg/apis/storage/v1"
)

type matchedVersion struct {
	Object  storagev1.VersionAccessor
	Version semver.Version
}

func GetLatestVersion(versions storagev1.VersionsAccessor) storagev1.VersionAccessor {
	// find the latest version
	var latestVersion *matchedVersion
	for _, version := range versions.GetVersions() {
		parsedVersion, err := semver.Parse(strings.TrimPrefix(version.GetVersion(), "v"))
		if err != nil {
			continue
		}

		// latest available version
		if latestVersion == nil || latestVersion.Version.LT(parsedVersion) {
			latestVersion = &matchedVersion{
				Object:  version,
				Version: parsedVersion,
			}
		}
	}
	if latestVersion == nil {
		return nil
	}

	return latestVersion.Object
}

func GetLatestMatchedVersion(
	versions storagev1.VersionsAccessor,
	versionPattern string,
) (latestVersion storagev1.VersionAccessor, latestMatchedVersion storagev1.VersionAccessor, err error) {
	// parse version
	splittedVersion := strings.Split(strings.ToLower(strings.TrimPrefix(versionPattern, "v")), ".")
	if len(splittedVersion) != 3 {
		return nil, nil, fmt.Errorf(
			"couldn't parse version %s, expected version in format: 0.0.0",
			versionPattern,
		)
	}

	// find latest version that matches our defined version
	var latestVersionObj *matchedVersion
	var latestMatchedVersionObj *matchedVersion
	for _, version := range versions.GetVersions() {
		parsedVersion, err := semver.Parse(strings.TrimPrefix(version.GetVersion(), "v"))
		if err != nil {
			continue
		}

		// does the version match our restrictions?
		if versionMatchesPattern(parsedVersion, splittedVersion) {
			latestMatchedVersionObj = maxVersion(latestMatchedVersionObj, version, parsedVersion)
		}

		// latest available version
		latestVersionObj = maxVersion(latestVersionObj, version, parsedVersion)
	}

	if latestVersionObj != nil {
		latestVersion = latestVersionObj.Object
	}
	if latestMatchedVersionObj != nil {
		latestMatchedVersion = latestMatchedVersionObj.Object
	}

	return latestVersion, latestMatchedVersion, nil
}

func versionMatchesPattern(version semver.Version, pattern []string) bool {
	return versionSegmentMatches(pattern[0], version.Major) &&
		versionSegmentMatches(pattern[1], version.Minor) &&
		versionSegmentMatches(pattern[2], version.Patch)
}

func versionSegmentMatches(segment string, value uint64) bool {
	return segment == "x" || segment == "X" || strconv.FormatUint(value, 10) == segment
}

func maxVersion(
	best *matchedVersion,
	candidate storagev1.VersionAccessor,
	parsed semver.Version,
) *matchedVersion {
	if best == nil || best.Version.LT(parsed) {
		return &matchedVersion{
			Object:  candidate,
			Version: parsed,
		}
	}

	return best
}
