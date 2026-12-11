package addattributes

import (
	"context"
	"fmt"

	"github.com/Azure/adx-mon/collector/logs/types"
	"github.com/Azure/adx-mon/collector/metadata"
)

type Config struct {
	ResourceValues map[string]string
	DynamicLabeler metadata.LogLabeler
}

type Transform struct {
	resourceValues  map[string]string
	dynamicLabeler  metadata.LogLabeler
	overrideLabeler metadata.OverrideLogLabeler
}

func NewTransform(config Config) *Transform {
	overrideLabeler, _ := config.DynamicLabeler.(metadata.OverrideLogLabeler)
	return &Transform{
		resourceValues:  config.ResourceValues,
		dynamicLabeler:  config.DynamicLabeler,
		overrideLabeler: overrideLabeler,
	}
}

func FromConfigMap(config map[string]any) (types.Transformer, error) {
	resourceValues, ok := config["ResourceValues"].(map[string]string)
	if !ok {
		return nil, fmt.Errorf("ResourceValues is required")
	}

	return &Transform{
		resourceValues: resourceValues,
		dynamicLabeler: nil, // not supported via this path
	}, nil
}

func (t *Transform) Open(ctx context.Context) error {
	return nil
}

func (t *Transform) Transform(ctx context.Context, batch *types.LogBatch) (*types.LogBatch, error) {
	for _, log := range batch.Logs {
		if t.dynamicLabeler != nil {
			t.dynamicLabeler.SetResourceValues(log)
		}

		for key, value := range t.resourceValues {
			log.SetResourceValue(key, value)
		}

		// Sources that override static values take precedence over the values set above.
		if t.overrideLabeler != nil {
			t.overrideLabeler.SetOverrideResourceValues(log)
		}
	}
	return batch, nil
}

func (t *Transform) Close() error {
	return nil
}

func (t *Transform) Name() string {
	return "AddAttributesTransform"
}
