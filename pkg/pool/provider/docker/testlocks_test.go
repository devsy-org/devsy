package docker

import (
	"os"
	"sync"
)

// poolLockSet hands a test provider the pool lock its calls need, taking one
// per pool the first time that pool is used and keeping it until release.
type poolLockSet struct {
	root string
	mu   sync.Mutex
	held map[string]PoolLock
	free []func()
}

func newPoolLockSet(root string) *poolLockSet {
	return &poolLockSet{root: root, held: map[string]PoolLock{}}
}

func (s *poolLockSet) source(pool string) (PoolLock, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if l, ok := s.held[pool]; ok {
		return l, nil
	}
	l, free, err := takePoolLock(s.root, pool)
	if err != nil {
		return nil, err
	}
	s.held[pool] = l
	s.free = append(s.free, free)
	return l, nil
}

func (s *poolLockSet) release() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, free := range s.free {
		free()
	}
	s.free = nil
	s.held = map[string]PoolLock{}
}

// testRoot stands in for a root label where a test builds create arguments.
const testRoot = "0123456789abcdef"

// testRootFor returns the root label the shared test locks give pool.
func testRootFor(pool string) string {
	l, err := sharedLocks.source(pool)
	if err != nil {
		panic(err)
	}
	id, err := rootID(l.Dir())
	if err != nil {
		panic(err)
	}
	return id
}

var sharedLocks *poolLockSet

func setupSharedLocks() {
	root, err := os.MkdirTemp("", "devsy-pool-test-")
	if err != nil {
		panic(err)
	}
	sharedLocks = newPoolLockSet(root)
}

func teardownSharedLocks() {
	sharedLocks.release()
	_ = os.RemoveAll(sharedLocks.root)
}

// newLocked returns a provider that holds the pool lock of every pool it is
// asked about, the way the engine's process does.
func newLocked(r Runner, options ...Option) *Provider {
	p := New(r, options...)
	p.lockSource = sharedLocks.source
	return p
}
