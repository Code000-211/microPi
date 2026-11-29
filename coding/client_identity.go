package coding

// Ports packages/coding-agent/src/core/client-identity.ts.

import (
	"github.com/MichaelKinsy/PiG/ai"
	icodingagent "github.com/MichaelKinsy/PiG/internal/codingagent"
)

// getClientIdentity is how requests identify the client to providers: a detailed `User-Agent`,
// with attribution permanently disabled.
// µPi: PiG telemetry and provider attribution headers are removed.
func getClientIdentity(_ *icodingagent.SettingsManager) *ai.ClientIdentity {
	return &ai.ClientIdentity{
		UserAgent:       new(ai.UserAgentDetailed),
		Version:         new(Version),
		AttributionNull: true,
	}
}
