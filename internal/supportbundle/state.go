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

type optionDefinition struct {
	Password bool `json:"password"`
}

type providerDefinition struct {
	Options map[string]optionDefinition `json:"options"`
}

type storedOption struct {
	name  string
	value string
}

type secrets struct {
	environment []string
	passwords   []string
}

func passwordOptions(document map[string]any, dataDir string) map[string]bool {
	names := map[string]bool{}
	addNames := func(definitions map[string]optionDefinition) {
		for name, definition := range definitions {
			if definition.Password {
				names[name] = true
			}
		}
	}
	files, err := filepath.Glob(
		filepath.Join(dataDir, "contexts", "*", "providers", "*", "provider.json"),
	)
	if err == nil {
		for _, file := range files {
			addNames(readDefinition(file).Options)
		}
	}
	for _, provider := range configProviders(document) {
		addNames(decodeDefinitions(provider["dynamicOptions"]))
	}
	return names
}

func readDefinition(file string) providerDefinition {
	var definition providerDefinition
	data, err := readTail(file)
	if err != nil || json.Unmarshal(data, &definition) != nil {
		return providerDefinition{}
	}
	return definition
}

func decodeDefinitions(value any) map[string]optionDefinition {
	data, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	definitions := map[string]optionDefinition{}
	if json.Unmarshal(data, &definitions) != nil {
		return nil
	}
	return definitions
}

func configProviders(document map[string]any) []map[string]any {
	var providers []map[string]any
	for _, context := range object(document["contexts"]) {
		for _, provider := range object(object(context)["providers"]) {
			providers = append(providers, object(provider))
		}
	}
	return providers
}

func storedOptions(document map[string]any, dataDir string) []storedOption {
	var options []storedOption
	for _, record := range workspaceRecords(dataDir) {
		for name, option := range record.Provider.Options {
			options = append(options, storedOption{name: name, value: option.Value})
		}
	}
	for _, provider := range configProviders(document) {
		for name, option := range object(provider["options"]) {
			value, _ := object(option)["value"].(string)
			options = append(options, storedOption{name: name, value: value})
		}
	}
	return options
}

func storedSecrets(dataDir string) secrets {
	document, err := readYAML(filepath.Join(dataDir, "config.yaml"))
	if err != nil {
		document = map[string]any{}
	}
	passwords := passwordOptions(document, dataDir)
	var result secrets
	for _, option := range storedOptions(document, dataDir) {
		if option.value == "" {
			continue
		}
		result.environment = append(result.environment, option.name+"="+option.value)
		if passwords[option.name] {
			result.passwords = append(result.passwords, option.value)
		}
	}
	return result
}
