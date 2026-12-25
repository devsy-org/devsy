package engine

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
