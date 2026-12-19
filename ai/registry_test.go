package ai

import (
	"slices"
	"testing"
)

func TestGeneratedInputLimitsAreNotAliasedByToModel(t *testing.T) {
	opus, ok := LookupModelExact("anthropic/claude-opus-5-5")
	if !ok || opus.InputLimits == nil || opus.InputLimits.Images == nil || opus.InputLimits.Images.Resize == nil {
		t.Fatalf("Claude Opus 5.5 inputLimits missing: %+v", opus)
	}
	model := opus.ToModel()
	model.InputLimits.MaxRequestBytes = 1
	model.InputLimits.Images.MaxPerRequest = 1
	model.InputLimits.Images.Resize.MaxWidth = 1
	if opus.InputLimits.MaxRequestBytes != 33554432 || opus.InputLimits.Images.MaxPerRequest != 600 || opus.InputLimits.Images.Resize.MaxWidth != 2000 {
		t.Fatalf("ToModel aliased catalog inputLimits: %#v", opus.InputLimits)
	}
}

// µPi's getBuiltinProviders and builtinModels include the radius
// catalog (RADIUS_MODELS); pi-messages is an implemented runtime API.
func TestRuntimeDiscoveryIncludesRadiusCatalog(t *testing.T) {
	if providers := ListProviders(); !slices.Contains(providers, "radius") {
		t.Fatalf("ListProviders() omits radius: %v", providers)
	}
	if runtimeProviders := ListRuntimeProviders(); !slices.Contains(runtimeProviders, "radius") {
		t.Fatalf("ListRuntimeProviders() omits radius: %v", runtimeProviders)
	}
	models := ListModels("radius")
	if len(models) == 0 {
		t.Fatal("ListModels(radius) has no models")
	}
	for _, model := range models {
		if model.API != APIPiMessages {
			t.Fatalf("radius model %s API = %q", model.ID, model.API)
		}
	}
	balanced, ok := LookupModelExact("radius/balanced")
	if !ok || balanced.Enabled == nil || !*balanced.Enabled || balanced.Lab != "Moonshot AI" || len(balanced.Providers) != 1 {
		t.Fatalf("Radius generated evidence = %+v, %t", balanced, ok)
	}
}

func TestLookupByFullyQualified(t *testing.T) {
	m, ok := LookupModel("openai/gpt-4o")
	if !ok {
		t.Fatal("openai/gpt-4o not found")
	}
	if m.Provider != "openai" {
		t.Fatalf("provider = %q want openai", m.Provider)
	}
	if m.ContextWindow == 0 {
		t.Errorf("gpt-4o context window = 0 (parser regression)")
	}
}

func TestLookupByBareID(t *testing.T) {
	if _, ok := LookupModel("gpt-4o"); !ok {
		t.Fatal("bare 'gpt-4o' must resolve")
	}
}

func TestLookupMiss(t *testing.T) {
	if m, ok := LookupModel("not/a-real-model-xyz"); ok {
		t.Fatalf("expected miss, got %+v", m)
	}
	if _, ok := LookupModel(""); ok {
		t.Fatal("empty spec must miss")
	}
}

// LookupModelExact resolves only the fully-qualified provider/id key and must
// NOT borrow another provider's same-named model the way LookupModel does.
// This is the property model resolution relies on to avoid giving
// github-copilot/gpt-4o openai gpt-4o's capabilities.
func TestLookupModelExact_NoCrossProviderBorrow(t *testing.T) {
	// LookupModel cross-resolves the bare id (openai's gpt-4o)...
	if _, ok := LookupModel("github-copilot/gpt-4o"); !ok {
		t.Fatal("precondition: LookupModel should cross-resolve github-copilot/gpt-4o to openai's")
	}
	// ...but LookupModelExact must not, since copilot has no gpt-4o.
	if _, ok := LookupModelExact("github-copilot/gpt-4o"); ok {
		t.Error("LookupModelExact resolved github-copilot/gpt-4o; copilot has no gpt-4o")
	}
	// A genuine provider/model still resolves.
	if _, ok := LookupModelExact("github-copilot/gpt-6.1-sol"); !ok {
		t.Error("LookupModelExact should resolve github-copilot/gpt-6.1-sol")
	}
	if _, ok := LookupModelExact(""); ok {
		t.Error("empty spec must miss")
	}
}

func TestToCapabilities(t *testing.T) {
	m, ok := LookupModel("openai/gpt-4o")
	if !ok {
		t.Fatal("gpt-4o missing")
	}
	caps := m.ToCapabilities()
	if !caps.SupportsToolUse {
		t.Error("SupportsToolUse should be true")
	}
	if caps.ContextWindow != m.ContextWindow {
		t.Errorf("ContextWindow mismatch %d vs %d", caps.ContextWindow, m.ContextWindow)
	}
	if caps.InputCostPer1M != m.InputCostPerMTokens {
		t.Errorf("InputCost mismatch")
	}
}

