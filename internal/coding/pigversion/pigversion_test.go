package pigversion

import (
	"regexp"
	"strings"
	"testing"
)

// The constants keep the values of the last pin (the pin file and its generator
// automation/pin/pin.py were retired with the parity apparatus on 2026-12-17). A run
// that overrides the pin with PI_UPSTREAM_REF builds with an overlay of the
// generated file, so only the relations between the constants are asserted here.
func TestUpstreamConstantsAreConsistent(t *testing.T) {
	if !regexp.MustCompile(`^[0-9a-f]{40}$`).MatchString(UpstreamCommit) {
		t.Fatalf("UpstreamCommit = %q, want 40 lowercase hex digits", UpstreamCommit)
	}
	wantVersion := UpstreamPackageVersion
	if !regexp.MustCompile(`^\d+\.\d+\.\d+`).MatchString(UpstreamPackageVersion) {
		t.Fatalf("UpstreamPackageVersion = %q is not a release version", UpstreamPackageVersion)
	}
	if UpstreamRef == UpstreamCommit {
		wantVersion += "+" + UpstreamCommit[:8]
	} else if UpstreamRef != "v"+UpstreamPackageVersion {
		t.Fatalf("UpstreamRef = %q is neither the tag of %s nor the commit", UpstreamRef, UpstreamPackageVersion)
	}
	if UpstreamVersion != wantVersion {
		t.Fatalf("UpstreamVersion = %q, want %q for ref %q", UpstreamVersion, wantVersion, UpstreamRef)
	}
}

// Semver allows one plus sign: a commit pin's version joins the package version and
// the commit with a dot inside the single build-metadata field.
func TestVersionHasOneBuildMetadataField(t *testing.T) {
	want := PigVersion + "+" + strings.ReplaceAll(UpstreamVersion, "+", ".")
	if Version != want {
		t.Fatalf("Version = %q, want %q", Version, want)
	}
	if strings.Count(Version, "+") != 1 {
		t.Fatalf("Version %q has more than one plus sign", Version)
	}
}
