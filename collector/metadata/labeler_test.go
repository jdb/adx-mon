package metadata

import (
	"testing"

	"github.com/Azure/adx-mon/collector/logs/types"
	"github.com/Azure/adx-mon/pkg/prompb"
	"github.com/stretchr/testify/require"
)

func TestFromConfigClonesMaps(t *testing.T) {
	labels := map[string]string{
		"src": "dest",
	}
	annotations := map[string]string{
		"ann": "dest_ann",
	}

	labeler := FromConfig(&KubeNode{}, nil, &DynamicLabelerConfig{
		KubernetesNodeLabels:      labels,
		KubernetesNodeAnnotations: annotations,
	})

	require.NotNil(t, labeler)
	require.Equal(t, "dest", labeler.kubeNodeLabels["src"])
	require.Equal(t, "dest_ann", labeler.kubeNodeAnnotations["ann"])

	labels["src"] = "mutated"
	annotations["ann"] = "mutated"

	require.Equal(t, "dest", labeler.kubeNodeLabels["src"])
	require.Equal(t, "dest_ann", labeler.kubeNodeAnnotations["ann"])
}

func TestDynamicLabelerWalkAndAppend(t *testing.T) {
	kubeNode := &KubeNode{
		labels: map[string]string{
			"src1": "value1",
		},
		annotations: map[string]string{
			"ann1": "value2",
		},
	}

	cfg := &DynamicLabelerConfig{
		KubernetesNodeLabels: map[string]string{
			"src1":    "dest1",
			"missing": "dest_missing",
		},
		KubernetesNodeAnnotations: map[string]string{
			"ann1":        "dest_ann1",
			"missing-ann": "dest_ann_missing",
		},
	}

	labeler := FromConfig(kubeNode, nil, cfg)

	got := make(map[string]string)
	labeler.WalkLabels(func(key, value []byte) {
		got[string(key)] = string(value)
	})

	require.Equal(t, map[string]string{
		"dest1":            "value1",
		"dest_missing":     "",
		"dest_ann1":        "value2",
		"dest_ann_missing": "",
	}, got)

	var names []string
	for _, name := range labeler.AppendLabelNamesBytes(nil) {
		names = append(names, string(name))
	}

	require.ElementsMatch(t, []string{"dest1", "dest_missing", "dest_ann1", "dest_ann_missing"}, names)
}

func TestDynamicLabelerSetResourceValues(t *testing.T) {
	kubeNode := &KubeNode{
		labels: map[string]string{
			"src1": "value1",
		},
		annotations: map[string]string{
			"ann1": "value2",
		},
	}

	cfg := &DynamicLabelerConfig{
		KubernetesNodeLabels: map[string]string{
			"src1":    "dest1",
			"missing": "dest_missing",
		},
		KubernetesNodeAnnotations: map[string]string{
			"ann1":        "dest_ann1",
			"missing-ann": "dest_ann_missing",
		},
	}

	labeler := FromConfig(kubeNode, nil, cfg)

	log := types.NewLog()
	labeler.SetResourceValues(log)

	require.Equal(t, 4, log.ResourceLen())

	val, ok := log.GetResourceValue("dest1")
	require.True(t, ok)
	require.Equal(t, "value1", val)

	val, ok = log.GetResourceValue("dest_missing")
	require.True(t, ok)
	require.Equal(t, "", val)

	val, ok = log.GetResourceValue("dest_ann1")
	require.True(t, ok)
	require.Equal(t, "value2", val)

	val, ok = log.GetResourceValue("dest_ann_missing")
	require.True(t, ok)
	require.Equal(t, "", val)
}

func TestDynamicLabelerSetResourceValuesNoNode(t *testing.T) {
	labeler := FromConfig(nil, nil, &DynamicLabelerConfig{
		KubernetesNodeLabels: map[string]string{
			"src": "dest",
		},
		FileLabels:         map[string]string{"environment": "environment"},
		FileOverrideStatic: map[string]bool{"environment": true},
	})

	log := types.NewLog()
	labeler.SetResourceValues(log)
	labeler.SetOverrideResourceValues(log)

	require.Equal(t, 0, log.ResourceLen())
	_, ok := labeler.OverrideLabelValue([]byte("environment"))
	require.False(t, ok)
}

func TestDynamicLabelerFileLabels(t *testing.T) {
	file := &FileMetadata{}
	file.labels.Store(&map[string]string{"environment": "maintenance", "unmapped": "value"})
	labeler := FromConfig(nil, file, &DynamicLabelerConfig{
		FileLabels: map[string]string{
			"environment": "environment",
			"missing":     "team",
		},
	})

	got := make(map[string]string)
	labeler.WalkLabels(func(key, value []byte) {
		got[string(key)] = string(value)
	})
	require.Equal(t, map[string]string{"environment": "maintenance", "team": ""}, got)

	var names []string
	for _, name := range labeler.AppendLabelNamesBytes(nil) {
		names = append(names, string(name))
	}
	require.ElementsMatch(t, []string{"environment", "team"}, names)

	ts := &prompb.TimeSeries{}
	labeler.AppendPromLabels(ts)
	appended := make(map[string]string)
	for _, l := range ts.Labels {
		appended[string(l.Name)] = string(l.Value)
	}
	require.Equal(t, got, appended)

	log := types.NewLog()
	labeler.SetResourceValues(log)
	require.Equal(t, 2, log.ResourceLen())
	val, ok := log.GetResourceValue("environment")
	require.True(t, ok)
	require.Equal(t, "maintenance", val)
}

func TestDynamicLabelerFileOverrides(t *testing.T) {
	file := &FileMetadata{}
	labeler := FromConfig(nil, file, &DynamicLabelerConfig{
		FileLabels:         map[string]string{"environment": "environment", "team": "team"},
		FileOverrideStatic: map[string]bool{"environment": true},
	})

	file.labels.Store(&map[string]string{"environment": "maintenance", "team": "storage"})
	value, ok := labeler.OverrideLabelValue([]byte("environment"))
	require.True(t, ok)
	require.Equal(t, "maintenance", value)
	_, ok = labeler.OverrideLabelValue([]byte("team"))
	require.False(t, ok, "team does not override static labels")

	log := types.NewLog()
	labeler.SetOverrideResourceValues(log)
	require.Equal(t, 1, log.ResourceLen())
	val, _ := log.GetResourceValue("environment")
	require.Equal(t, "maintenance", val)

	// An empty value does not override static labels.
	file.labels.Store(&map[string]string{"environment": "", "team": "storage"})
	_, ok = labeler.OverrideLabelValue([]byte("environment"))
	require.False(t, ok)

	log = types.NewLog()
	labeler.SetOverrideResourceValues(log)
	require.Equal(t, 0, log.ResourceLen())
}
