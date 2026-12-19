package ai

// pi: packages/ai/src/model-catalog.ts

import (
	"slices"
	"testing"
)

// The catalog is a copy: changing a model or the id list does not change the next call or the generated data.
func TestProviderCatalogExportsReturnCopies(t *testing.T) {
	chat := OpenAIModels()
	if chat.Len() == 0 {
		t.Fatal("openai has no chat models")
	}
	id := chat.IDs()[0]
	model, _ := chat.Get(id)
	model.ProviderMeta.Headers = map[string]string{"x": "y"}
	model.DisplayName = "changed"
	ids := chat.IDs()
	ids[0] = "changed"
	again, _ := OpenAIModels().Get(id)
	if again.DisplayName == "changed" || OpenAIModels().IDs()[0] != id {
		t.Fatal("the catalog shares state with an earlier call")
	}
	var image ImageModelCatalog
	var imageFn func() ImageModelCatalog
	for _, tc := range providerCatalogCases() {
		if image = tc.image(); image.Len() > 0 {
			imageFn = tc.image
			break
		}
	}
	if imageFn == nil {
		t.Fatal("no provider has image models")
	}
	first, _ := image.Get(image.IDs()[0])
	first.Output = append(first.Output, "changed")
	first.Name = "changed"
	if second, _ := imageFn().Get(image.IDs()[0]); second.Name == "changed" || slices.Contains(second.Output, "changed") {
		t.Fatal("the image catalog shares state with an earlier call")
	}
}

// Object.values of a record with a repeated key keeps the first position and the last value.
func TestOrderedCatalogRepeatedKeyKeepsFirstPosition(t *testing.T) {
	catalog := newOrderedCatalog[int](0)
	catalog.add("a", 1)
	catalog.add("b", 2)
	catalog.add("a", 3)
	if got := catalog.IDs(); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatalf("ids %v", got)
	}
	if got := catalog.Values(); !slices.Equal(got, []int{3, 2}) {
		t.Fatalf("values %v", got)
	}
}
