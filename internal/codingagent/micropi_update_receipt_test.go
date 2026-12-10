package codingagent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/MichaelKinsy/PiG/internal/coding/pigversion"
)

// TestMicroPiStandaloneReceiptDefaultSourceAndVersion guards that a standalone
// install-receipt written by install.sh or `upi update` (recording MicroPiVersion
// and MicroPiReleasesAPIBase with no explicit MICROPI_UPDATE_URL/PIG_UPDATE_URL)
// resolves to TierStandalone, while stale versions or overridden sources are rejected.
func TestMicroPiStandaloneReceiptDefaultSourceAndVersion(t *testing.T) {
	requireStandaloneSelfUpdateTier(t)

	setup := func(t *testing.T, receiptVersion, receiptSource string) string {
		t.Helper()
		home := t.TempDir()
		t.Setenv("MICROPI_HOME", home)
		t.Setenv("PIG_HOME", "")
		t.Setenv("MICROPI_UPDATE_URL", "")
		t.Setenv("PIG_UPDATE_URL", "")
		origVersion := InstalledPigVersion
		t.Cleanup(func() { InstalledPigVersion = origVersion })
		InstalledPigVersion = pigversion.PigVersion

		exe := writeFakeExe(t, t.TempDir())
		if err := WriteStandaloneReceipt(exe, receiptVersion, receiptSource); err != nil {
			t.Fatalf("WriteStandaloneReceipt: %v", err)
		}
		return exe
	}

	t.Run("default_micropi_receipt_resolves_standalone", func(t *testing.T) {
		exe := setup(t, pigversion.MicroPiVersion, MicroPiReleasesAPIBase)
		prov, err := resolveTierForExe(t, exe, fakeCmdRunner{outputs: map[string]string{}})
		if err != nil {
			t.Fatalf("resolveTierForExe: %v", err)
		}
		if prov.Tier != tierStandalone {
			t.Fatalf("tier = %s, want %s (validate err: %v)", prov.Tier, tierStandalone, validateStandaloneReceipt(exe))
		}
	})

	t.Run("stale_micropi_version_rejected", func(t *testing.T) {
		exe := setup(t, "0.0.1", MicroPiReleasesAPIBase)
		prov, err := resolveTierForExe(t, exe, fakeCmdRunner{outputs: map[string]string{}})
		if err != nil {
			t.Fatalf("resolveTierForExe: %v", err)
		}
		if prov.Tier != tierUnsupported {
			t.Fatalf("tier = %s, want %s for stale MicroPiVersion", prov.Tier, tierUnsupported)
		}
	})

	t.Run("explicit_update_url_overrides_default_source", func(t *testing.T) {
		exe := setup(t, pigversion.MicroPiVersion, MicroPiReleasesAPIBase)
		t.Setenv("MICROPI_UPDATE_URL", "https://custom.example/manifest.json")
		prov, err := resolveTierForExe(t, exe, fakeCmdRunner{outputs: map[string]string{}})
		if err != nil {
			t.Fatalf("resolveTierForExe: %v", err)
		}
		if prov.Tier != tierUnsupported {
			t.Fatalf("tier = %s, want %s when MICROPI_UPDATE_URL disagrees with receipt", prov.Tier, tierUnsupported)
		}
	})

	t.Run("install_sh_literal_receipt_format_and_ca_sidecar_validate", func(t *testing.T) {
		home := t.TempDir()
		t.Setenv("MICROPI_HOME", home)
		t.Setenv("PIG_HOME", "")
		t.Setenv("MICROPI_UPDATE_URL", "")
		t.Setenv("PIG_UPDATE_URL", "")
		origVersion := InstalledPigVersion
		t.Cleanup(func() { InstalledPigVersion = origVersion })
		InstalledPigVersion = pigversion.PigVersion

		exe := writeFakeExe(t, t.TempDir())
		exeBytes, err := os.ReadFile(exe)
		if err != nil {
			t.Fatalf("read fake exe: %v", err)
		}
		exeSum := sha256.Sum256(exeBytes)
		caBytes := []byte("-----BEGIN CERTIFICATE-----\nTEST\n-----END CERTIFICATE-----\n")
		caPath := filepath.Join(home, updateTransportCASidecarName)
		if err := os.WriteFile(caPath, caBytes, 0o600); err != nil {
			t.Fatalf("write CA sidecar: %v", err)
		}
		caSum := sha256.Sum256(caBytes)

		// Emit the exact literal format produced by install.sh.
		receiptBody := fmt.Sprintf(
			"kind=standalone\nexecutable=%s\npig-version=%s\nsha256=%s\nupdate-source=%s\nupdate-ca-sha256=%s\n",
			canonicalPath(exe),
			pigversion.MicroPiVersion,
			hex.EncodeToString(exeSum[:]),
			MicroPiReleasesAPIBase,
			hex.EncodeToString(caSum[:]),
		)
		receiptPath := filepath.Join(home, standaloneReceiptName)
		if err := os.WriteFile(receiptPath, []byte(receiptBody), 0o600); err != nil {
			t.Fatalf("write literal receipt: %v", err)
		}
		if err := validateStandaloneReceipt(exe); err != nil {
			t.Fatalf("validateStandaloneReceipt: %v", err)
		}
	})

	t.Run("self_replace_commit_remains_valid_for_subsequent_update", func(t *testing.T) {
		exe := setup(t, pigversion.MicroPiVersion, MicroPiReleasesAPIBase)
		t.Setenv("PIG_UPDATE_ALLOW_LOOPBACK_HTTP", "1")
		newPayload := []byte("#!/bin/sh\necho updated\n")
		newSum := sha256.Sum256(newPayload)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/octet-stream")
			_, _ = w.Write(newPayload)
		}))
		defer srv.Close()

		bin := UpdateBinary{
			URL:    srv.URL + "/upi-linux-amd64",
			SHA256: hex.EncodeToString(newSum[:]),
		}
		if err := SelfReplaceAtWithCommit(context.Background(), srv.Client(), bin, exe, func() error {
			return WriteStandaloneReceipt(exe, pigversion.MicroPiVersion, MicroPiReleasesAPIBase)
		}); err != nil {
			t.Fatalf("SelfReplaceAtWithCommit: %v", err)
		}
		prov, err := resolveTierForExe(t, exe, fakeCmdRunner{outputs: map[string]string{}})
		if err != nil {
			t.Fatalf("resolveTierForExe after update: %v", err)
		}
		if prov.Tier != tierStandalone {
			t.Fatalf("tier after update = %s, want %s (validate err: %v)", prov.Tier, tierStandalone, validateStandaloneReceipt(exe))
		}
	})
}
