package workspaceaddress

import "sync"

type endpointSet struct {
	mu      sync.Mutex
	entries map[string]*endpoint
	closing sync.WaitGroup
}

func (s *endpointSet) get(record Record, connect Connector) *endpoint {
	s.mu.Lock()
	defer s.mu.Unlock()
	entry, ok := s.entries[record.Name]
	if ok && entry.record.belongsTo(record.Context, record.Workspace) {
		return entry
	}
	if ok {
		s.closing.Go(entry.close)
	}
	entry = newEndpoint(record, connect)
	s.entries[record.Name] = entry
	return entry
}

func (s *endpointSet) retain(records map[string]Record) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for name, entry := range s.entries {
		record, ok := records[name]
		if !ok || !entry.record.belongsTo(record.Context, record.Workspace) {
			s.closing.Go(entry.close)
			delete(s.entries, name)
		}
	}
}

func (s *endpointSet) closeAll() {
	s.retain(nil)
	s.closing.Wait()
}
