package codingagent

// µPi: PiG's outbound install-telemetry ping (https://pi-in-go.dev/api/report-install)
// is removed. recordChangelogVersionAndMaybeReportInstall still records the last seen
// changelog version locally and returns newer changelog entries for "What's New",
// without spawning any network request.

// recordChangelogVersionAndMaybeReportInstall updates the recorded changelog
// version locally on a fresh install or version bump with new changelog entries.
// µPi: never sends install telemetry pings.
func recordChangelogVersionAndMaybeReportInstall(sm *SettingsManager, appVersion string, allEntries []ChangelogEntry) []ChangelogEntry {
	lastSeen := sm.GetLastChangelogVersion()
	if lastSeen == "" {
		_ = sm.SetLastChangelogVersion(appVersion)
		return nil
	}
	if lastSeen == appVersion {
		return nil
	}
	newEntries, ok := GetNewEntries(allEntries, lastSeen)
	if !ok {
		_ = sm.SetLastChangelogVersion(appVersion)
		return nil
	}
	if len(newEntries) == 0 {
		return nil
	}
	_ = sm.SetLastChangelogVersion(appVersion)
	return newEntries
}
