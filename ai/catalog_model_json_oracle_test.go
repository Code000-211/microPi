package ai

import (
	"slices"
	"sync"
	"testing"
)

// A model with no catalog record (a models.json or extension model) has no catalog JSON; its encoder keeps its own order.
func TestCatalogModelJSONIsAbsentWithoutARecord(t *testing.T) {
	if _, ok, err := CatalogModelJSON(&Model{ID: "custom", Type: ModelTypeChat}); ok || err != nil {
		t.Fatalf("CatalogModelJSON(custom) ok=%t err=%v, want no catalog JSON", ok, err)
	}
}

// Encodings share one decoded shape per catalog record. Concurrent encodings of the same models, whether they decode a
// record first or reuse its shape, give the bytes a serial encoding gives.
func TestCatalogModelJSONIsSafeForConcurrentEncodings(t *testing.T) {
	models := make([]*Model, 0, 64)
	for i := range min(64, len(GeneratedModels)) {
		models = append(models, GeneratedModels[i].ToModel())
	}
	results := make([][]string, 8)
	var wg sync.WaitGroup
	for worker := range results {
		wg.Go(func() {
			for _, model := range models {
				data, ok, err := CatalogModelJSON(model)
				if err != nil || !ok {
					t.Errorf("%s: ok %t, error %v", model.ID, ok, err)
					return
				}
				results[worker] = append(results[worker], string(data))
			}
		})
	}
	wg.Wait()
	for worker := range results {
		if !slices.Equal(results[worker], results[0]) {
			t.Fatalf("worker %d encoded differently from worker 0", worker)
		}
	}
	for i, model := range models {
		if want := ResolveCatalogRecord(models[i].catalogRecord); results[0][i] != want {
			t.Errorf("%s: got %s, want its record %s", model.ID, results[0][i], want)
		}
	}
}
