package feature

import (
	"fmt"

	"github.com/devsy-org/devsy/internal/devcontainer/graph"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
)

func getOrderedFeatureSetsWithPriority(
	features []*config.FeatureSet,
	priority map[string]int,
) ([]*config.FeatureSet, error) {
	dependencyGraph, err := buildFeatureDependencyGraph(features)
	if err != nil {
		return nil, err
	}
	return dependencyGraph.SortWithPriority(priority)
}

func getOrderedFeatureSets(features []*config.FeatureSet) ([]*config.FeatureSet, error) {
	dependencyGraph, err := buildFeatureDependencyGraph(features)
	if err != nil {
		return nil, err
	}

	return dependencyGraph.Sort()
}

func buildFeatureDependencyGraph(
	features []*config.FeatureSet,
) (*graph.Graph[*config.FeatureSet], error) {
	g := graph.NewGraph[*config.FeatureSet]()
	featureLookup := buildFeatureLookupMap(features)
	if err := g.AddNodes(featureLookup); err != nil {
		return nil, fmt.Errorf("failed to add features: %w", err)
	}

	for _, feature := range features {
		if err := addHardDependencies(g, feature, featureLookup); err != nil {
			return nil, err
		}

		if err := addSoftDependencies(g, feature, featureLookup); err != nil {
			return nil, err
		}
	}

	return g, nil
}

func findKeyInLookupByConfigID(
	configID string,
	featureLookup map[string]*config.FeatureSet,
) string {
	if _, exists := featureLookup[configID]; exists {
		return configID
	}
	for key, fs := range featureLookup {
		if fs.ConfigID == configID {
			return key
		}
	}
	return ""
}

func addHardDependencies(
	g *graph.Graph[*config.FeatureSet],
	feature *config.FeatureSet,
	featureLookup map[string]*config.FeatureSet,
) error {
	featureKey := featureDeduplicationKey(feature.ConfigID, feature.Version)
	for id := range feature.Config.DependsOn {
		normalizedID := normalizeFeatureID(id)
		depKey := findKeyInLookupByConfigID(normalizedID, featureLookup)
		if depKey != "" {
			if err := g.AddEdge(depKey, featureKey); err != nil {
				return err
			}
			g.MarkEdgeHard(depKey, featureKey)
		}
	}
	return nil
}

func addSoftDependencies(
	g *graph.Graph[*config.FeatureSet],
	feature *config.FeatureSet,
	featureLookup map[string]*config.FeatureSet,
) error {
	featureKey := featureDeduplicationKey(feature.ConfigID, feature.Version)
	for _, id := range feature.Config.InstallsAfter {
		normalizedID := normalizeFeatureID(id)
		depKey := findKeyInLookupByConfigID(normalizedID, featureLookup)
		if depKey == "" {
			continue
		}

		if depKey == featureKey {
			continue
		}

		if hasHardDependency(feature, id, normalizedID) {
			continue
		}

		if g.IsReachableViaHardEdges(featureKey, depKey) {
			continue
		}

		if g.IsReachable(featureKey, depKey) {
			return fmt.Errorf(
				"circular dependency detected: feature %q has installsAfter dependency on %q which creates a cycle",
				feature.ConfigID,
				normalizedID,
			)
		}

		if err := g.AddEdge(depKey, featureKey); err != nil {
			return err
		}
	}
	return nil
}

func buildFeatureLookupMap(features []*config.FeatureSet) map[string]*config.FeatureSet {
	lookup := make(map[string]*config.FeatureSet, len(features))
	for _, feature := range features {
		key := featureDeduplicationKey(feature.ConfigID, feature.Version)
		lookup[key] = feature
	}
	return lookup
}

func hasHardDependency(feature *config.FeatureSet, originalID, normalizedID string) bool {
	if _, ok := feature.Config.DependsOn[originalID]; ok {
		return true
	}
	if _, ok := feature.Config.DependsOn[normalizedID]; ok {
		return true
	}
	for id := range feature.Config.DependsOn {
		if normalizeFeatureID(id) == normalizedID {
			return true
		}
	}
	return false
}
