package codingagent

import (
	"reflect"
	"testing"

	"github.com/MichaelKinsy/PiG/tui"
)

// Once the selector is cancelled the owner loop ends delivery; a key that still reaches the component changes nothing: the
// enabled list, the dirty state and the result keep their values.
func TestScopedModelsIgnoreKeysAfterTheyCancel(t *testing.T) {
	items := []tui.ModelItem{{FullID: "openai/gpt-5", Name: "GPT 5", Provider: "openai"}, {FullID: "local/qwen", Name: "Qwen", Provider: "local"}}
	list := tui.NewScopedModelsList(tui.ScopedModelsConfig{AllModels: items, EnabledModelIDs: []string{"openai/gpt-5"}})
	list.HandleInput("\x1b")
	if !list.Done() || !list.Result().Cancelled {
		t.Fatal("escape did not cancel")
	}
	for _, key := range []string{"\r", "\x13", "\x01", "\x1b[B", "x"} {
		list.HandleInput(key)
	}
	if got := list.EnabledIDs(); !reflect.DeepEqual(got, []string{"openai/gpt-5"}) {
		t.Fatalf("a key after cancel changed the enabled list to %v", got)
	}
	if _, saved := list.ConsumeSave(); saved {
		t.Fatal("a key after cancel saved")
	}
	if !list.Result().Cancelled {
		t.Fatal("a key after cancel changed the result")
	}
}
