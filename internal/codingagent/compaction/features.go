// SPDX-License-Identifier: MIT

package compaction

import (
	"os"
	"sync/atomic"
)

// µPi's additions to compaction, each on (compaction/features.ts compactionFeatures). Tests of Pi's own compaction (its requests, its
// thresholds) turn them off; nothing else does. The third, the user's compacted messages kept verbatim, is
// codingagent.SetCompactionUserMessages.
var (
	// aheadOff turns off the summary made in the background before the threshold is reached (compactionFeatures.ahead, CompactionAhead).
	aheadOff atomic.Bool
	// cachedPrefixOff turns off the summary asked as the continuation of the session's own request (compactionFeatures.cachedPrefix,
	// CompactOnCachedPrefix).
	cachedPrefixOff atomic.Bool
	// µPi: diskArchiveOff turns off writing pre-compaction verbatim segments and INDEX.md on commit.
	diskArchiveOff atomic.Bool
	// µPi: activeJobsCheckpointOff turns off appending live background jobs and active subagents to compaction summaries.
	activeJobsCheckpointOff atomic.Bool
	// µPi: activeFileRestorationOff turns off re-attaching recently active workspace files after compaction.
	activeFileRestorationOff atomic.Bool
	// µPi: imageEvictionOff turns off quarter-block hysteresis image eviction when requests exceed model limits.
	imageEvictionOff atomic.Bool
	// µPi: overflowRetryOff turns off single-message shrink and turn-prefix overflow retry in compaction.
	overflowRetryOff atomic.Bool
)

// AheadEnabled reports whether the summary is made ahead of the threshold.
func AheadEnabled() bool { return !aheadOff.Load() }

// CachedPrefixEnabled reports whether the summary is asked on the session's cached prefix.
func CachedPrefixEnabled() bool { return !cachedPrefixOff.Load() }

// DiskArchiveEnabled reports whether compaction writes pre-compaction segments to disk.
//
// µPi: enabled by default; Pi parity tests can turn it off with SetDiskArchive(false).
func DiskArchiveEnabled() bool { return !diskArchiveOff.Load() }

// ActiveJobsCheckpointEnabled reports whether compaction snapshots running background jobs and active subagents.
//
// µPi: enabled by default; opt-out via MICROPI_COMPACT_ACTIVE_JOBS=0 or SetActiveJobsCheckpoint(false).
func ActiveJobsCheckpointEnabled() bool {
	if activeJobsCheckpointOff.Load() {
		return false
	}
	return os.Getenv("MICROPI_COMPACT_ACTIVE_JOBS") != "0"
}

// ActiveFileRestorationEnabled reports whether compaction re-attaches recently active workspace files fresh from disk.
//
// µPi: enabled by default; opt-out via MICROPI_COMPACT_RESTORE_FILES=0 or SetActiveFileRestoration(false).
func ActiveFileRestorationEnabled() bool {
	if activeFileRestorationOff.Load() {
		return false
	}
	return os.Getenv("MICROPI_COMPACT_RESTORE_FILES") != "0"
}

// ImageEvictionEnabled reports whether quarter-block hysteresis image eviction is active.
//
// µPi: enabled by default; opt-out via MICROPI_IMAGE_EVICTION=0 or SetImageEviction(false).
func ImageEvictionEnabled() bool {
	if imageEvictionOff.Load() {
		return false
	}
	return os.Getenv("MICROPI_IMAGE_EVICTION") != "0"
}

// OverflowRetryEnabled reports whether single-message shrinking and turn-prefix overflow retries are active.
//
// µPi: enabled by default; opt-out via MICROPI_COMPACT_OVERFLOW_RETRY=0 or SetOverflowRetry(false).
func OverflowRetryEnabled() bool {
	if overflowRetryOff.Load() {
		return false
	}
	return os.Getenv("MICROPI_COMPACT_OVERFLOW_RETRY") != "0"
}

// SetAhead turns the summary made ahead on or off and returns the function that restores the previous state. For tests of Pi's own
// compaction (compactionFeatures.ahead = false).
func SetAhead(on bool) (restore func()) {
	previous := aheadOff.Swap(!on)
	return func() { aheadOff.Store(previous) }
}

// SetCachedPrefix turns the summary on the cached prefix on or off and returns the function that restores the previous state. For tests
// of Pi's own compaction (compactionFeatures.cachedPrefix = false).
func SetCachedPrefix(on bool) (restore func()) {
	previous := cachedPrefixOff.Swap(!on)
	return func() { cachedPrefixOff.Store(previous) }
}

// SetDiskArchive turns the compaction disk archive on or off and returns the function that restores the previous state.
//
// µPi: for tests of Pi's own compaction that do not expect archive files or footer hints.
func SetDiskArchive(on bool) (restore func()) {
	previous := diskArchiveOff.Swap(!on)
	return func() { diskArchiveOff.Store(previous) }
}

// SetActiveJobsCheckpoint turns the live background jobs & subagents checkpoint on or off and returns a restore function.
//
// µPi: for tests of Pi's own compaction or targeted active-jobs checkpoint tests.
func SetActiveJobsCheckpoint(on bool) (restore func()) {
	previous := activeJobsCheckpointOff.Swap(!on)
	return func() { activeJobsCheckpointOff.Store(previous) }
}

// SetActiveFileRestoration turns post-compaction active-file restoration on or off and returns a restore function.
//
// µPi: for tests of Pi's own compaction or targeted active-file restoration tests.
func SetActiveFileRestoration(on bool) (restore func()) {
	previous := activeFileRestorationOff.Swap(!on)
	return func() { activeFileRestorationOff.Store(previous) }
}

// SetImageEviction turns quarter-block hysteresis image eviction on or off and returns a restore function.
//
// µPi: for tests verifying baseline or targeted image eviction behavior.
func SetImageEviction(on bool) (restore func()) {
	previous := imageEvictionOff.Swap(!on)
	return func() { imageEvictionOff.Store(previous) }
}

// SetOverflowRetry turns single-message/turn-prefix compaction overflow retry on or off and returns a restore function.
//
// µPi: for PiG parity tests asserting baseline single-message overflow error propagation.
func SetOverflowRetry(on bool) (restore func()) {
	previous := overflowRetryOff.Swap(!on)
	return func() { overflowRetryOff.Store(previous) }
}
