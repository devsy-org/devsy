package poolconfig

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"regexp"
	"time"

	yamlv3 "gopkg.in/yaml.v3"
)

const (
	defaultSpawnTimeout = 10 * time.Minute
	defaultIdleTimeout  = 15 * time.Minute
	defaultTTL          = 8 * time.Hour
	defaultJobTimeout   = 2 * time.Hour
	defaultRetainDays   = 30
	maxFileSize         = 1 << 20
)

var errFileTooLarge = fmt.Errorf("pool config is larger than %d bytes", maxFileSize)

var yamlLinePattern = regexp.MustCompile(`^(?:error converting YAML to JSON: )?yaml: line (\d+):`)

// Load reads, defaults and validates a pool.yaml file.
func Load(path string) (*Pool, error) {
	f, err := os.Open(path) //nolint:gosec // path is the pool file the operator named
	if err != nil {
		return nil, fmt.Errorf("read pool config: %w", err)
	}
	defer func() { _ = f.Close() }()
	data, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return nil, fmt.Errorf("read pool config: %w", err)
	}
	return Parse(data)
}

// Parse decodes pool.yaml content, rejecting unknown fields, then applies
// defaults and validates the result. Errors give the line where one exists.
func Parse(data []byte) (*Pool, error) {
	if len(data) > maxFileSize {
		return nil, errFileTooLarge
	}
	tree, lines, err := decodeDocument(data)
	if err != nil {
		return nil, fmt.Errorf("parse pool config: %w", err)
	}
	raw, err := json.Marshal(tree)
	if err != nil {
		return nil, fmt.Errorf("parse pool config: %w", err)
	}
	var p Pool
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("parse pool config: %w", decodeError(err))
	}
	p.ApplyDefaults()
	if err := p.validate(lines); err != nil {
		return nil, err
	}
	return &p, nil
}

func (p *Pool) ApplyDefaults() {
	s := &p.Spec
	if s.Capacity.MaxConcurrent == 0 {
		s.Capacity.MaxConcurrent = 1
	}
	defaultDuration(&s.Lifecycle.TTL, defaultTTL)
	ttl := s.Lifecycle.TTL.Duration
	if ttl <= 0 {
		ttl = defaultTTL
	}
	defaultDuration(&s.Lifecycle.SpawnTimeout, min(defaultSpawnTimeout, ttl))
	defaultDuration(&s.Lifecycle.IdleTimeout, min(defaultIdleTimeout, ttl))
	defaultDuration(&s.Lifecycle.JobTimeout, min(defaultJobTimeout, ttl))
	s.applyEgressDefaults()
	for i := range s.Credentials {
		defaultCredential(&s.Credentials[i])
	}
	if s.Audit.RetainDays == 0 {
		s.Audit.RetainDays = defaultRetainDays
	}
}

// decodeDocument reads exactly one YAML document into JSON values and the
// line of each field path.
func decodeDocument(data []byte) (doc any, lines map[string]int, err error) {
	dec := yamlv3.NewDecoder(bytes.NewReader(data))
	var node yamlv3.Node
	if err := dec.Decode(&node); err != nil {
		if errors.Is(err, io.EOF) {
			return nil, nil, nil
		}
		return nil, nil, decodeError(err)
	}
	d := decoder{lines: map[string]int{}}
	var tree any
	for _, root := range node.Content {
		var err error
		if tree, err = d.value(root, reflect.TypeFor[Pool](), fieldPath{}); err != nil {
			return nil, nil, err
		}
	}
	var extra yamlv3.Node
	if err := dec.Decode(&extra); !errors.Is(err, io.EOF) {
		return nil, nil, errors.New("file must contain exactly one YAML document")
	}
	return tree, d.lines, nil
}

func defaultDuration(d *Duration, value time.Duration) {
	if d.Duration == 0 {
		d.Duration = value
	}
}

// decodeError keeps only the line of a decoder error. Decoders quote the
// offending value or map key, which may be a pasted secret, so nothing is
// taken from the free text after the decoder's fixed prefix.
func decodeError(err error) error {
	if m := yamlLinePattern.FindStringSubmatch(err.Error()); m != nil {
		return fmt.Errorf("invalid YAML at line %s", m[1])
	}
	return errors.New("invalid YAML or a value of the wrong type")
}
