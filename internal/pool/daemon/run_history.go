package daemon

import (
	"context"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/devsy-org/devsy/internal/pool/provider"
)

const (
	maxOutputChunk    = 32 << 10
	maxRunFollowers   = 4
	maxTotalFollowers = 16
	maxLiveOutput     = 2 * provider.MaxExecOutputCap
)

type history struct {
	followers atomic.Int32
	mu        sync.Mutex
	frames    []frame
	changed   chan struct{}
	cancel    context.CancelFunc
	liveBytes int
	liveFrom  int
	detached  bool
	replay    bool
}

func (f frame) terminal() bool { return f.Type == frameExit || f.Type == frameError }

func (h *history) session() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.frames) == 0 {
		return ""
	}
	return h.frames[0].Session
}

func (h *history) markReplay() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.replay = true
}

func (h *history) replayOnly() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.replay
}

func (h *history) add(f frame) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.frames = append(h.frames, f)
	close(h.changed)
	h.changed = make(chan struct{})
}

func (h *history) addLive(f frame) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.frames = append(h.frames, f)
	h.liveBytes += len(f.Data)
	for ; h.liveBytes > maxLiveOutput && h.liveFrom < len(h.frames)-1; h.liveFrom++ {
		old := h.frames[h.liveFrom]
		if old.Type == "stdout" || old.Type == "stderr" {
			h.liveBytes -= len(old.Data)
			h.frames[h.liveFrom] = frame{}
		}
	}
	close(h.changed)
	h.changed = make(chan struct{})
}

func (h *history) output(kind string, data []byte) {
	for chunk := range slices.Chunk(data[max(len(data)-provider.MaxExecOutputCap, 0):], maxOutputChunk) {
		h.add(frame{Type: kind, Data: chunk})
	}
}

func (h *history) follow(ctx context.Context, send func(frame) error) {
	h.followFrom(ctx, 0, send)
}

func (h *history) followFrom(
	ctx context.Context, offset int, send func(frame) error,
) (next int, finished bool) {
	for {
		h.mu.Lock()
		frames, changed := slices.Clone(h.frames[offset:]), h.changed
		h.mu.Unlock()
		for _, f := range frames {
			if f.Type != "" && (send(f) != nil || f.terminal()) {
				return offset, true
			}
			offset++
		}
		select {
		case <-ctx.Done():
			return offset, false
		case <-changed:
		}
	}
}

func (h *history) flush(offset int, send func(frame) error) {
	h.mu.Lock()
	frames := slices.Clone(h.frames[offset:])
	h.mu.Unlock()
	for _, f := range frames {
		if f.Type != "" && (send(f) != nil || f.terminal()) {
			return
		}
	}
}

func sendExisting(send func(frame) error) func(frame) error {
	return func(f frame) error {
		if f.Type == frameAccepted {
			existing := true
			f.Existing = &existing
		}
		return send(f)
	}
}

func (s *runService) takeFollower(h *history) func() {
	if h.followers.Add(1) > maxRunFollowers {
		h.followers.Add(-1)
		return nil
	}
	if s.followers.Add(1) > maxTotalFollowers {
		s.followers.Add(-1)
		h.followers.Add(-1)
		return nil
	}
	return func() {
		s.followers.Add(-1)
		h.followers.Add(-1)
	}
}

func followerLimitFrame() frame {
	return frame{Type: frameError, Code: "pool_full", Message: "run follower limit reached"}
}

func (s *runService) followDuplicate(ctx context.Context, h *history, send func(frame) error) {
	release := s.takeFollower(h)
	if release == nil {
		_ = send(followerLimitFrame())
		return
	}
	defer release()
	h.follow(ctx, send)
}
