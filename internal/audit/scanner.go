package audit

import "github.com/tlmcguire/aisai/internal/model"

// PackageLookupForFiles maps workspace-relative paths to the audited package
// identities assigned by acquisition.
func (m *Manager) PackageLookupForFiles(id string) func(string) model.PURL {
	a, err := m.audit(id)
	if err != nil {
		return nil
	}
	a.mu.RLock()
	mapping := a.pkgByDir
	a.mu.RUnlock()
	return func(path string) model.PURL { return packageForPath(mapping, path) }
}
