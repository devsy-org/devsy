package engine

import "context"

func (e *Engine) outsideLock(id string, work func() error) error {
	done := make(chan struct{})
	e.unlocked[id] = done
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.unlocked, id)
		close(done)
	}()
	return work()
}

func (e *Engine) worksOutsideLock(id string) bool {
	return e.unlocked[id] != nil
}

func (e *Engine) waitForUnlockedWork() {
	for len(e.unlocked) > 0 {
		var done chan struct{}
		for _, done = range e.unlocked {
			break
		}
		e.mu.Unlock()
		<-done
		e.mu.Lock()
	}
}

func (e *Engine) waitForRemoval(ctx context.Context) bool {
	for id := range e.removals {
		done := e.unlocked[id]
		if done == nil {
			continue
		}
		e.mu.Unlock()
		select {
		case <-done:
		case <-ctx.Done():
		}
		e.mu.Lock()
		return ctx.Err() == nil && !e.isStopping()
	}
	return false
}
