package ai

import (
	"encoding/json"
	"testing"
)

// mustTools decodes a tool schema list from JSON or fails the test.
func mustTools(t *testing.T, raw string) []ToolSchema {
	t.Helper()
	var tools []ToolSchema
	if err := json.Unmarshal([]byte(raw), &tools); err != nil {
		t.Fatal(err)
	}
	return tools
}

// sharedModel builds a model with the provider metadata the stream tests address.
func sharedModel(id, provider string, api API, reasoning bool, input []string, compat *ModelCompat) *Model {
	return &Model{ID: id, Input: input, ProviderMeta: ProviderMetadata{ProviderID: provider, API: api, Reasoning: reasoning, Compat: compat}}
}

func classifierTestModel(provider, id string) *ClassifierModel {
	return &ClassifierModel{ID: id, Name: id, API: "test-classifier", Provider: provider, BaseURL: "https://example.test/v1", Input: []string{"text"}, ContextWindow: 1000}
}

func classifierTestContext() ClassifierContext {
	return ClassifierContext{State: JsonObject{"text": "yes"}, Questions: ClassifierQuestions{{ID: "approved", Question: ClassifierBoolQuestion{Instructions: "Does this express approval?", Criteria: ClassifierBoolCriteria{True: "Approval", False: "No approval"}}}}}
}

// lazyProbeMessage is the partial message the stream-order probes replay.
func lazyProbeMessage(stop StopReason) *AssistantMessage {
	return &AssistantMessage{Content: []AssistantContentBlock{}, API: "probe-api", Provider: "probe", Model: "probe-model", StopReason: stop}
}
