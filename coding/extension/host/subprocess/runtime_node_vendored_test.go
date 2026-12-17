package subprocess_test

// Shared helpers of the vendored-runtime test layer: the stub tables the runtime shims are built from. The pinned-Pi comparison
// tests that used the rest of these helpers were removed with the oracle apparatus; the stub tables stay because the
// vendoring-gate tests still use them.

// vendoredAPIReexports lists the values a bridge stub also re-exports from
// Pi's own module of the implementation, so that
// `@earendil-works/pi-ai/api/<api>` exports them as under Pi.
var vendoredAPIReexports = map[string]string{
	"openai-completions": `export { convertMessages } from "./openai-completions.impl.js";` + "\n",
	"pi-messages":        `export { PiMessagesResponseError } from "./pi-messages.impl.js";` + "\n",
}

// vendoredBridgeHelperImports and vendoredBridgeHelperExports are what the openai-codex-responses stub adds: its three Codex WebSocket helpers come from the bridge, which reaches the Go cache of
// the provider-bridge child (Pi's keep them in process-local maps).
var vendoredBridgeHelperImports = map[string]string{"openai-codex-responses": ", bridgeCodexWebSocketHelpers"}
var vendoredBridgeHelperExports = map[string]string{
	"openai-codex-responses": "export const { closeOpenAICodexWebSocketSessions, getOpenAICodexWebSocketDebugStats, resetOpenAICodexWebSocketDebugStats } = bridgeCodexWebSocketHelpers();\n",
}

// vendoredBridgeStubs are pi-ai's builtin API implementations, which import
// vendor SDKs; each is a stub that loads PiG's bridge to its host providers.
var vendoredBridgeStubs = func() map[string]string {
	stubs := map[string]string{
		"pi-ai/api/openrouter-images.js": "// PiG: image generation has no host provider (D74); see automation/gen/vendor-pi-dist.sh.\n" +
			"import { bridgeImages } from \"../../../pi-ai-bridge.mjs\";\nexport const generateImages = bridgeImages(\"openrouter-images\");\n",
	}
	for _, api := range []string{"anthropic-messages", "azure-openai-responses", "bedrock-converse-stream", "google-generative-ai", "google-vertex",
		"mistral-conversations", "openai-codex-responses", "openai-completions", "openai-responses", "pi-messages"} {
		stubs["pi-ai/api/"+api+".js"] = "// PiG: the " + api + " implementation runs in PiG's host (D74); see automation/gen/vendor-pi-dist.sh.\n" +
			"import { bridgeApi" + vendoredBridgeHelperImports[api] + " } from \"../../../pi-ai-bridge.mjs\";\n" + vendoredAPIReexports[api] +
			"export const { stream, streamSimple } = bridgeApi(\"" + api + "\");\n" + vendoredBridgeHelperExports[api]
	}
	return stubs
}()
