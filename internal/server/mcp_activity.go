package server

import (
	"net/http"

	"github.com/tlmcguire/aisai/internal/mcp"
)

// EnableMCPActivity makes the workspace log available on an authenticated
// desktop transport or an owner-only Unix socket. Call it before serving.
func (s *Server) EnableMCPActivity() { s.mcpActivity = true }

func (s *Server) handleMCPActivity(w http.ResponseWriter, r *http.Request) {
	if !s.mcpActivity || r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		writeError(w, http.StatusForbidden, "forbidden", "MCP activity requires the native desktop or a private local socket.")
		return
	}
	entries, err := mcp.RecentToolActivity(r.Context(), s.cfg.Workspace)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "activity_unavailable", "MCP activity history could not be read.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, map[string]any{"entries": entries})
}
