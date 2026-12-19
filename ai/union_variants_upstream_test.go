package ai

import (
	"encoding/json"
	"testing"
)

// Pi compat-schema.ts:24 ChatTemplateKwargValueSchema: a string, number, boolean or null, or a `{ $var, omitWhenOff? }` placeholder. Every kind
// decodes from models.json compat into the value the request resolver reads. This checks the decode only: Pig's `any` accepts any object where Pi's
// schema allows only the three `$var` literals, and the payload test TestChatTemplateKwargValueKindsReachThePayload covers the resolver.
func TestChatTemplateKwargValueAllKindsDecodeFromCompat(t *testing.T) {
	var compat OpenAICompat
	const doc = `{"chatTemplateKwargs":{"text":"x","number":1.5,"flag":true,"nothing":null,"placeholder":{"$var":"thinking.budget","omitWhenOff":true}}}`
	if err := json.Unmarshal([]byte(doc), &compat); err != nil {
		t.Fatal(err)
	}
	var kwargs map[string]ChatTemplateKwargValue = compat.ChatTemplateKwargs
	if kwargs["text"] != "x" || kwargs["number"] != 1.5 || kwargs["flag"] != true {
		t.Fatalf("scalar kinds decoded as %#v", kwargs)
	}
	if value, present := kwargs["nothing"]; !present || value != nil {
		t.Fatalf("null must stay a present nil, got %#v present=%v", value, present)
	}
	if placeholder, ok := kwargs["placeholder"].(map[string]any); !ok || placeholder["$var"] != "thinking.budget" || placeholder["omitWhenOff"] != true {
		t.Fatalf("placeholder decoded as %#v", kwargs["placeholder"])
	}
}
