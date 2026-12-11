package metadata

import (
	"maps"

	"github.com/Azure/adx-mon/collector/logs/types"
	"github.com/Azure/adx-mon/pkg/prompb"
)

// MetricLabeler is a labeler that adds dynamic labels from a collection of metadata sources.
// Intended for usage with the metrics path of the collector.
type MetricLabeler interface {
	// AppendLabelNamesBytes appends the dynamic label names this labeler sets to the provided slice of labels.
	AppendLabelNamesBytes(names [][]byte) [][]byte
	// WalkLabels calls the provided function for each dynamic label this labeler would add.
	// If the label source does not have a value for the label, the value will be an empty slice.
	WalkLabels(callback func(key, value []byte))
	// AppendPromLabels appends the dynamic labels this labeler sets to the provided TimeSeries.
	AppendPromLabels(ts *prompb.TimeSeries)
}

// OverrideMetricLabeler is a MetricLabeler with labels that take precedence over static labels of the same name.
// Implementing it is optional.
type OverrideMetricLabeler interface {
	MetricLabeler
	// OverrideLabelValue returns the value of the dynamic label named name when it takes precedence over a static
	// label of the same name, which is when its source overrides static labels and the value is not empty.
	OverrideLabelValue(name []byte) (string, bool)
}

type LogLabeler interface {
	SetResourceValues(*types.Log)
}

// OverrideLogLabeler is a LogLabeler with values that take precedence over static values of the same name.
// Implementing it is optional.
type OverrideLogLabeler interface {
	LogLabeler
	// SetOverrideResourceValues sets the non-empty values of the sources that override static values.
	SetOverrideResourceValues(*types.Log)
}

// DynamicLabeler is a labeler that adds dynamic labels from a collection of metadata sources.
type DynamicLabeler struct {
	// kubernetes node related metadata
	kubeNode *KubeNode
	// maps kubernetes node label keys to destination label key names
	kubeNodeLabels map[string]string
	// maps kubernetes node annotation keys to destination label key names
	kubeNodeAnnotations map[string]string

	// watched file of labels
	file *FileMetadata
	// maps file keys to destination label key names
	fileLabels map[string]string
	// maps the destination label key names that override static labels to their file keys
	fileOverrides map[string]string
}

// DynamicLabelerConfig contains the label mapping configuration used to build a DynamicLabeler.
type DynamicLabelerConfig struct {
	KubernetesNodeLabels      map[string]string
	KubernetesNodeAnnotations map[string]string
	// FileLabels maps keys of the watched file to destination label key names.
	FileLabels map[string]string
	// FileOverrideStatic holds the keys of FileLabels whose non-empty values take precedence over static labels.
	FileOverrideStatic map[string]bool
}

// FromConfig creates a DynamicLabeler from the provided configuration and metadata sources.
// The provided configuration may be nil.
func FromConfig(kubeNode *KubeNode, file *FileMetadata, cfg *DynamicLabelerConfig) *DynamicLabeler {
	var kubeNodeLabels map[string]string
	var kubeNodeAnnotations map[string]string
	var fileLabels map[string]string
	fileOverrides := make(map[string]string)

	if cfg != nil {
		if len(cfg.KubernetesNodeLabels) > 0 {
			kubeNodeLabels = maps.Clone(cfg.KubernetesNodeLabels)
		}
		if len(cfg.KubernetesNodeAnnotations) > 0 {
			kubeNodeAnnotations = maps.Clone(cfg.KubernetesNodeAnnotations)
		}
		if len(cfg.FileLabels) > 0 {
			fileLabels = maps.Clone(cfg.FileLabels)
		}
		for srcKey, destKey := range cfg.FileLabels {
			if cfg.FileOverrideStatic[srcKey] {
				fileOverrides[destKey] = srcKey
			}
		}
	}

	return &DynamicLabeler{
		kubeNode:            kubeNode,
		kubeNodeLabels:      kubeNodeLabels,
		kubeNodeAnnotations: kubeNodeAnnotations,
		file:                file,
		fileLabels:          fileLabels,
		fileOverrides:       fileOverrides,
	}
}

// AppendLabelNamesBytes appends the dynamic label names this labeler sets to the provided slice of labels.
func (d *DynamicLabeler) AppendLabelNamesBytes(names [][]byte) [][]byte {
	if d.kubeNode != nil {
		for _, destKey := range d.kubeNodeLabels {
			names = append(names, []byte(destKey))
		}
		for _, destKey := range d.kubeNodeAnnotations {
			names = append(names, []byte(destKey))
		}
	}

	if d.file != nil {
		for _, destKey := range d.fileLabels {
			names = append(names, []byte(destKey))
		}
	}

	return names
}

// WalkLabels calls the provided function for each dynamic label this labeler would add.
// If the label source does not have a value for the label, the value will be an empty string.
func (d *DynamicLabeler) WalkLabels(callback func(key, value []byte)) {
	if d.kubeNode != nil {
		for srcKey, destKey := range d.kubeNodeLabels {
			val, _ := d.kubeNode.Label(srcKey)
			callback([]byte(destKey), []byte(val))
		}

		for srcKey, destKey := range d.kubeNodeAnnotations {
			val, _ := d.kubeNode.Annotation(srcKey)
			callback([]byte(destKey), []byte(val))
		}
	}

	if d.file != nil {
		values := d.file.values()
		for srcKey, destKey := range d.fileLabels {
			callback([]byte(destKey), []byte(values[srcKey]))
		}
	}
}

func (d *DynamicLabeler) AppendPromLabels(ts *prompb.TimeSeries) {
	if d.kubeNode != nil {
		for srcKey, destKey := range d.kubeNodeLabels {
			val, _ := d.kubeNode.Label(srcKey)
			ts.AppendLabel([]byte(destKey), []byte(val))
		}

		for srcKey, destKey := range d.kubeNodeAnnotations {
			val, _ := d.kubeNode.Annotation(srcKey)
			ts.AppendLabel([]byte(destKey), []byte(val))
		}
	}

	if d.file != nil {
		values := d.file.values()
		for srcKey, destKey := range d.fileLabels {
			ts.AppendLabelString(destKey, values[srcKey])
		}
	}
}

func (d *DynamicLabeler) SetResourceValues(log *types.Log) {
	if d.kubeNode != nil {
		for srcKey, destKey := range d.kubeNodeLabels {
			val, _ := d.kubeNode.Label(srcKey)
			log.SetResourceValue(destKey, val)
		}

		for srcKey, destKey := range d.kubeNodeAnnotations {
			val, _ := d.kubeNode.Annotation(srcKey)
			log.SetResourceValue(destKey, val)
		}
	}

	if d.file != nil {
		values := d.file.values()
		for srcKey, destKey := range d.fileLabels {
			log.SetResourceValue(destKey, values[srcKey])
		}
	}
}

// OverrideLabelValue returns the value of the dynamic label named name when it takes precedence over a static label
// of the same name.
func (d *DynamicLabeler) OverrideLabelValue(name []byte) (string, bool) {
	srcKey, ok := d.fileOverrides[string(name)]
	if !ok || d.file == nil {
		return "", false
	}
	val := d.file.values()[srcKey]
	return val, val != ""
}

// SetOverrideResourceValues sets the non-empty values of the sources that override static values.
func (d *DynamicLabeler) SetOverrideResourceValues(log *types.Log) {
	if d.file == nil {
		return
	}
	values := d.file.values()
	for destKey, srcKey := range d.fileOverrides {
		if val := values[srcKey]; val != "" {
			log.SetResourceValue(destKey, val)
		}
	}
}
