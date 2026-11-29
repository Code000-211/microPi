// µPi: public facade over internal/packagemanager so external hosts (such as upi-daemon)
// can manage Pi packages in-process without duplicating settings/npm/git resolution.
package coding

import (
	"github.com/MichaelKinsy/PiG/internal/packagemanager"
)

// ConfiguredPackage describes one package configured in user or project settings.
type ConfiguredPackage struct {
	Source        string `json:"source"`
	Scope         string `json:"scope"`
	Filtered      bool   `json:"filtered"`
	InstalledPath string `json:"installedPath,omitempty"`
}

// PackageUpdate describes an available update for an installed, unpinned package.
type PackageUpdate struct {
	Source      string `json:"source"`
	DisplayName string `json:"displayName"`
	Type        string `json:"type"`
	Scope       string `json:"scope"`
}

// PackageManager manages Pi packages configured in global and project settings.
type PackageManager struct {
	inner *packagemanager.PackageManager
}

// NewPackageManager constructs a PackageManager for cwd and agentDir over settings.
func NewPackageManager(cwd, agentDir string, settings *SettingsManager, output PackageCommandOutput) *PackageManager {
	return &PackageManager{
		inner: packagemanager.NewPackageManager(packagemanager.PackageManagerOptions{
			CWD:             cwd,
			AgentDir:        agentDir,
			SettingsManager: settings,
			CommandOutput:   output,
		}),
	}
}

// SetProgressCallback registers a progress listener for install, update and remove operations.
func (m *PackageManager) SetProgressCallback(cb ProgressCallback) {
	m.inner.SetProgressCallback(cb)
}

// ListConfiguredPackages returns global and project packages with their resolved install paths.
func (m *PackageManager) ListConfiguredPackages() []ConfiguredPackage {
	pkgs := m.inner.ListConfiguredPackages()
	out := make([]ConfiguredPackage, len(pkgs))
	for i, pkg := range pkgs {
		out[i] = ConfiguredPackage{
			Source:        pkg.Source.Source,
			Scope:         pkg.Scope,
			Filtered:      pkg.Source.WasObject,
			InstalledPath: pkg.InstalledPath,
		}
	}
	return out
}

// InstallAndPersist installs source (npm, git, or local path) and persists it in settings.
func (m *PackageManager) InstallAndPersist(source string, local bool) error {
	return m.inner.InstallAndPersist(source, local)
}

// RemoveAndPersist removes installed artifacts for source and removes it from settings.
func (m *PackageManager) RemoveAndPersist(source string, local bool) (bool, error) {
	return m.inner.RemoveAndPersist(source, local)
}

// Update refreshes all unpinned packages when source is empty, or the matching package otherwise.
func (m *PackageManager) Update(source string) error {
	return m.inner.Update(source)
}

// CheckForAvailableUpdates checks npm and git remotes for newer versions of unpinned packages.
func (m *PackageManager) CheckForAvailableUpdates() []PackageUpdate {
	updates := m.inner.CheckForAvailableUpdates()
	out := make([]PackageUpdate, len(updates))
	for i, u := range updates {
		out[i] = PackageUpdate{
			Source:      u.Source,
			DisplayName: u.DisplayName,
			Type:        u.Type,
			Scope:       u.Scope,
		}
	}
	return out
}
