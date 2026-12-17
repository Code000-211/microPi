// The Upstream* constants re-export the last Pi pin from internal/coding/pigversion.
// The pin file, its generator and the parity machinery that consumed them were retired
// with the fidelity contract on 2026-12-17; the values are frozen metadata.
package coding

import "github.com/MichaelKinsy/PiG/internal/coding/pigversion"

// MicroPiVersion is µPi's release line.
const MicroPiVersion = pigversion.MicroPiVersion

// PigVersion is PiG's release line. It advances independently of the upstream
// Pi target.
const PigVersion = pigversion.PigVersion

// Version is PiG's one displayed version: its own release line with the Pi
// release it ports as semver build metadata, one plus: 0.2.0+0.87.1 for a
// release pin, 0.8.0+1.5.2.2443c687 for a commit pin (its commit joins the version
// with a dot, the way pin.build_metadata writes it). Semver
// precedence ignores build metadata, so Version sorts exactly as PigVersion.
// Self-update comparisons, release tags, and the Piglet compatibility check
// still use PigVersion itself.
const Version = pigversion.Version

// UpstreamCommit is the exact Pi commit of the pin.
const UpstreamCommit = pigversion.UpstreamCommit

// UpstreamRef is the pinned tag or commit of Pi.
const UpstreamRef = pigversion.UpstreamRef

// UpstreamVersion is the pinned Pi build's display and ledger version: the
// release version for a tag, the release version plus +<commit[:8]> for a commit
// (Pi 1.1.0+42a3497d). Ledger files and parity inventories are named by it.
const UpstreamVersion = pigversion.UpstreamVersion

// UpstreamPackageVersion is the version Pi's package.json files and `pi --version`
// report. It equals UpstreamVersion for a release tag.
const UpstreamPackageVersion = pigversion.UpstreamPackageVersion
