package provider

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/devsy-org/devsy/internal/download"
	"github.com/devsy-org/devsy/internal/extract"
	"github.com/devsy-org/devsy/internal/fscopy"
	"github.com/devsy-org/devsy/internal/gitcredentials"
	"github.com/devsy-org/devsy/internal/hash"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"k8s.io/client-go/util/retry"
)

const (
	dirPerms    = 0o750
	filePerms   = 0o755
	windowsOS   = "windows"
	exeSuffix   = ".exe"
	httpPrefix  = "http://"
	httpsPrefix = "https://"
	gzSuffix    = ".gz"
	tarSuffix   = ".tar"
	tgzSuffix   = ".tgz"
	zipSuffix   = ".zip"
)

var (
	downloadBackoff               = retry.DefaultBackoff
	errChecksumVerificationFailed = errors.New("checksum verification failed")
)

type EnvironmentOptions struct {
	Context   string
	Workspace *Workspace
	Machine   *Machine
	Options   map[string]config.OptionValue
	Config    *ProviderConfig
	ExtraEnv  map[string]string
}

func ToEnvironmentWithBinaries(opts EnvironmentOptions) ([]string, error) {
	environ := ToEnvironment(opts.Workspace, opts.Machine, opts.Options, opts.ExtraEnv)
	binariesMap, err := GetBinaries(opts.Context, opts.Config)
	if err != nil {
		return nil, err
	}

	for k, v := range binariesMap {
		environ = append(environ, k+"="+v)
	}
	return environ, nil
}

func GetBinariesFrom(config *ProviderConfig, binariesDir string) (map[string]string, error) {
	retBinaries := map[string]string{}
	for binaryName, binaryLocations := range config.Binaries {
		found := false
		for _, binary := range binaryLocations {
			if binary.OS != runtime.GOOS || binary.Arch != runtime.GOARCH {
				continue
			}

			targetFolder := filepath.Join(binariesDir, strings.ToLower(binaryName))
			binaryPath, err := findBinaryPath(binary, targetFolder)
			if err != nil {
				return nil, fmt.Errorf("error trying to find binary %s: %w", binaryName, err)
			}

			retBinaries[binaryName] = binaryPath
			found = true
			break
		}
		if !found {
			return nil, fmt.Errorf(
				"cannot find provider binary %s, because no binary location matched OS %s and ARCH %s",
				binaryName,
				runtime.GOOS,
				runtime.GOARCH,
			)
		}
	}

	return retBinaries, nil
}

func findBinaryPath(binary *ProviderBinary, targetFolder string) (string, error) {
	binaryPath := getBinaryPath(binary, targetFolder)
	if isUnownedLocalBinary(binary.Path, binaryPath) {
		return prepareLocalSource(binary, binaryPath, targetFolder)
	}
	_, err := os.Stat(binaryPath)
	return binaryPath, err
}

func GetBinaries(context string, config *ProviderConfig) (map[string]string, error) {
	binariesDir, err := GetProviderBinariesDir(context, config.Name)
	if err != nil {
		return nil, err
	}

	return GetBinariesFrom(config, binariesDir)
}

func DownloadBinaries(
	ctx context.Context,
	binaries map[string][]*ProviderBinary,
	targetFolder string,
) (map[string]string, error) {
	retBinaries := map[string]string{}
	for binaryName, binaryLocations := range binaries {
		binaryPath, err := downloadBinaryForPlatform(ctx, binaryName, binaryLocations, targetFolder)
		if err != nil {
			return nil, err
		}
		retBinaries[binaryName] = binaryPath
	}

	return retBinaries, nil
}

func downloadBinaryForPlatform(
	ctx context.Context,
	binaryName string,
	binaryLocations []*ProviderBinary,
	targetFolder string,
) (string, error) {
	for _, binary := range binaryLocations {
		if binary.OS != runtime.GOOS || binary.Arch != runtime.GOARCH {
			continue
		}

		return preparePlatformBinary(ctx, binaryName, binary, targetFolder)
	}
	return "", fmt.Errorf(
		"cannot download provider binary %s, because no binary location matched OS %s and ARCH %s",
		binaryName, runtime.GOOS, runtime.GOARCH)
}

