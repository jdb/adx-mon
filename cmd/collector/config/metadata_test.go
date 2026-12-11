package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestMetadataWatchValidate(t *testing.T) {
	require.NoError(t, (*MetadataWatch)(nil).Validate())
	require.NoError(t, (&MetadataWatch{KubernetesNode: &MetadataWatchKubernetesNode{}}).Validate())
	require.NoError(t, (&MetadataWatch{File: &MetadataWatchFile{Path: "/etc/adx-mon/metadata/labels.json"}}).Validate())
	require.EqualError(t, (&MetadataWatch{File: &MetadataWatchFile{}}).Validate(), "metadata-watch.file.path must be set")
	require.EqualError(t, (&MetadataWatch{File: &MetadataWatchFile{Path: "/etc/adx-mon/metadata/labels.json", PollInterval: -1}}).Validate(),
		"metadata-watch.file.poll-interval must not be negative")
}

func TestAddMetadataLabelsValidate(t *testing.T) {
	newWatcherConfig := func() *Config {
		return &Config{
			MetadataWatch: &MetadataWatch{
				KubernetesNode: &MetadataWatchKubernetesNode{},
				File:           &MetadataWatchFile{Path: "/etc/adx-mon/metadata/labels.json"},
			},
		}
	}

	tests := []struct {
		name    string
		labels  *AddMetadataLabels
		cfg     *Config
		wantErr string
	}{
		{
			name:   "nil receiver",
			labels: nil,
			cfg:    &Config{},
		},
		{
			name:   "no kubernetes node configured",
			labels: &AddMetadataLabels{},
			cfg:    &Config{},
		},
		{
			name: "metadata watch required",
			labels: &AddMetadataLabels{
				KubernetesNode: &AddMetadataKubernetesNode{},
			},
			cfg:     &Config{},
			wantErr: "metadata-watch.kubernetes-node must be configured when add-metadata-labels.kubernetes-node is used",
		},
		{
			name: "invalid label key",
			labels: &AddMetadataLabels{
				KubernetesNode: &AddMetadataKubernetesNode{
					Labels: map[string]string{
						"": "dest",
					},
				},
			},
			cfg:     newWatcherConfig(),
			wantErr: "add-metadata-labels.kubernetes-node.labels key must be set",
		},
		{
			name: "invalid label value",
			labels: &AddMetadataLabels{
				KubernetesNode: &AddMetadataKubernetesNode{
					Labels: map[string]string{
						"source": "",
					},
				},
			},
			cfg:     newWatcherConfig(),
			wantErr: "add-metadata-labels.kubernetes-node.labels value must be set",
		},
		{
			name: "invalid annotation key",
			labels: &AddMetadataLabels{
				KubernetesNode: &AddMetadataKubernetesNode{
					Annotations: map[string]string{
						"": "dest",
					},
				},
			},
			cfg:     newWatcherConfig(),
			wantErr: "add-metadata-labels.kubernetes-node.annotations key must be set",
		},
		{
			name: "invalid annotation value",
			labels: &AddMetadataLabels{
				KubernetesNode: &AddMetadataKubernetesNode{
					Annotations: map[string]string{
						"source": "",
					},
				},
			},
			cfg:     newWatcherConfig(),
			wantErr: "add-metadata-labels.kubernetes-node.annotations value must be set",
		},
		{
			name: "file watch required",
			labels: &AddMetadataLabels{
				File: &AddMetadataFile{},
			},
			cfg:     &Config{MetadataWatch: &MetadataWatch{KubernetesNode: &MetadataWatchKubernetesNode{}}},
			wantErr: "metadata-watch.file must be configured when add-metadata-labels.file is used",
		},
		{
			name: "invalid file label key",
			labels: &AddMetadataLabels{
				File: &AddMetadataFile{Labels: map[string]string{"": "environment"}},
			},
			cfg:     newWatcherConfig(),
			wantErr: "add-metadata-labels.file.labels key must be set",
		},
		{
			name: "invalid file label value",
			labels: &AddMetadataLabels{
				File: &AddMetadataFile{Labels: map[string]string{"environment": ""}},
			},
			cfg:     newWatcherConfig(),
			wantErr: "add-metadata-labels.file.labels value must be set",
		},
		{
			name: "file label value not lower case",
			labels: &AddMetadataLabels{
				File: &AddMetadataFile{Labels: map[string]string{"environment": "Environment"}},
			},
			cfg:     newWatcherConfig(),
			wantErr: `add-metadata-labels.file.labels value "Environment" must be lower case`,
		},
		{
			name: "file label value __name__",
			labels: &AddMetadataLabels{
				File: &AddMetadataFile{Labels: map[string]string{"name": "__name__"}},
			},
			cfg:     newWatcherConfig(),
			wantErr: `add-metadata-labels.file.labels value "__name__" is reserved`,
		},
		{
			name: "file label value with the collector's prefix",
			labels: &AddMetadataLabels{
				File: &AddMetadataFile{Labels: map[string]string{"database": "adxmon_database"}},
			},
			cfg:     newWatcherConfig(),
			wantErr: `add-metadata-labels.file.labels value "adxmon_database" is reserved`,
		},
		{
			name: "file label value mapped from two keys of the file",
			labels: &AddMetadataLabels{
				File: &AddMetadataFile{Labels: map[string]string{"env": "environment", "environment": "environment"}},
			},
			cfg:     newWatcherConfig(),
			wantErr: `add-metadata-labels.file.labels value "environment" is mapped from both "env" and "environment"`,
		},
		{
			name: "file label value also mapped from a node label",
			labels: &AddMetadataLabels{
				KubernetesNode: &AddMetadataKubernetesNode{Labels: map[string]string{"topology.kubernetes.io/zone": "zone"}},
				File:           &AddMetadataFile{Labels: map[string]string{"zone": "zone"}},
			},
			cfg:     newWatcherConfig(),
			wantErr: `add-metadata-labels.file.labels value "zone" is also mapped from a kubernetes-node label or annotation`,
		},
		{
			name: "file label value also mapped from a global node annotation",
			labels: &AddMetadataLabels{
				File: &AddMetadataFile{Labels: map[string]string{"zone": "zone"}},
			},
			cfg: &Config{
				MetadataWatch: newWatcherConfig().MetadataWatch,
				AddMetadataLabels: &AddMetadataLabels{
					KubernetesNode: &AddMetadataKubernetesNode{Annotations: map[string]string{"example.com/zone": "zone"}},
				},
			},
			wantErr: `add-metadata-labels.file.labels value "zone" is also mapped from a kubernetes-node label or annotation`,
		},
		{
			name: "node label and annotation mapped to one destination",
			labels: &AddMetadataLabels{
				KubernetesNode: &AddMetadataKubernetesNode{
					Labels:      map[string]string{"topology.kubernetes.io/zone": "zone"},
					Annotations: map[string]string{"example.com/zone": "zone"},
				},
			},
			cfg: newWatcherConfig(),
		},
		{
			name: "node label value with a variable beside a file mapping",
			labels: &AddMetadataLabels{
				KubernetesNode: &AddMetadataKubernetesNode{Labels: map[string]string{"topology.kubernetes.io/zone": "$(HOSTNAME)"}},
				File:           &AddMetadataFile{Labels: map[string]string{"zone": "west"}},
			},
			cfg:     newWatcherConfig(),
			wantErr: `add-metadata-labels.kubernetes-node value "$(HOSTNAME)" must not contain $( when add-metadata-labels.file is used`,
		},
		{
			name: "global node label value with a variable beside a file mapping",
			labels: &AddMetadataLabels{
				File: &AddMetadataFile{Labels: map[string]string{"zone": "west"}},
			},
			cfg: &Config{
				MetadataWatch: newWatcherConfig().MetadataWatch,
				AddMetadataLabels: &AddMetadataLabels{
					KubernetesNode: &AddMetadataKubernetesNode{Labels: map[string]string{"topology.kubernetes.io/zone": "$(HOSTNAME)"}},
				},
			},
			wantErr: `add-metadata-labels.kubernetes-node value "$(HOSTNAME)" must not contain $( when add-metadata-labels.file is used`,
		},
		{
			name: "node annotation value with a variable beside a file mapping",
			labels: &AddMetadataLabels{
				KubernetesNode: &AddMetadataKubernetesNode{Annotations: map[string]string{"example.com/host-ip": "$(HOSTIP)"}},
				File:           &AddMetadataFile{Labels: map[string]string{"zone": "zone"}},
			},
			cfg:     newWatcherConfig(),
			wantErr: `add-metadata-labels.kubernetes-node value "$(HOSTIP)" must not contain $( when add-metadata-labels.file is used`,
		},
		{
			name: "file label value with a variable",
			labels: &AddMetadataLabels{
				File: &AddMetadataFile{Labels: map[string]string{"zone": "zone-$(hostname)"}},
			},
			cfg:     newWatcherConfig(),
			wantErr: `add-metadata-labels.file.labels value "zone-$(hostname)" must not contain $(`,
		},
		{
			name: "node label value with a variable and no file mapping",
			labels: &AddMetadataLabels{
				KubernetesNode: &AddMetadataKubernetesNode{Labels: map[string]string{"kubernetes.io/hostname": "$(HOSTNAME)"}},
			},
			cfg: newWatcherConfig(),
		},
		{
			name: "file success",
			labels: &AddMetadataLabels{
				File: &AddMetadataFile{
					Labels:         map[string]string{"environment": "environment"},
					OverrideStatic: true,
				},
			},
			cfg: newWatcherConfig(),
		},
		{
			name: "success",
			labels: &AddMetadataLabels{
				KubernetesNode: &AddMetadataKubernetesNode{
					Labels: map[string]string{
						"kubernetes.io/role": "node_role",
					},
					Annotations: map[string]string{
						"cluster-autoscaler.kubernetes.io/safe-to-evict": "safe_to_evict",
					},
				},
			},
			cfg: newWatcherConfig(),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.labels.Validate(tc.cfg)
			if tc.wantErr != "" {
				require.EqualError(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}

func TestMergeAddMetadataLabels(t *testing.T) {
	t.Run("nil configs returns empty config", func(t *testing.T) {
		cfg := MergeAddMetadataLabels()
		require.NotNil(t, cfg)
		require.Empty(t, cfg.KubernetesNodeLabels)
		require.Empty(t, cfg.KubernetesNodeAnnotations)

		cfg = MergeAddMetadataLabels(nil, nil)
		require.NotNil(t, cfg)
		require.Empty(t, cfg.KubernetesNodeLabels)
		require.Empty(t, cfg.KubernetesNodeAnnotations)
	})

	t.Run("merges maps and preserves precedence", func(t *testing.T) {
		labelsFirst := map[string]string{
			"first":  "label_a",
			"shared": "label_b",
		}
		annotationsFirst := map[string]string{
			"first-ann": "ann_a",
		}
		labelsSecond := map[string]string{
			"shared": "label_c",
			"second": "label_d",
		}
		annotationsSecond := map[string]string{
			"second-ann": "ann_b",
		}

		cfg := MergeAddMetadataLabels(
			&AddMetadataLabels{
				KubernetesNode: &AddMetadataKubernetesNode{
					Labels:      labelsFirst,
					Annotations: annotationsFirst,
				},
			},
			&AddMetadataLabels{
				KubernetesNode: &AddMetadataKubernetesNode{
					Labels:      labelsSecond,
					Annotations: annotationsSecond,
				},
			},
		)

		require.NotNil(t, cfg)
		require.Equal(t, map[string]string{
			"first":  "label_a",
			"shared": "label_c",
			"second": "label_d",
		}, cfg.KubernetesNodeLabels)
		require.Equal(t, map[string]string{
			"first-ann":  "ann_a",
			"second-ann": "ann_b",
		}, cfg.KubernetesNodeAnnotations)

		// Mutating the original maps must not affect the merged output.
		labelsFirst["first"] = "mutated"
		annotationsSecond["second-ann"] = "mutated"
		require.Equal(t, "label_a", cfg.KubernetesNodeLabels["first"])
		require.Equal(t, "ann_b", cfg.KubernetesNodeAnnotations["second-ann"])
	})

	t.Run("skips nil kubernetes node configs", func(t *testing.T) {
		cfg := MergeAddMetadataLabels(&AddMetadataLabels{})
		require.NotNil(t, cfg)
		require.Empty(t, cfg.KubernetesNodeLabels)
		require.Empty(t, cfg.KubernetesNodeAnnotations)
	})

	t.Run("merges file labels with the override-static of the block that maps them", func(t *testing.T) {
		cfg := MergeAddMetadataLabels(
			&AddMetadataLabels{File: &AddMetadataFile{
				Labels:         map[string]string{"environment": "environment", "team": "team"},
				OverrideStatic: true,
			}},
			&AddMetadataLabels{File: &AddMetadataFile{
				Labels: map[string]string{"team": "owner"},
			}},
		)

		require.Equal(t, map[string]string{"environment": "environment", "team": "owner"}, cfg.FileLabels)
		require.Equal(t, map[string]bool{"environment": true, "team": false}, cfg.FileOverrideStatic)
	})
}
