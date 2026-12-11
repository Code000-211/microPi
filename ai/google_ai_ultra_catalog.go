package ai

// µPi: puts the Google AI Ultra plan into the bundled catalog, as pi does
// (packages/ai/catalog/providers/google-ai-ultra.ts is part of the catalog barrel there). The port
// shipped the provider only as code behind an extension, so `upi --list-models`, `upi login`,
// `/login`, `upi auth check` and every session that composes the catalog without extensions did not
// see the plan. The models come from GoogleAIUltraModels(), the plan's fixed list: the plan has no
// model list endpoint.

func init() {
	GeneratedProviders = append(GeneratedProviders, string(KnownProviderGoogleAIUltra))
	GeneratedModels = append(GeneratedModels, googleAIUltraGeneratedModels()...)
}

// googleAIUltraGeneratedModels lists the plan's models in the catalog's row shape.
func googleAIUltraGeneratedModels() []GeneratedModel {
	models := GoogleAIUltraModels()
	rows := make([]GeneratedModel, 0, len(models))
	for _, model := range models {
		rows = append(rows, GeneratedModel{
			ID:               model.ID,
			Provider:         string(KnownProviderGoogleAIUltra),
			DisplayName:      model.DisplayName,
			API:              APIGoogleInteractions,
			BaseURL:          googleInteractionsDefaultBaseURL,
			ThinkingLevelMap: model.ThinkingLevelMap,
			InputLimits:      googleAIUltraInputLimits(),
			ContextWindow:    model.Capabilities.ContextWindow,
			MaxOutputTokens:  model.Capabilities.MaxOutputTokens,
			Reasoning:        true,
			Capabilities:     append([]string(nil), model.Input...),
		})
	}
	return rows
}

// googleAIUltraInputLimits holds the plan's request limits: the Interactions API accepts inline data
// under 100 MB per request (generateContent allows 20 MB), and Gemini models take at most 3,600
// images per request.
func googleAIUltraInputLimits() *ModelInputLimits {
	return &ModelInputLimits{
		MaxRequestBytes: 100 * 1024 * 1024,
		Images:          &ModelImageInputLimits{MaxPerRequest: 3600},
	}
}
