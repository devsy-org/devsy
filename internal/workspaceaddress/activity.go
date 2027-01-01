package workspaceaddress

import (
	"errors"
	"sync"
	"time"

	"github.com/devsy-org/devsy/pkg/log"
)

type hold interface {
	Done() <-chan struct{}
	Close() error
}

type activityHold struct {
	linger  time.Duration
	open    func() (hold, error)
	removed <-chan struct{}

	opening sync.Mutex

	mu       sync.Mutex
	active   int
	closed   bool
	held     hold
	idle     *time.Timer
	period   int
	failed   error
	failedAt time.Time
}

func (h *activityHold) begin() error {
	h.mu.Lock()
	h.active++
	if h.idle != nil {
		h.idle.Stop()
	}
	h.mu.Unlock()
	err := h.ensure()
	if err != nil {
		h.end()
		return err
	}
	return nil
}

func (h *activityHold) end() {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.active--
	h.armLocked()
}

func (h *activityHold) ensure() error {
	h.opening.Lock()
	defer h.opening.Unlock()
	if done, err := h.current(); done {
		return err
	}
	held, err := h.open()
	h.mu.Lock()
	defer h.mu.Unlock()
	if err != nil {
		h.failed, h.failedAt = err, time.Now()
		return err
	}
	if h.closed {
		go func() { _ = held.Close() }()
		return errRemoved
	}
	h.held, h.failed = held, nil
	h.armLocked()
	go h.watch(held)
	return nil
}

func (h *activityHold) current() (bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	switch {
	case h.closed:
		return true, errRemoved
	case h.held != nil && alive(h.held):
		return true, nil
	case h.failed != nil && time.Since(h.failedAt) < retryAfter:
		return true, h.failed
	}
	h.held = nil
	return false, nil
}

func (h *activityHold) watch(held hold) {
	<-held.Done()
	for h.lost(held) {
		err := h.ensure()
		if err == nil || errors.Is(err, errRemoved) {
			return
		}
		log.Warnf("record workspace activity: %v", err)
		select {
		case <-h.removed:
			return
		case <-time.After(retryAfter):
		}
	}
}

func (h *activityHold) lost(held hold) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.held == held {
		h.held = nil
	}
	return h.held == nil && h.active > 0 && !h.closed
}

func alive(held hold) bool {
	select {
	case <-held.Done():
		return false
	default:
		return true
	}
}

func (h *activityHold) armLocked() {
	if h.active > 0 || h.held == nil {
		return
	}
	if h.idle != nil {
		h.idle.Stop()
	}
	h.period++
	period := h.period
	h.idle = time.AfterFunc(h.linger, func() { h.release(period) })
}

func (h *activityHold) release(period int) {
	h.mu.Lock()
	var held hold
	if h.active == 0 && period == h.period {
		held, h.held = h.held, nil
	}
	h.mu.Unlock()
	if held != nil {
		_ = held.Close()
	}
}

func (h *activityHold) close() {
	h.mu.Lock()
	h.closed = true
	held := h.held
	h.held = nil
	h.mu.Unlock()
	if held != nil {
		_ = held.Close()
	}
}
