// Package supportbundle gathers what a Devsy bug report needs, with secrets
// removed, into files the user can read before sharing them.
package supportbundle

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const (
	maxFileBytes   = 1 << 20
	maxRuns        = 3
	maxDesktopLogs = 5
)

type File struct {
	Name string
	Data []byte
}

type Options struct {
	DataDir        string
	Home           string
	DesktopLogDirs []string
	Environment    []string
	About          string
}

type collector struct {
	opts    Options
	cleaner cleaner
	files   []File
}

func Collect(opts Options) ([]File, error) {
	stored := storedSecrets(opts.DataDir)
	environment := append(slices.Clone(opts.Environment), stored.environment...)
	c := &collector{opts: opts, cleaner: newCleaner(environment, stored.passwords, opts.Home)}

	c.add("about.txt", c.cleaner.text([]byte(opts.About)))

	steps := []func() error{
		c.addConfig,
		c.addWorkspaces,
		c.addCLILogs,
		c.addEvents,
		c.addRuns,
		c.addDesktopLogs,
	}
	for _, step := range steps {
		if err := step(); err != nil {
			return nil, err
		}
	}
	return c.files, nil
}

func (c *collector) add(name string, data []byte) {
	if len(data) > 0 {
		c.files = append(c.files, File{Name: name, Data: data})
	}
}

func (c *collector) addRecords(name, source string) error {
	data, err := readTail(source)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("read %s: %w", name, err)
	}
	c.add(name, c.cleaner.records(data))
	return nil
}

func readTail(source string) ([]byte, error) {
	info, err := os.Lstat(source)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fs.ErrNotExist
	}
	file, err := os.Open(filepath.Clean(source))
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()

	truncated := info.Size() > maxFileBytes
	if truncated {
		if _, err := file.Seek(-maxFileBytes, io.SeekEnd); err != nil {
			return nil, err
		}
	}
	data, err := io.ReadAll(io.LimitReader(file, maxFileBytes))
	if err != nil {
		return nil, err
	}
	if truncated {
		_, data, _ = bytes.Cut(data, []byte("\n"))
	}
	return data, nil
}

func (c *collector) addCLILogs() error {
	for _, name := range []string{"cli.log.1", "cli.log"} {
		source := filepath.Join(c.opts.DataDir, "state", "logs", name)
		if err := c.addRecords(path.Join("cli", name), source); err != nil {
			return err
		}
	}
	return nil
}

func (c *collector) addEvents() error {
	dir := filepath.Join(c.opts.DataDir, "state", "workspace-events")
	segments, err := filepath.Glob(filepath.Join(dir, "events-*.ndjson"))
	if err != nil {
		return err
	}
	for _, segment := range segments {
		if err := c.addRecords(path.Join("events", filepath.Base(segment)), segment); err != nil {
			return err
		}
	}
	return nil
}

type found struct {
	path     string
	modified int64
}

func newest(limit int, root string, match func(string) bool) ([]string, error) {
	var matches []found
	err := filepath.WalkDir(root, func(current string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() || !match(entry.Name()) {
			return ignoreMissing(err)
		}
		info, err := entry.Info()
		if err != nil {
			return ignoreMissing(err)
		}
		matches = append(matches, found{path: current, modified: info.ModTime().UnixNano()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.SortFunc(matches, func(a, b found) int { return int(b.modified - a.modified) })
	paths := make([]string, 0, limit)
	for _, match := range matches[:min(limit, len(matches))] {
		paths = append(paths, match.path)
	}
	return paths, nil
}

func ignoreMissing(err error) error {
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return err
}

func (c *collector) addTree(prefix, root string, files []string) error {
	for _, file := range files {
		relative, err := filepath.Rel(root, file)
		if err != nil {
			return err
		}
		if err := c.addRecords(path.Join(prefix, filepath.ToSlash(relative)), file); err != nil {
			return err
		}
	}
	return nil
}

func (c *collector) addRuns() error {
	root := filepath.Join(c.opts.DataDir, "state", "workspace-logs", "runs")
	manifests, err := newest(
		maxRuns,
		root,
		func(name string) bool { return name == "manifest.json" },
	)
	if err != nil {
		return err
	}
	for _, manifest := range manifests {
		run := filepath.Dir(manifest)
		records, err := newest(50, run, func(name string) bool {
			return name == "manifest.json" || strings.HasSuffix(name, ".jsonl")
		})
		if err != nil {
			return err
		}
		if err := c.addTree("runs", root, records); err != nil {
			return err
		}
	}
	return nil
}

func (c *collector) addDesktopLogs() error {
	roots := append(
		[]string{filepath.Join(c.opts.DataDir, "desktop", "logs")},
		c.opts.DesktopLogDirs...,
	)
	for i, root := range roots {
		logs, err := newest(maxDesktopLogs, root, func(name string) bool {
			return strings.HasSuffix(name, ".log")
		})
		if err != nil {
			return err
		}
		prefix := "desktop"
		if i > 0 {
			prefix = "desktop-app"
		}
		if err := c.addTree(prefix, root, logs); err != nil {
			return err
		}
	}
	return nil
}

func Write(target string, files []File) (err error) {
	out, err := os.OpenFile(filepath.Clean(target), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return fmt.Errorf("create bundle: %w", err)
	}
	defer func() { err = errors.Join(err, out.Close()) }()

	archive := zip.NewWriter(out)
	for _, file := range files {
		entry, err := archive.Create(file.Name)
		if err != nil {
			return err
		}
		if _, err := entry.Write(file.Data); err != nil {
			return err
		}
	}
	return archive.Close()
}
