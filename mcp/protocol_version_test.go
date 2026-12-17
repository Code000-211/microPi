package mcp

import (
	"testing"
)

// types.ts:4-10: the client accepts the latest protocol version first, then three older ones, in this order.
func TestSupportedProtocolVersionsOrder(t *testing.T) {
	want := []SupportedProtocolVersion{"2025-11-25", "2025-06-18", "2025-03-26", "2024-11-05"}
	if len(SupportedProtocolVersions) != len(want) {
		t.Fatalf("versions = %v", SupportedProtocolVersions)
	}
	for i, version := range want {
		if SupportedProtocolVersions[i] != version {
			t.Errorf("version %d = %q, want %q", i, SupportedProtocolVersions[i], version)
		}
	}
	if string(SupportedProtocolVersions[0]) != LatestProtocolVersion {
		t.Errorf("the first supported version is the latest: %q", SupportedProtocolVersions[0])
	}
}
