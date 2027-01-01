package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/pool/session"
)

const (
	outputsName = "outputs"
	outputExt   = ".jsonl"
	tempPrefix  = ".tmp-"
)

var errIncompleteOutput = errors.New("saved output has no result")

type outputStore struct{ dir string }

func (o outputStore) path(id string) string {
	return filepath.Join(o.dir, id+outputExt)
}

func (o outputStore) save(ctx context.Context, h *history) {
	h.mu.Lock()
	frames, replay := slices.Clone(h.frames), h.replay
	h.mu.Unlock()
	if replay || len(frames) == 0 || !session.ValidID(frames[0].Session) {
		return
	}
	id := frames[0].Session
	if err := o.write(id, frames); err != nil {
		slog.WarnContext(ctx, "could not save pool job output", "session", id)
	}
}

func (o outputStore) write(id string, frames []frame) (err error) {
	if err := os.MkdirAll(o.dir, 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(o.dir, tempPrefix+"*")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, os.Remove(file.Name()))
		}
	}()
	writer := bufio.NewWriter(file)
	encoder := json.NewEncoder(writer)
	for _, f := range frames {
		if f.Type == "" {
			continue
		}
		if err := encoder.Encode(f); err != nil {
			return errors.Join(err, file.Close())
		}
	}
	if err := errors.Join(writer.Flush(), file.Sync(), file.Close()); err != nil {
		return err
	}
	return os.Rename(file.Name(), o.path(id))
}

func (o outputStore) load(id string) (frames []frame, err error) {
	file, err := os.Open(filepath.Clean(o.path(id)))
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, file.Close()) }()
	decoder := json.NewDecoder(file)
	for {
		var f frame
		switch err := decoder.Decode(&f); {
		case errors.Is(err, io.EOF):
			if len(frames) == 0 || !frames[len(frames)-1].terminal() {
				return nil, errIncompleteOutput
			}
			return frames, nil
		case err != nil:
			return nil, err
		}
		frames = append(frames, f)
	}
}

func (o outputStore) removeTemporary(ctx context.Context) {
	entries, err := os.ReadDir(o.dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !entry.Type().IsRegular() || !strings.HasPrefix(entry.Name(), tempPrefix) {
			continue
		}
		if err := os.Remove(filepath.Join(o.dir, entry.Name())); err != nil {
			slog.WarnContext(ctx, "could not remove unfinished pool output")
		}
	}
}

type sessionLoader interface {
	Load(string) (session.Session, error)
}

func (o outputStore) pruneAfter(
	pass func(context.Context) (time.Time, error), sessions sessionLoader,
) func(context.Context) (time.Time, error) {
	return func(ctx context.Context) (time.Time, error) {
		next, err := pass(ctx)
		o.prune(ctx, sessions)
		return next, err
	}
}

func (o outputStore) prune(ctx context.Context, sessions sessionLoader) {
	entries, err := os.ReadDir(o.dir)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			slog.WarnContext(ctx, "could not list saved pool output")
		}
		return
	}
	for _, entry := range entries {
		id, ok := strings.CutSuffix(entry.Name(), outputExt)
		if !ok || !session.ValidID(id) {
			continue
		}
		if _, err := sessions.Load(id); errors.Is(err, session.ErrNotFound) {
			if err := os.Remove(o.path(id)); err != nil {
				slog.WarnContext(ctx, "could not remove saved pool output", "session", id)
			}
		}
	}
}
