package providercatalog

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/blang/semver/v4"
	devsyhttp "github.com/devsy-org/devsy/internal/http"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
)

const (
	DefaultURL = "https://raw.githubusercontent.com/" + config.RepoOwner + "/providers/main/providers.json"

	schemaVersion = 1
	fetchTimeout  = 5 * time.Second
	maxSize       = 1 << 20
)

//go:embed providers.json
var embedded []byte

var (
	namePattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	sourcePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+$`)
)

type Entry struct {
	Name     string        `json:"name"`
	Source   string        `json:"source"`
	Requires []Requirement `json:"requires,omitempty"`

	Status     string `json:"status,omitempty"`
	ReplacedBy string `json:"replacedBy,omitempty"`
	Message    string `json:"message,omitempty"`
}

const (
	StatusDeprecated = "deprecated"
	StatusRetired    = "retired"
)

type Requirement struct {
	From  string `json:"from"`
	Devsy string `json:"devsy"`
}

type document struct {
	SchemaVersion int     `json:"schemaVersion"`
	Providers     []Entry `json:"providers"`
}

type Catalog struct {
	entries []Entry
}

func Load(ctx context.Context) (*Catalog, error) {
	custom := os.Getenv(config.EnvProviderCatalogURL)
	url := custom
	if url == "" {
		url = DefaultURL
	}

	catalog, err := fetch(ctx, url)
	if err == nil {
		return catalog, nil
	}
	if custom != "" || ctx.Err() != nil {
		return nil, fmt.Errorf(
			"load provider catalog from %s: %w",
			config.EnvProviderCatalogURL,
			err,
		)
	}

	log.Debugf("using the built-in provider catalog: %v", err)
	return parse(embedded)
}

func EmbeddedNames() []string {
	catalog, err := parse(embedded)
	if err != nil {
		return nil
	}
	return catalog.Names()
}

func (c *Catalog) Names() []string {
	names := make([]string, 0, len(c.entries))
	for _, entry := range c.entries {
		if entry.Status == StatusRetired {
			continue
		}
		names = append(names, entry.Name)
	}
	return names
}

func (c *Catalog) Entry(name string) (Entry, bool) {
	for _, entry := range c.entries {
		if entry.Name == name {
			return entry, true
		}
	}
	return Entry{}, false
}

func (c *Catalog) Source(name string) (string, bool) {
	for _, entry := range c.entries {
		if entry.Name == name {
			return entry.Source, true
		}
	}
	return "", false
}

func (c *Catalog) DevsyRange(source, providerVersion string) string {
	source = strings.TrimPrefix(source, "github.com/")
	for _, entry := range c.entries {
		if strings.EqualFold(entry.Source, source) {
			return entry.devsyRange(providerVersion)
		}
	}
	return ""
}

func (e Entry) devsyRange(providerVersion string) string {
	wanted, err := semver.Parse(strings.TrimPrefix(providerVersion, "v"))
	if err != nil {
		return ""
	}
	found := false
	var newest semver.Version
	result := ""
	for _, requirement := range e.Requires {
		from, err := semver.Parse(strings.TrimPrefix(requirement.From, "v"))
		if err != nil || from.GT(wanted) || (found && from.LT(newest)) {
			continue
		}
		if _, err := semver.ParseRange(requirement.Devsy); err != nil {
			continue
		}
		found, newest, result = true, from, requirement.Devsy
	}
	return result
}

func fetch(ctx context.Context, url string) (*Catalog, error) {
	ctx, cancel := context.WithTimeout(ctx, fetchTimeout)
	defer cancel()

	//nolint:gosec // the URL is the default catalog or one the user configured
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	//nolint:gosec // same URL as the request above
	resp, err := devsyhttp.GetHTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status code %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxSize))
	if err != nil {
		return nil, err
	}
	return parse(body)
}

func parse(data []byte) (*Catalog, error) {
	var doc document
	if err := json.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("parse provider catalog: %w", err)
	}
	if doc.SchemaVersion != schemaVersion {
		return nil, fmt.Errorf("unsupported provider catalog schema version %d", doc.SchemaVersion)
	}

	seen := make(map[string]bool, len(doc.Providers))
	entries := make([]Entry, 0, len(doc.Providers))
	for _, entry := range doc.Providers {
		if !namePattern.MatchString(entry.Name) || !sourcePattern.MatchString(entry.Source) ||
			seen[entry.Name] {
			log.Debugf("ignoring invalid provider catalog entry %q", entry.Name)
			continue
		}
		seen[entry.Name] = true
		entries = append(entries, entry)
	}
	if len(entries) == 0 {
		return nil, errors.New("provider catalog has no usable entries")
	}
	for i := range entries {
		if entries[i].ReplacedBy == entries[i].Name || !seen[entries[i].ReplacedBy] {
			entries[i].ReplacedBy = ""
		}
	}
	slices.SortFunc(entries, func(a, b Entry) int { return strings.Compare(a.Name, b.Name) })
	return &Catalog{entries: entries}, nil
}
