package server

import (
	"context"
	"log"
	"net/http"
	"time"

	"github.com/tlmcguire/aisai/internal/findings"
	"github.com/tlmcguire/aisai/internal/mcp"
	"github.com/tlmcguire/aisai/internal/model"
)

// ScannerImporter is the read-only local adapter's normalized import API.
type ScannerImporter interface {
	Import(context.Context, *findings.Store, string, string, func(string) model.PURL) (mcp.ScannerImport, error)
}

type scannerRun struct {
	mcp.ScannerImport
	At     time.Time `json:"at"`
	Failed bool      `json:"failed"`
}

// SetScanner attaches the operator-only adapter before the HTTP server
// starts serving on an authenticated or owner-only transport.
func (s *Server) SetScanner(scanner ScannerImporter) { s.scanner = scanner }

func (s *Server) handleScannerStatus(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if s.manager == nil {
		writeJSON(w, http.StatusOK, map[string]any{"enabled": false})
		return
	}
	if _, err := s.manager.Snapshot(id); err != nil {
		fail(w, err)
		return
	}
	last, _ := s.scannerRuns.Load(id)
	writeJSON(w, http.StatusOK, map[string]any{"enabled": s.scanner != nil, "last": last})
}

func (s *Server) handleScannerImport(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Origin") != "" || r.Header.Get("Sec-Fetch-Site") != "" {
		writeError(w, http.StatusForbidden, "forbidden", "Scanner import requires the native desktop or local CLI.")
		return
	}
	if s.scanner == nil || s.manager == nil || s.store == nil {
		writeError(w, http.StatusServiceUnavailable, "disabled", "The external findings adapter is disabled.")
		return
	}
	id := r.PathValue("id")
	a, err := s.manager.Snapshot(id)
	if err != nil {
		fail(w, err)
		return
	}
	if a.Status != model.AuditReady || a.SourcesDeleted {
		writeError(w, http.StatusConflict, "conflict", "Scanner import needs a ready audit with source files.")
		return
	}
	root, err := s.manager.WorkspaceRoot(id)
	if err != nil {
		fail(w, err)
		return
	}
	result, importErr := s.scanner.Import(r.Context(), s.store, id, root, s.manager.PackageLookupForFiles(id))
	run := scannerRun{ScannerImport: result, At: time.Now().UTC(), Failed: importErr != nil}
	s.scannerRuns.Store(id, run)
	log.Printf("mcp scanner import tool=%q audit=%q imported=%d duplicates=%d invalid=%d resultBytes=%d failed=%t",
		run.Tool, id, run.Imported, run.Duplicates, run.Invalid, run.ResultBytes, run.Failed)
	if importErr != nil {
		writeError(w, http.StatusBadGateway, "scanner_failed", "The external findings adapter could not complete this import.")
		return
	}
	writeJSON(w, http.StatusOK, run)
}
