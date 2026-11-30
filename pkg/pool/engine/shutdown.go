package engine

import (
	"context"
	"errors"
)

// ErrShuttingDown reports that the engine no longer accepts work.
var ErrShuttingDown = errors.New("pool is shutting down")

// Shutdown refuses new runs and ends live sessions using the supplied cleanup
// deadline. Sessions already ending keep their recorded end reason.
func (e *Engine) Shutdown(ctx context.Context) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stopping = true
	sessions, err := e.store.List()
	if err != nil {
		return err
	}
	var endErr error
	for _, s := range sessions {
		if ctx.Err() != nil {
			break
		}
		if endable(s.State) {
			_, err := e.endSessionLocked(ctx, s.ID, EndInterrupted)
			endErr = errors.Join(endErr, err)
		}
	}
	return errors.Join(endErr, ctx.Err())
}
