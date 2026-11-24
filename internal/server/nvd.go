package server

import (
	"net/http"

	"github.com/tlmcguire/aisai/internal/audit"
)

// handleSetNVD turns the NVD lookup on or off, and optionally sets its API key.
// The key is kept in memory and is never written to the configuration file;
// the desktop app keeps it in the keychain. The answer says whether a key is
// set, never the key itself.
func (s *Server) handleSetNVD(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Enabled  bool   `json:"enabled"`
		APIKey   string `json:"apiKey"`
		ClearKey bool   `json:"clearKey"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	s.cfg.NVDEnabled = req.Enabled
	if req.APIKey != "" {
		s.cfg.NVDAPIKey = req.APIKey
	}
	if req.ClearKey {
		s.cfg.NVDAPIKey = ""
	}
	s.manager.SetNVD(audit.NVDClientFor(s.cfg))

	saved := true
	saveErr := ""
	if err := s.cfg.Save(); err != nil {
		// The choice still holds for this session; say that it was not kept.
		saved = false
		saveErr = err.Error()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"enabled": req.Enabled,
		"keySet":  s.cfg.NVDAPIKey != "",
		"offline": s.cfg.AdvisoryOffline,
		"saved":   saved,
		"error":   saveErr,
	})
}
