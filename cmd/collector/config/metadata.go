package config

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Azure/adx-mon/collector/metadata"
)

// MetadataWatch defines a set of watchers for dynamic metadata to add to logs and metrics.
type MetadataWatch struct {
	KubernetesNode *MetadataWatchKubernetesNode `toml:"kubernetes-node,omitempty" comment:"Defines a watcher for Kubernetes node metadata (labels, annotations), consumed by add-metadata-labels"`
	File           *MetadataWatchFile           `toml:"file,omitempty" comment:"Defines a watcher for a file of labels that may change while the collector runs, consumed by add-metadata-labels"`
}

// MetadataWatchKubernetesNode defines a metadata watcher for Kubernetes nodes.
type MetadataWatchKubernetesNode struct {
}

// MetadataWatchFile defines a metadata watcher for a file of labels.
type MetadataWatchFile struct {
	Path         string `toml:"path" comment:"Path of a file holding one JSON object whose values are all strings, such as {\"environment\": \"maintenance\"}. The file is read by its path at every poll, so a file in a mounted ConfigMap directory is followed."`
	PollInterval int    `toml:"poll-interval,omitempty" comment:"How often to read the file, in seconds. Defaults to 15."`
}

func (m *MetadataWatch) Validate() error {
	if m == nil || m.File == nil {
		return nil
	}

	if m.File.Path == "" {
		return errors.New("metadata-watch.file.path must be set")
	}
	if m.File.PollInterval < 0 {
		return errors.New("metadata-watch.file.poll-interval must not be negative")
	}
	return nil
}

// AddMetadataLabels defines the set of metadata to add to metrics and logs.
type AddMetadataLabels struct {
	KubernetesNode *AddMetadataKubernetesNode `toml:"kubernetes-node,omitempty" comment:"Configures the node labels and annotations to add as labels"`
	File           *AddMetadataFile           `toml:"file,omitempty" comment:"Configures the keys of the watched file to add as labels"`
}

// AddMetadataKubernetesNode defines a set of Kubernetes node metadata to add to metrics and logs.
type AddMetadataKubernetesNode struct {
	Labels      map[string]string `toml:"labels,omitempty" comment:"Mapping of node label keys to destination label key names"`
	Annotations map[string]string `toml:"annotations,omitempty" comment:"Mapping of node annotation keys to destination label key names"`
}

// AddMetadataFile defines the keys of a watched file to add to metrics and logs.
type AddMetadataFile struct {
	Labels         map[string]string `toml:"labels,omitempty" comment:"Mapping of keys in the file to destination label key names. Destination names must be lower case, since lift-resources only finds lower case keys in logs. A destination must not be __name__ or start with adxmon_, and must not also be mapped from another key of the file or from a node label or annotation. Where keys of the file are mapped, no destination, node ones included, may contain $(."`
	OverrideStatic bool              `toml:"override-static,omitempty" comment:"When true, a non-empty value from the file takes precedence over a static add-labels or add-attributes entry of the same name that the source already adds to its metrics or logs. Otherwise that static entry takes precedence."`
}

