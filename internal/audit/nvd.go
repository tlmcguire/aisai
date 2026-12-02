package audit

import (
	"github.com/tlmcguire/aisai/internal/advisory"
	"github.com/tlmcguire/aisai/internal/config"
)

// NVDClientFor returns the NVD client the configuration asks for, or nil when
// NVD must not be asked: it is disabled, or the advisory layer is offline.
func NVDClientFor(cfg *config.Config) *advisory.NVDClient {
	if cfg == nil || !cfg.NVDEnabled || cfg.AdvisoryOffline || cfg.Offline {
		return nil
	}
	return advisory.NewNVD(advisory.NVDOptions{APIKey: cfg.NVDAPIKey})
}

// SetNVD replaces the NVD client used by advisory lookups. Passing nil turns
// NVD off. It takes effect on the next lookup.
func (m *Manager) SetNVD(client *advisory.NVDClient) {
	m.nvdMu.Lock()
	defer m.nvdMu.Unlock()
	m.nvd = client
}

func (m *Manager) nvdClient() *advisory.NVDClient {
	m.nvdMu.RLock()
	defer m.nvdMu.RUnlock()
	return m.nvd
}
