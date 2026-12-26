package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/blang/semver/v4"
	"gopkg.in/yaml.v3"
)

var stableToBeta = map[string]string{
	"latest.yml":       "beta.yml",
	"latest-mac.yml":   "beta-mac.yml",
	"latest-linux.yml": "beta-linux.yml",
}

func manifestVersion(data []byte) (semver.Version, error) {
	var manifest struct {
		Version string `yaml:"version"`
	}
	if err := yaml.Unmarshal(data, &manifest); err != nil {
		return semver.Version{}, err
	}
	return semver.Parse(manifest.Version)
}

func fetchManifest(ctx context.Context, url string) (data []byte, found bool, err error) {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return nil, false, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = resp.Body.Close() }()
	switch resp.StatusCode {
	case http.StatusNotFound:
		return nil, false, nil
	case http.StatusOK:
		data, err = io.ReadAll(resp.Body)
		return data, err == nil, err
	default:
		return nil, false, fmt.Errorf("fetch %s: %s", url, resp.Status)
	}
}

type betaFeed struct {
	outputDir string
	url       string
}

func (f betaFeed) hasNewer(ctx context.Context, beta string, version semver.Version) (bool, error) {
	published, found, err := fetchManifest(ctx, strings.TrimSuffix(f.url, "/")+"/"+beta)
	if err != nil || !found {
		return false, err
	}
	current, err := manifestVersion(published)
	if err != nil {
		return false, fmt.Errorf("version of published %s: %w", beta, err)
	}
	if current.LTE(version) {
		return false, nil
	}
	fmt.Printf("Kept %s at %s, newer than %s\n", beta, current, version)
	return true, nil
}

func (f betaFeed) promote(ctx context.Context, stable, beta string) error {
	outputDir := f.outputDir
	data, err := os.ReadFile(filepath.Join(outputDir, stable))
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	version, err := manifestVersion(data)
	if err != nil {
		return fmt.Errorf("version of %s: %w", stable, err)
	}
	newer, err := f.hasNewer(ctx, beta, version)
	if err != nil || newer {
		return err
	}
	if err := os.WriteFile(filepath.Join(outputDir, beta), data, 0o644); err != nil {
		return err
	}
	fmt.Printf("Wrote %s for %s\n", beta, version)
	return nil
}

func promoteToBeta(ctx context.Context, outputDir, feedURL string) error {
	feed := betaFeed{outputDir: outputDir, url: feedURL}
	for stable, beta := range stableToBeta {
		if err := feed.promote(ctx, stable, beta); err != nil {
			return err
		}
	}
	return nil
}
