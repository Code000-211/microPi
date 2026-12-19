package ai

import (
	"reflect"
	"testing"
)

// radius.ts:22 radiusProvider(options = {}): calling it with no options is calling it with the empty options object. A second options value is not Pi's shape, so the first one is the one used.
func TestNewRadiusProviderWithoutOptionsIsTheEmptyOptions(t *testing.T) {
	bare := NewRadiusProvider()
	empty := NewRadiusProvider(RadiusProviderOptions{})
	if bare.ID != RadiusProviderID || bare.Name != "Radius" || bare.ID != empty.ID || bare.Name != empty.Name {
		t.Fatalf("bare id=%q name=%q, empty id=%q name=%q", bare.ID, bare.Name, empty.ID, empty.Name)
	}
	bareModels, emptyModels := radiusProviderModels(t, bare), radiusProviderModels(t, empty)
	if len(bareModels) == 0 || !reflect.DeepEqual(radiusModelIDs(bareModels), radiusModelIDs(emptyModels)) {
		t.Fatalf("the default gateway ships the published baseline: %v vs %v", radiusModelIDs(bareModels), radiusModelIDs(emptyModels))
	}
	custom := NewRadiusProvider(RadiusProviderOptions{ID: "gw", Name: "Gateway"})
	if custom.ID != "gw" || custom.Name != "Gateway" {
		t.Fatalf("options still apply: id=%q name=%q", custom.ID, custom.Name)
	}
}

func radiusProviderModels(t *testing.T, provider *ModelsProvider) []*Model {
	t.Helper()
	models, err := provider.GetModels()
	if err != nil {
		t.Fatal(err)
	}
	return models
}

func radiusModelIDs(models []*Model) []string {
	ids := make([]string, len(models))
	for i, model := range models {
		ids[i] = model.ID
	}
	return ids
}
