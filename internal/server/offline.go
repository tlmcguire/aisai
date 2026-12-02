package server

import (
	"net/http"

	"github.com/tlmcguire/aisai/internal/audit"
)

// offlineRoutes admits local audit operations and optional loopback model calls.
// Creation and scan handlers validate request bodies before starting work.
// Registering a new live route keeps it disabled in offline mode by default.
func offlineRoutes(mux *http.ServeMux, localModels bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, pattern := mux.Handler(r)
		switch pattern {
		case "", // let ServeMux handle unknown paths and method errors
			"GET /api/health", "GET /api/config", "GET /api/config/mcp/activity",
			"GET /api/providers", "GET /api/models", "GET /api/chat/capabilities",
			"GET /api/ecosystems", "GET /api/packages/link",
			"POST /api/audits", "GET /api/audits", "GET /api/audits/{id}",
			"GET /api/audits/{id}/graph", "GET /api/audits/{id}/files",
			"GET /api/audits/{id}/file", "PUT /api/audits/{id}/file",
			"GET /api/audits/{id}/ast", "GET /api/audits/{id}/chunks",
			"GET /api/audits/{id}/external-scanner", "GET /api/audits/{id}/findings",
			"GET /api/audits/{id}/findings/{fid}", "POST /api/audits/{id}/findings/{fid}/state",
			"POST /api/audits/{id}/scan", "GET /api/audits/{id}/jobs/{job}",
			"POST /api/audits/{id}/apply-patch", "POST /api/audits/{id}/reject-patch",
			"POST /api/audits/{id}/revert-patch", "GET /api/audits/{id}/changes",
			"GET /api/audits/{id}/changes.patch", "DELETE /api/audits/{id}/workspace",
			"POST /api/audits/{id}/index", "GET /api/audits/{id}/index/status",
			"POST /api/audits/{id}/advisories", "GET /api/audits/{id}/advisories",
			"GET /api/audits/{id}/advisories/checks", "GET /api/audits/{id}/advisories/diff",
			"POST /api/audits/{id}/advisories/recheck", "GET /api/advisories/notifications",
			"POST /api/advisories/notifications/read", "GET /api/advisories/status",
			"GET /api/audits/{id}/export", "GET /ws":
			mux.ServeHTTP(w, r)
		case "POST /api/chat", "POST /api/chat/title", "POST /api/models", "POST /api/models/unload":
			if !localModels {
				fail(w, audit.ErrOffline)
				return
			}
			mux.ServeHTTP(w, r)
		default:
			fail(w, audit.ErrOffline)
		}
	})
}
