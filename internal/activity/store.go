package activity

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/gofrs/flock"
)

const (
	eventsFile   = "events.jsonl"
	stateFile    = "state.json"
	lockFile     = "lock"
	maxLogBytes  = 8 << 20
	maxLineBytes = 64 << 10
	idBytes      = 16
)

type state struct {
	Log  string `json:"log"`
	Next uint64 `json:"next"`
}

type Page struct {
	Log    string  `json:"log"`
	First  uint64  `json:"first"`
	Next   uint64  `json:"next"`
	Events []Event `json:"events"`
}

type Query struct {
	After     uint64
	Limit     int
	Workspace string
}

type Store struct {
	dir      string
	maxBytes int64
}

func NewStore(dir string) *Store { return &Store{dir: dir, maxBytes: maxLogBytes} }

func (s *Store) Append(event Event) (Event, error) {
	unlock, err := s.lock()
	if err != nil {
		return event, err
	}
	defer unlock()

	current, err := s.loadState()
	if err != nil {
		return event, err
	}
	event.ID = randomID()
	event.Seq = current.Next
	event.Time = time.Now().UTC()
	line, err := json.Marshal(event)
	if err != nil {
		return event, err
	}
	current.Next++
	if err := s.saveState(current); err != nil {
		return event, err
	}
	if err := s.rotate(); err != nil {
		return event, err
	}
	return event, s.write(line)
}

func (s *Store) Read(query Query) (Page, error) {
	page := Page{Events: []Event{}, Next: query.After}
	unlock, err := s.lock()
	if err != nil {
		return page, err
	}
	defer unlock()

	current, err := s.loadState()
	if err != nil {
		return page, err
	}
	if err := s.saveState(current); err != nil {
		return page, err
	}
	page.Log = current.Log
	events, err := s.events()
	if err != nil {
		return page, err
	}
	page.First = current.Next
	if len(events) > 0 {
		page.First = events[0].Seq
	}
	page.collect(events, query)
	return page, nil
}

func (p *Page) collect(events []Event, query Query) {
	for _, event := range events {
		if event.Seq <= query.After {
			continue
		}
		if query.Limit > 0 && len(p.Events) == query.Limit {
			return
		}
		p.Next = event.Seq
		if query.Workspace == "" || query.Workspace == event.Workspace.Name {
			p.Events = append(p.Events, event)
		}
	}
}

func (s *Store) lock() (func(), error) {
	if err := os.MkdirAll(s.dir, 0o700); err != nil {
		return nil, err
	}
	lock := flock.New(filepath.Join(s.dir, lockFile))
	if err := lock.Lock(); err != nil {
		return nil, err
	}
	return func() { _ = lock.Unlock() }, nil
}

func (s *Store) loadState() (state, error) {
	current := state{Log: randomID(), Next: 1}
	data, err := os.ReadFile(filepath.Join(s.dir, stateFile))
	if errors.Is(err, fs.ErrNotExist) {
		return current, nil
	}
	if err != nil {
		return current, err
	}
	err = json.Unmarshal(data, &current)
	return current, err
}

func (s *Store) saveState(current state) error {
	data, err := json.Marshal(current)
	if err != nil {
		return err
	}
	return provider.WriteFileAtomic(filepath.Join(s.dir, stateFile), data, 0o600)
}

func (s *Store) write(line []byte) error {
	out, err := os.OpenFile(
		filepath.Join(s.dir, eventsFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = out.Write(append(line, '\n'))
	return errors.Join(err, out.Close())
}

func (s *Store) rotate() error {
	path := filepath.Join(s.dir, eventsFile)
	info, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) || (err == nil && info.Size() < s.maxBytes) {
		return nil
	}
	if err != nil {
		return err
	}
	data, err := os.ReadFile(path) // #nosec G304 -- fixed name in Devsy's state folder
	if err != nil {
		return err
	}
	half := data[len(data)/2:]
	_, kept, _ := bytes.Cut(half, []byte{'\n'})
	return provider.WriteFileAtomic(path, kept, 0o600)
}

func (s *Store) events() ([]Event, error) {
	in, err := os.Open(filepath.Join(s.dir, eventsFile))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = in.Close() }()
	var events []Event
	scanner := bufio.NewScanner(in)
	scanner.Buffer(nil, maxLineBytes)
	for scanner.Scan() {
		var event Event
		if json.Unmarshal(scanner.Bytes(), &event) == nil {
			events = append(events, event)
		}
	}
	return events, scanner.Err()
}

func randomID() string {
	value := make([]byte, idBytes)
	_, _ = rand.Read(value)
	return hex.EncodeToString(value)
}
