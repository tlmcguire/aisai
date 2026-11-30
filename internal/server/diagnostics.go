package server

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"time"

	"github.com/tlmcguire/aisai/internal/audit"
	"github.com/tlmcguire/aisai/internal/diagnostics"
	"github.com/tlmcguire/aisai/internal/model"
)

func (s *Server) checkProject(w http.ResponseWriter, id string) (audit.DebugTarget, bool) {
	if s.manager == nil {
		writeError(w, http.StatusServiceUnavailable, "disabled", "no audits are available")
		return audit.DebugTarget{}, false
	}
	target, err := s.manager.DebugTarget(id)
	if errors.Is(err, audit.ErrNotLocal) {
		writeError(w, http.StatusForbidden, "not_local", "Checks are only available for project folders you opened.")
		return audit.DebugTarget{}, false
	}
	if err != nil {
		fail(w, err)
		return audit.DebugTarget{}, false
	}
	snapshot, err := s.manager.Snapshot(id)
	if err != nil {
		fail(w, err)
		return audit.DebugTarget{}, false
	}
	if snapshot.Status != model.AuditReady {
		writeError(w, http.StatusConflict, "not_ready", "Wait for the project audit to finish.")
		return audit.DebugTarget{}, false
	}
	return target, true
}

func (s *Server) handleListChecks(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	target, ok := s.checkProject(w, id)
	if !ok {
		return
	}
	out := map[string]any{
		"commands":   diagnostics.DetectChecks(target.ProjectDir),
		"runtimeLog": s.diagnostics.RuntimeLog(id),
	}
	if report, found := s.diagnostics.LatestReport(id); found {
		out["report"] = report
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleRunChecks(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	target, ok := s.checkProject(w, id)
	if !ok {
		return
	}
	if debuggerDisabled() {
		writeError(w, http.StatusServiceUnavailable, "disabled", "Project checks are disabled by configuration.")
		return
	}
	if _, running := s.activeChecks.LoadOrStore(id, true); running {
		writeError(w, http.StatusConflict, "check_running", "A check is already running for this project.")
		return
	}
	defer s.activeChecks.Delete(id)

	commands := diagnostics.DetectChecks(target.ProjectDir)
	if len(commands) == 0 {
		writeError(w, http.StatusUnprocessableEntity, "no_checks", "No supported check commands are available in this project.")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 110*time.Second)
	defer cancel()
	report := diagnostics.RunChecks(ctx, target.ProjectDir, id, commands, func(step diagnostics.StepResult) {
		step.Diagnostics = workspaceDiagnostics(target, step.Diagnostics)
		s.hub.Broadcast(model.Event{Type: model.EventCheckProgress, AuditID: id, Data: step})
	})
	report.Diagnostics = workspaceDiagnostics(target, report.Diagnostics)
	for i := range report.Steps {
		report.Steps[i].Diagnostics = workspaceDiagnostics(target, report.Steps[i].Diagnostics)
	}
	s.diagnostics.SaveReport(report)
	s.hub.Broadcast(model.Event{Type: model.EventCheckDone, AuditID: id, Data: report})
	writeJSON(w, http.StatusOK, map[string]any{"report": report, "runtimeLog": s.diagnostics.RuntimeLog(id)})
}

func (s *Server) handleParseDiagnostics(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	target, ok := s.checkProject(w, id)
	if !ok {
		return
	}
	var req struct {
		Output   string `json:"output"`
		Command  string `json:"command"`
		Kind     string `json:"kind"`
		ExitCode int    `json:"exitCode"`
		Record   bool   `json:"record"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	if !decodeBody(w, r, &req) {
		return
	}
	items := workspaceDiagnostics(target, diagnostics.ParseOutput(req.Output, target.ProjectDir))
	if req.Record {
		if req.Kind != "terminal" && req.Kind != "debug" {
			writeError(w, http.StatusBadRequest, "invalid_kind", "Choose terminal or debug diagnostics.")
			return
		}
		entry := diagnostics.RuntimeLogEntry{Command: req.Command, Kind: req.Kind, ExitCode: req.ExitCode}
		for _, item := range items {
			switch item.Severity {
			case diagnostics.SeverityError:
				entry.ErrorCount++
			case diagnostics.SeverityWarning:
				entry.WarningCount++
			}
		}
		s.diagnostics.RecordRuntime(id, entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{"diagnostics": items, "runtimeLog": s.diagnostics.RuntimeLog(id)})
}

// workspaceDiagnostics gives the editor the same relative file identities as
// the audit file tree. An external tool can report paths outside the project.
func workspaceDiagnostics(target audit.DebugTarget, items []diagnostics.Diagnostic) []diagnostics.Diagnostic {
	prefix, err := filepath.Rel(target.Root, target.ProjectDir)
	if err != nil || !filepath.IsLocal(prefix) {
		return nil
	}
	out := make([]diagnostics.Diagnostic, 0, len(items))
	for _, item := range items {
		name := filepath.FromSlash(item.File)
		if filepath.IsLocal(name) {
			item.File = filepath.ToSlash(filepath.Join(prefix, name))
			out = append(out, item)
		}
	}
	return out
}