func TestGeneratedCatalogThinkingLevelMap(t *testing.T) {
	t.Run("anthropic opus exposes max mapping", func(t *testing.T) {
		m, ok := LookupModel("anthropic/claude-opus-4-6")
		if !ok {
			t.Fatal("anthropic/claude-opus-4-6 missing")
		}
		if m.ThinkingLevelMap == nil {
			t.Fatal("ThinkingLevelMap = nil")
		}
		// 0.81.1 renamed the top Anthropic thinking key from xhigh to max
		// (thinkingLevelMap {max: max}).
		mapped, ok := m.ThinkingLevelMap[ThinkingMax]
		if !ok || mapped == nil || *mapped != "max" {
			t.Fatalf("max mapping = %v, %t; want max", mapped, ok)
		}
		levels := GetSupportedThinkingLevels(m.ToModel())
		if len(levels) == 0 || levels[len(levels)-1] != ThinkingMax {
			t.Fatalf("supported thinking levels = %v, want max enabled", levels)
		}
	})

	t.Run("gpt-5 disables off via explicit nil mapping", func(t *testing.T) {
		m, ok := LookupModel("openai/gpt-5")
		if !ok {
			t.Fatal("openai/gpt-5 missing")
		}
		mapped, ok := m.ThinkingLevelMap[ThinkingOff]
		if !ok || mapped != nil {
			t.Fatalf("off mapping = %v, %t; want explicit nil", mapped, ok)
		}
		levels := GetSupportedThinkingLevels(m.ToModel())
		want := []ModelThinkingLevel{ThinkingMinimal, ThinkingLow, ThinkingMedium, ThinkingHigh}
		if len(levels) != len(want) {
			t.Fatalf("supported thinking levels = %v, want %v", levels, want)
		}
		for i := range want {
			if levels[i] != want[i] {
				t.Fatalf("supported thinking levels = %v, want %v", levels, want)
			}
		}
	})
}

func TestGeneratedCatalog0861TranscriptMetadata(t *testing.T) {
	generated, ok := LookupModelExact("anthropic/claude-fable-5")
	if !ok {
		t.Fatal("anthropic/claude-fable-5 missing")
	}
	if generated.PromptCache["short"] != 300 || generated.PromptCache["long"] != 3600 {
		t.Fatalf("prompt cache = %v", generated.PromptCache)
	}
	compat := generated.Compat
	if compat == nil || compat.SupportsMidConvoSystemMessages == nil || !*compat.SupportsMidConvoSystemMessages || compat.SupportsMidConvoToolChanges == nil || !*compat.SupportsMidConvoToolChanges {
		t.Fatalf("mid-conversation compat = %+v", compat)
	}
	if len(compat.AllowedFallbackModels) != 2 || compat.AllowedFallbackModels[0].Model != "claude-opus-4-8" {
		t.Fatalf("allowed fallback models = %+v", compat.AllowedFallbackModels)
	}

	model := generated.ToModel()
	model.PromptCache["short"] = 1
	model.ProviderMeta.Compat.AllowedFallbackModels[0].Model = "changed"
	if generated.PromptCache["short"] != 300 || generated.Compat.AllowedFallbackModels[0].Model != "claude-opus-4-8" {
		t.Fatal("ToModel returned aliases into generated catalog metadata")
	}
}

func TestListModelsFilter(t *testing.T) {
	all := ListModels("")
	openai := ListModels("openai")
	if len(openai) == 0 {
		t.Fatal("no openai models")
	}
	if len(openai) >= len(all) {
		t.Fatalf("openai-only subset (%d) should be smaller than all (%d)", len(openai), len(all))
	}
	for _, m := range openai {
		if m.Provider != "openai" {
			t.Fatalf("filter leaked %q", m.Provider)
		}
	}
}

// Pi 2e0f175b: the catalog is generated from models.dev's v2 catalog, whose realtime and image models are not chat models, so
// `gpt-realtime-2.1`, `gemini-3.1-flash-live-preview` and `gemini-3.1-flash-lite-image` are no longer offered (packages/ai/CHANGELOG.md, Unreleased).
func TestGeneratedCatalogOmitsRealtimeAndImageModelsAsChatModels(t *testing.T) {
	for _, spec := range []string{"azure/gpt-realtime-2.1", "openai/gpt-realtime-2.1", "google/gemini-3.1-flash-live-preview", "google/gemini-3.1-flash-lite-image"} {
		if m, ok := LookupModel(spec); ok {
			t.Errorf("LookupModel(%q) = %s/%s, want no chat model", spec, m.Provider, m.ID)
		}
	}
}

// providers/all.ts:99 getBuiltinModelDataGeneratedAt: the generation time of the built-in catalogs, absent when the manifest carries none. The caller gets a copy, so changing it does not change the catalog's time.
func TestGetBuiltinModelDataGeneratedAtReturnsACopyOfTheManifestTime(t *testing.T) {
	original := GeneratedModelDataGeneratedAt
	t.Cleanup(func() { GeneratedModelDataGeneratedAt = original })

	GeneratedModelDataGeneratedAt = new(float64(1234567890123))
	got := GetBuiltinModelDataGeneratedAt()
	if got == nil || *got != 1234567890123 {
		t.Fatalf("GetBuiltinModelDataGeneratedAt = %v, want 1234567890123", got)
	}
	*got = 1
	if again := GetBuiltinModelDataGeneratedAt(); again == nil || *again != 1234567890123 {
		t.Fatalf("a caller's change reached the catalog time: %v", again)
	}

	GeneratedModelDataGeneratedAt = nil
	if got := GetBuiltinModelDataGeneratedAt(); got != nil {
		t.Fatalf("without a manifest time = %v, want nil", got)
	}
}
