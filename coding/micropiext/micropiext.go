// Package micropiext bundles microPi's native built-in Go extensions (builtin:subagents,
// builtin:workflows) for embedding by cmd/upi and microPi-Desktop (upi-daemon), while keeping
// PiG's stock coding/cli built-in list untouched for Pi parity tests.
package micropiext

import (
	"github.com/MichaelKinsy/PiG/coding"
	"github.com/MichaelKinsy/PiG/coding/extension"
	"github.com/MichaelKinsy/PiG/coding/subagents"
	"github.com/MichaelKinsy/PiG/coding/workflows"
	"github.com/MichaelKinsy/PiG/internal/codingagent"
	"github.com/MichaelKinsy/PiG/internal/packagemanager"
)

// BuiltInNames lists microPi's native built-in extension identifiers in load order.
var BuiltInNames = []string{
	subagents.ExtensionName,
	workflows.ExtensionName,
}

// BuiltInExtensions returns microPi's native built-in extension factories for cli.MainOptions
// and DefaultResourceLoaderOptions.
func BuiltInExtensions() []extension.InlineExtension {
	return []extension.InlineExtension{
		subagents.InlineExtension(),
		workflows.InlineExtension(),
	}
}

// DesktopResourceLoaderOptions returns DefaultResourceLoaderOptions enabling microPi's
// built-in extensions in microPi-Desktop while honoring `-builtin:subagents` / `-builtin:workflows`
// exclusions in global or project settings.json.
func DesktopResourceLoaderOptions(cwd, agentDir string) *coding.DefaultResourceLoaderOptions {
	if agentDir == "" {
		agentDir = coding.DefaultAgentDir()
	}
	sm := codingagent.NewSettingsManager(cwd, agentDir)
	items, _ := packagemanager.ResolveBuiltinExtensions(sm, BuiltInNames)
	paths := make([]string, 0, len(BuiltInNames))
	for _, item := range items {
		if item.Enabled {
			paths = append(paths, item.Path)
		}
	}
	return &coding.DefaultResourceLoaderOptions{
		ExtensionFactories:       BuiltInExtensions(),
		AdditionalExtensionPaths: paths,
	}
}