func (a *AddMetadataLabels) Validate(config *Config) error {
	if a == nil {
		return nil
	}

	var useKubernetesNode bool
	node := a.KubernetesNode
	if node != nil {
		useKubernetesNode = true
	}

	if useKubernetesNode {
		if config == nil || config.MetadataWatch == nil || config.MetadataWatch.KubernetesNode == nil {
			return errors.New("metadata-watch.kubernetes-node must be configured when add-metadata-labels.kubernetes-node is used")
		}

		for key, value := range node.Labels {
			if key == "" {
				return errors.New("add-metadata-labels.kubernetes-node.labels key must be set")
			}
			if value == "" {
				return errors.New("add-metadata-labels.kubernetes-node.labels value must be set")
			}
		}

		for key, value := range node.Annotations {
			if key == "" {
				return errors.New("add-metadata-labels.kubernetes-node.annotations key must be set")
			}
			if value == "" {
				return errors.New("add-metadata-labels.kubernetes-node.annotations value must be set")
			}
		}
	}

	if file := a.File; file != nil {
		if config == nil || config.MetadataWatch == nil || config.MetadataWatch.File == nil {
			return errors.New("metadata-watch.file must be configured when add-metadata-labels.file is used")
		}

		for key, value := range file.Labels {
			if key == "" {
				return errors.New("add-metadata-labels.file.labels key must be set")
			}
			if value == "" {
				return errors.New("add-metadata-labels.file.labels value must be set")
			}
			if value != strings.ToLower(value) {
				return fmt.Errorf("add-metadata-labels.file.labels value %q must be lower case", value)
			}
			// A series keeps its own __name__, the store routes metrics by adxmon_database, and the collector treats
			// labels starting with adxmon_ as its own, so the file must not set them.
			if value == "__name__" || strings.HasPrefix(value, "adxmon_") {
				return fmt.Errorf("add-metadata-labels.file.labels value %q is reserved", value)
			}
		}
	}

	var global *AddMetadataLabels
	if config != nil {
		global = config.AddMetadataLabels
	}
	return checkFileDestinations(MergeAddMetadataLabels(global, a))
}

// checkFileDestinations refuses, in a mapping merged as the collector merges the global mapping and a source's own, a
// destination of the file that is also mapped from another key of the file or from a node label or annotation.  Since
// the collector replaces $(HOSTNAME) and $(HOSTIP) in the config only after this check, it also refuses any destination
// that contains $( where a key of the file is mapped.  Node labels and annotations may still share a destination, and
// a mapping of no key of the file is not checked here.
func checkFileDestinations(merged *metadata.DynamicLabelerConfig) error {
	if len(merged.FileLabels) == 0 {
		return nil
	}

	nodeDestinations := make(map[string]bool)
	for _, node := range []map[string]string{merged.KubernetesNodeLabels, merged.KubernetesNodeAnnotations} {
		for _, key := range slices.Sorted(maps.Keys(node)) {
			if strings.Contains(node[key], "$(") {
				return fmt.Errorf("add-metadata-labels.kubernetes-node value %q must not contain $( when add-metadata-labels.file is used", node[key])
			}
			nodeDestinations[node[key]] = true
		}
	}

	fileKeys := make(map[string]string)
	for _, key := range slices.Sorted(maps.Keys(merged.FileLabels)) {
		dest := merged.FileLabels[key]
		if strings.Contains(dest, "$(") {
			return fmt.Errorf("add-metadata-labels.file.labels value %q must not contain $(", dest)
		}
		if nodeDestinations[dest] {
			return fmt.Errorf("add-metadata-labels.file.labels value %q is also mapped from a kubernetes-node label or annotation", dest)
		}
		if other, ok := fileKeys[dest]; ok {
			return fmt.Errorf("add-metadata-labels.file.labels value %q is mapped from both %q and %q", dest, other, key)
		}
		fileKeys[dest] = key
	}
	return nil
}

// MergeAddMetadataLabels collapses one or more AddMetadataLabels configs into a single DynamicLabelerConfig.
// Later configurations in the slice take precedence when keys overlap.
func MergeAddMetadataLabels(configs ...*AddMetadataLabels) *metadata.DynamicLabelerConfig {
	merged := &metadata.DynamicLabelerConfig{
		KubernetesNodeLabels:      make(map[string]string),
		KubernetesNodeAnnotations: make(map[string]string),
		FileLabels:                make(map[string]string),
		FileOverrideStatic:        make(map[string]bool),
	}

	for _, cfg := range configs {
		if cfg == nil {
			continue
		}

		if node := cfg.KubernetesNode; node != nil {
			maps.Copy(merged.KubernetesNodeLabels, node.Labels)
			maps.Copy(merged.KubernetesNodeAnnotations, node.Annotations)
		}

		if file := cfg.File; file != nil {
			for key, value := range file.Labels {
				merged.FileLabels[key] = value
				merged.FileOverrideStatic[key] = file.OverrideStatic
			}
		}
	}

	return merged
}