func preparePlatformBinary(
	ctx context.Context,
	binaryName string,
	binary *ProviderBinary,
	targetFolder string,
) (string, error) {
	binaryTargetFolder := filepath.Join(targetFolder, strings.ToLower(binaryName))
	binaryPath := getBinaryPath(binary, binaryTargetFolder)
	if isUnownedLocalBinary(binary.Path, binaryPath) {
		return prepareLocalSource(binary, binaryPath, binaryTargetFolder)
	}
	if verifyOrRemoveBinary(binaryPath, binary.Checksum) || fromCache(binary, binaryTargetFolder) {
		return binaryPath, nil
	}
	if err := verifyAvailableLocalSource(binary); err != nil {
		return "", err
	}
	return downloadWithRetry(ctx, binaryName, binary, binaryTargetFolder)
}

func verifyAvailableLocalSource(binary *ProviderBinary) error {
	if isRemotePath(binary.Path) || filepath.IsAbs(binary.Path) {
		return nil
	}
	_, err := verifyLocalBinary(binary.Path, binary.Checksum)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func isUnownedLocalBinary(source, target string) bool {
	return filepath.IsAbs(source) || sameLocalFile(source, target)
}

func prepareLocalSource(binary *ProviderBinary, source, targetFolder string) (string, error) {
	result, err := verifyLocalBinary(source, binary.Checksum)
	if !filepath.IsAbs(binary.Path) || !errors.Is(err, os.ErrNotExist) {
		return result, err
	}
	target := localTargetPath(binary, targetFolder)
	absTarget, absErr := filepath.Abs(target)
	if absErr != nil || filepath.Clean(absTarget) == filepath.Clean(source) {
		return "", err
	}
	if _, targetErr := verifyLocalBinary(target, binary.Checksum); targetErr == nil {
		return target, nil
	}
	return "", err
}

func verifyLocalBinary(binaryPath, checksum string) (string, error) {
	info, err := os.Stat(binaryPath)
	if err != nil {
		return "", fmt.Errorf("stat provider binary %s: %w", binaryPath, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("provider binary %s is not a regular file", binaryPath)
	}
	if checksum == "" {
		return binaryPath, nil
	}
	actual, err := hash.File(binaryPath)
	if err != nil {
		return "", fmt.Errorf("hash provider binary %s: %w", binaryPath, err)
	}
	if !strings.EqualFold(actual, checksum) {
		return "", fmt.Errorf(
			"provider binary %s SHA-256 mismatch: expected %s, actual %s; regenerate the manifest",
			binaryPath, checksum, actual,
		)
	}
	return binaryPath, nil
}

func sameLocalFile(source, target string) bool {
	if isRemotePath(source) {
		return false
	}
	sourceInfo, err := os.Stat(source)
	if err != nil {
		return false
	}
	targetInfo, err := os.Stat(target)
	return err == nil && os.SameFile(sourceInfo, targetInfo)
}

func downloadWithRetry(
	ctx context.Context,
	binaryName string,
	binary *ProviderBinary,
	targetFolder string,
) (string, error) {
	return downloadWithRetryUsing(binaryName, binary, func() (string, error) {
		return downloadBinary(ctx, binaryName, binary, targetFolder)
	})
}

func downloadWithRetryUsing(
	binaryName string, binary *ProviderBinary, fetch func() (string, error),
) (string, error) {
	var binaryPath string
	err := retry.OnError(downloadBackoff, isRetriableError, func() error {
		path, err := fetch()
		if err != nil {
			return err
		}

		if binary.Checksum != "" {
			if !verifyDownloadedBinary(path, binary, binaryName) {
				return errChecksumVerificationFailed
			}
		}

		binaryPath = path
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("failed to download binary %s: %w", binaryName, err)
	}

	toCache(binary, binaryPath)
	return binaryPath, nil
}

func isRetriableError(err error) bool {
	if err == nil {
		return false
	}

	if errors.Is(err, errChecksumVerificationFailed) {
		return false
	}

	if httpErr, ok := errors.AsType[*download.HTTPStatusError](err); ok {
		return isRetriableHTTPStatus(httpErr.StatusCode)
	}

	if netErr, ok := errors.AsType[net.Error](err); ok {
		return netErr.Timeout()
	}

	if _, ok := errors.AsType[*net.OpError](err); ok {
		return true
	}

	if errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}

	return false
}

// isRetriableHTTPStatus checks if the HTTP status code is retriable.
// 408 (Request Timeout) and 429 (Too Many Requests) are retriable.
// 5xx server errors are retriable, 4xx client errors are not.
func isRetriableHTTPStatus(statusCode int) bool {
	switch statusCode {
	case http.StatusRequestTimeout, http.StatusTooManyRequests:
		return true
	default:
		return statusCode >= http.StatusInternalServerError
	}
}

func verifyDownloadedBinary(
	binaryPath string,
	binary *ProviderBinary,
	binaryName string,
) bool {
	fileHash, err := hash.File(binaryPath)
	if err != nil {
		_ = os.Remove(binaryPath)
		log.Errorf("error hashing %s: %v", binaryPath, err)
		return false
	}
	if !strings.EqualFold(fileHash, binary.Checksum) {
		_ = os.Remove(binaryPath)
		log.Errorf("unexpected file checksum %s != %s for binary %s",
			strings.ToLower(fileHash), strings.ToLower(binary.Checksum), binaryName)
		return false
	}
	return true
}

func toCache(binary *ProviderBinary, binaryPath string) {
	if !isRemotePath(binary.Path) {
		return
	}

	cachedBinaryPath, err := getCachedBinaryPath(binary.Path)
	if err != nil {
		log.Warnf("error resolving cache path: %v", err)
		return
	}

	if err := os.MkdirAll(filepath.Dir(cachedBinaryPath), dirPerms); err != nil {
		log.Warnf("error creating cache directory: %v", err)
		return
	}

	if err := fscopy.File(binaryPath, cachedBinaryPath, filePerms); err != nil {
		log.Warnf("error copying binary to cache: %v", err)
	}
}

func fromCache(binary *ProviderBinary, targetFolder string) bool {
	if !isRemotePath(binary.Path) {
		return false
	}

	binaryPath := getBinaryPath(binary, targetFolder)
	cachedBinaryPath, err := getCachedBinaryPath(binary.Path)
	if err != nil {
		log.Warnf("error resolving cache path: %v", err)
		return false
	}

	if !verifyOrRemoveBinary(cachedBinaryPath, binary.Checksum) {
		return false
	}

	if err := os.MkdirAll(filepath.Dir(binaryPath), dirPerms); err != nil {
		log.Warnf("error creating directory %s: %v", filepath.Dir(binaryPath), err)
		return false
	}

	if err := fscopy.File(cachedBinaryPath, binaryPath, filePerms); err != nil {
		log.Warnf(
			"error copying cached binary from %s to %s: %v",
			cachedBinaryPath,
			binaryPath,
			err,
		)
		return false
	}

	return true
}

func getCachedBinaryPath(url string) (string, error) {
	cacheDir, err := config.DefaultPathManager().ProviderDownloadCacheDir()
	if err != nil {
		return "", fmt.Errorf("provider download cache dir: %w", err)
	}

	h := hash.String(url)

	return filepath.Join(cacheDir, h), nil
}

func verifyOrRemoveBinary(binaryPath, checksum string) bool {
	_, err := os.Stat(binaryPath)
	if err != nil {
		return false
	}

	// verify checksum
	if checksum != "" {
		fileHash, err := hash.File(binaryPath)
		if err != nil || !strings.EqualFold(fileHash, checksum) {
			_ = os.Remove(binaryPath)
			return false
		}
	}

	return true
}

// getBinaryFileName extracts or constructs the binary filename from the ProviderBinary.
// If Name is set, it uses that. Otherwise, it derives the filename from Path and adds
// .exe suffix on Windows if needed.
func getBinaryFileName(binary *ProviderBinary) string {
	if binary.Name != "" {
		return binary.Name
	}
	name := path.Base(binary.Path)
	if runtime.GOOS == windowsOS && !strings.HasSuffix(name, exeSuffix) {
		name += exeSuffix
	}
	return name
}

func getBinaryPath(binary *ProviderBinary, targetFolder string) string {
	if filepath.IsAbs(binary.Path) {
		if _, err := os.Stat(binary.Path); errors.Is(err, os.ErrNotExist) {
			target := localTargetPath(binary, targetFolder)
			if _, targetErr := verifyLocalBinary(target, binary.Checksum); targetErr == nil {
				return target
			}
		}
		return binary.Path
	}

	if !isRemotePath(binary.Path) {
		return localTargetPath(binary, targetFolder)
	}

	if binary.ArchivePath != "" {
		safePath, err := securePath(targetFolder, binary.ArchivePath)
		if err != nil {
			return filepath.Join(targetFolder, filepath.Base(binary.ArchivePath))
		}
		return safePath
	}

	name := getBinaryFileName(binary)
	safePath, err := securePath(targetFolder, name)
	if err != nil {
		return filepath.Join(targetFolder, filepath.Base(name))
	}
	return safePath
}

// securePath ensures that the resolved path stays within the base directory.
// It protects against path traversal attacks using ../ sequences.
func securePath(baseDir, unsafePath string) (string, error) {
	fullPath := filepath.Join(baseDir, filepath.Clean(unsafePath))
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return "", fmt.Errorf("failed to resolve base directory: %w", err)
	}

	absPath, err := filepath.Abs(fullPath)
	if err != nil {
		return "", fmt.Errorf("failed to resolve path: %w", err)
	}

	if !strings.HasPrefix(absPath, absBase+string(filepath.Separator)) && absPath != absBase {
		return "", fmt.Errorf("path %q escapes base directory", unsafePath)
	}

	return absPath, nil
}

func isRemotePath(p string) bool {
	return strings.HasPrefix(p, httpPrefix) || strings.HasPrefix(p, httpsPrefix)
}

func downloadBinary(
	ctx context.Context,
	binaryName string,
	binary *ProviderBinary,
	targetFolder string,
) (string, error) {
	if isRemotePath(binary.Path) {
		if err := os.MkdirAll(targetFolder, dirPerms); err != nil {
			return "", fmt.Errorf("create folder: %w", err)
		}
		return downloadRemoteBinary(ctx, binaryName, binary, targetFolder)
	}

	if _, err := os.Stat(binary.Path); err == nil {
		return handleLocalBinary(binary, targetFolder)
	}

	return handleNonHTTPBinary(binary, targetFolder)
}

func handleLocalBinary(binary *ProviderBinary, targetFolder string) (string, error) {
	if filepath.IsAbs(binary.Path) {
		return binary.Path, nil
	}

	if err := os.MkdirAll(targetFolder, dirPerms); err != nil {
		return "", fmt.Errorf("create folder: %w", err)
	}

	targetPath := localTargetPath(binary, targetFolder)
	if err := copyLocal(binary, targetPath); err != nil {
		_ = os.Remove(targetPath)
		return "", err
	}

	return targetPath, nil
}

func handleNonHTTPBinary(binary *ProviderBinary, targetFolder string) (string, error) {
	targetPath := localTargetPath(binary, targetFolder)
	if _, err := os.Stat(targetPath); err == nil {
		return targetPath, nil
	}
	return "", fmt.Errorf("cannot download %s as scheme is missing", binary.Path)
}

func downloadRemoteBinary(
	ctx context.Context,
	binaryName string,
	binary *ProviderBinary,
	targetFolder string,
) (string, error) {
	var targetPath string
	var err error

	if binary.ArchivePath != "" {
		targetPath, err = downloadArchive(ctx, binaryName, binary, targetFolder)
	} else {
		targetPath, err = downloadFile(ctx, binaryName, binary, targetFolder)
	}

	if err != nil {
		if targetPath != "" {
			_ = os.Remove(targetPath)
		}
		return "", err
	}

	if err := os.Chmod(targetPath, filePerms); err != nil {
		return "", err
	}

	return targetPath, nil
}

func downloadFile(
	ctx context.Context,
	binaryName string,
	binary *ProviderBinary,
	targetFolder string,
) (string, error) {
	name := getBinaryFileName(binary)
	targetPath := filepath.Join(targetFolder, name)

	// Remove any existing file to ensure clean download
	// (could be partial download from previous failed attempt)
	_ = os.Remove(targetPath)

	return downloadAndSaveFile(ctx, binaryName, binary, targetPath)
}

func downloadAndSaveFile(
	ctx context.Context,
	binaryName string,
	binary *ProviderBinary,
	targetPath string,
) (string, error) {
	log.Debugf("downloading binary %s from %s", binaryName, binary.Path)

	body, err := download.File(
		ctx,
		binary.Path,
		download.WithCredentialResolver(gitcredentials.Resolver{}),
	)
	if err != nil {
		return "", fmt.Errorf("download binary: %w", err)
	}
	defer func() { _ = body.Close() }()

	// #nosec G304 - targetPath is constructed from validated binary configuration
	file, err := os.Create(targetPath)
	if err != nil {
		return targetPath, err
	}
	defer func() { _ = file.Close() }()

	if _, err := io.Copy(file, body); err != nil {
		return targetPath, fmt.Errorf("download file: %w", err)
	}

	log.Debugf("downloaded binary %s", binaryName)
	return targetPath, nil
}

func downloadArchive(
	ctx context.Context,
	binaryName string,
	binary *ProviderBinary,
	targetFolder string,
) (string, error) {
	targetPath, err := securePath(targetFolder, binary.ArchivePath)
	if err != nil {
		return "", fmt.Errorf("invalid archive path %q: %w", binary.ArchivePath, err)
	}

	// Remove any existing file to ensure clean download
	// (could be partial download from previous failed attempt)
	_ = os.Remove(targetPath)

	return extractArchive(ctx, archiveDownloadParams{
		binaryName:   binaryName,
		binary:       binary,
		targetFolder: targetFolder,
		targetPath:   targetPath,
	})
}

type archiveDownloadParams struct {
	binaryName   string
	binary       *ProviderBinary
	targetFolder string
	targetPath   string
}

func extractArchive(ctx context.Context, params archiveDownloadParams) (string, error) {
	log.Debugf("downloading binary %s from %s", params.binaryName, params.binary.Path)

	body, err := download.File(
		ctx,
		params.binary.Path,
		download.WithCredentialResolver(gitcredentials.Resolver{}),
	)
	if err != nil {
		return "", err
	}
	defer func() { _ = body.Close() }()

	targetPath, err := extractByFormat(body, params)
	if err != nil {
		return "", err
	}

	log.Debugf("extracted and downloaded archive %s", params.binaryName)
	return targetPath, nil
}

func extractByFormat(body io.ReadCloser, params archiveDownloadParams) (string, error) {
	if isGzipOrTar(params.binary.Path) {
		if err := extract.Extract(body, params.targetFolder); err != nil {
			return "", err
		}
		return params.targetPath, nil
	}

	if strings.HasSuffix(params.binary.Path, zipSuffix) {
		return extractZipArchive(body, params.targetFolder, params.targetPath)
	}

	return "", fmt.Errorf("unrecognized archive format %s", params.binary.Path)
}

func isGzipOrTar(path string) bool {
	return strings.HasSuffix(path, gzSuffix) ||
		strings.HasSuffix(path, tarSuffix) ||
		strings.HasSuffix(path, tgzSuffix)
}

func extractZipArchive(body io.ReadCloser, targetFolder, targetPath string) (string, error) {
	tempFile, err := downloadToTempFile(body)
	if err != nil {
		return "", err
	}
	defer func() { _ = os.Remove(tempFile) }()

	if err := extract.UnzipFolder(tempFile, targetFolder); err != nil {
		return "", err
	}

	return targetPath, nil
}

func downloadToTempFile(reader io.Reader) (string, error) {
	tempFile, err := os.CreateTemp("", config.BinaryName+"-archive-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = tempFile.Close() }()

	if _, err := io.Copy(tempFile, reader); err != nil {
		_ = os.Remove(tempFile.Name())
		return "", err
	}

	return tempFile.Name(), nil
}

// localTargetPath constructs the target path for a local binary.
// Note: Does not add .exe suffix as local paths already have correct extensions.
func localTargetPath(binary *ProviderBinary, targetFolder string) string {
	name := binary.Name
	if name == "" {
		name = filepath.Base(binary.Path)
	}
	return filepath.Join(targetFolder, name)
}

func copyLocal(binary *ProviderBinary, targetPath string) error {
	targetPathStat, err := os.Stat(targetPath)
	if err == nil {
		binaryStat, err := os.Stat(binary.Path)
		if err != nil {
			return err
		}
		if targetPathStat.Size() == binaryStat.Size() &&
			!binaryStat.ModTime().After(targetPathStat.ModTime()) {
			return nil
		}
	}

	return fscopy.File(binary.Path, targetPath, filePerms)
}
