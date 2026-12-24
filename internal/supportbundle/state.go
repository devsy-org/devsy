package supportbundle

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"

	"sigs.k8s.io/yaml"
)

const hidden = "***"

func readYAML(source string) (map[string]any, error) {
	data, err := readTail(source)
	if err != nil {
		return nil, err
	}
	document := map[string]any{}
	if err := yaml.Unmarshal(data, &document); err != nil {
		return nil, err
	}
	return document, nil
}

func object(value any) map[string]any {
	result, _ := value.(map[string]any)
	return result
}

func hideValues(node any) {
	switch value := node.(type) {
	case map[string]any:
		for key, child := range value {
			if key == "value" {
				value[key] = hidden
				continue
			}
			hideValues(child)
		}
	case []any:
		for _, child := range value {
			hideValues(child)
		}
	}
}

func hideProviderValues(document map[string]any) {
	for _, context := range object(document["contexts"]) {
		for section, child := range object(context) {
			if section != "options" {
				hideValues(child)
			}
		}
	}
}

func (c *collector) addConfig() error {
	document, err := readYAML(filepath.Join(c.opts.DataDir, "config.yaml"))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		document = map[string]any{"unreadable": "the config file is not valid YAML"}
	}
	hideProviderValues(document)
	data, err := yaml.Marshal(document)
	if err != nil {
		return fmt.Errorf("encode config: %w", err)
	}
	c.add("config.yaml", c.cleaner.text(data))
	return nil
}

type optionRecord struct {
	Value string `json:"value"`
}

type providerRecord struct {
	Name    string                  `json:"name"`
	Options map[string]optionRecord `json:"options"`
}

type ideRecord struct {
	Name string `json:"name"`
}

type workspaceRecord struct {
	ID                string         `json:"id"`
	Provider          providerRecord `json:"provider"`
	IDE               ideRecord      `json:"ide"`
	Source            map[string]any `json:"source"`
	CreationTimestamp string         `json:"creationTimestamp"`
	LastUsed          string         `json:"lastUsed"`
}

type workspaceSummary struct {
	ID       string   `json:"id"`
	Provider string   `json:"provider"`
	IDE      string   `json:"ide"`
	Source   []string `json:"sourceKinds"`
	Created  string   `json:"created"`
	LastUsed string   `json:"lastUsed"`
}

func workspaceRecords(dataDir string) []workspaceRecord {
	files, err := filepath.Glob(
		filepath.Join(dataDir, "contexts", "*", "workspaces", "*", "workspace.json"),
	)
	if err != nil {
		return nil
	}
	records := make([]workspaceRecord, 0, len(files))
	for _, file := range files {
		data, err := readTail(file)
		if err != nil {
			continue
		}
		var record workspaceRecord
		if json.Unmarshal(data, &record) == nil {
			records = append(records, record)
		}
	}
	return records
}

func (c *collector) addWorkspaces() error {
	records := workspaceRecords(c.opts.DataDir)
	if len(records) == 0 {
		return nil
	}
	summaries := make([]workspaceSummary, 0, len(records))
	for _, record := range records {
		summary := workspaceSummary{
			ID:       record.ID,
			Provider: record.Provider.Name,
			IDE:      record.IDE.Name,
			Created:  record.CreationTimestamp,
			LastUsed: record.LastUsed,
		}
		for kind := range record.Source {
			summary.Source = append(summary.Source, kind)
		}
		summaries = append(summaries, summary)
	}
	data, err := json.MarshalIndent(summaries, "", "  ")
	if err != nil {
		return fmt.Errorf("encode workspaces: %w", err)
	}
	c.add("workspaces.json", c.cleaner.text(data))
	return nil
}

func storedOptions(dataDir string) []string {
	var entries []string
	add := func(name, value string) {
		if value != "" {
			entries = append(entries, name+"="+value)
		}
	}
	for _, record := range workspaceRecords(dataDir) {
		for name, option := range record.Provider.Options {
			add(name, option.Value)
		}
	}
	document, err := readYAML(filepath.Join(dataDir, "config.yaml"))
	if err != nil {
		return entries
	}
	for _, context := range object(document["contexts"]) {
		for _, provider := range object(object(context)["providers"]) {
			for name, option := range object(object(provider)["options"]) {
				value, _ := object(option)["value"].(string)
				add(name, value)
			}
		}
	}
	return entries
}
