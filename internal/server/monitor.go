package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/tlmcguire/aisai/internal/audit"
	"github.com/tlmcguire/aisai/internal/model"
)

func (s *Server) advisoriesRunning(id string) bool {
	_, rechecking := s.activeRechecks.Load(id)
	return rechecking || s.manager.AdvisoriesRunning(id)
}

func (s *Server) handleAdvisoryChecks(w http.ResponseWriter, r *http.Request) {
	checks, err := s.manager.Checks(r.PathValue("id"))
	if err != nil {
		fail(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"checks": checks})
}

func (s *Server) handleAdvisoryDiff(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, err := s.manager.Snapshot(id); err != nil {
		fail(w, err)
		return
	}
	from, fromErr := strconv.Atoi(r.URL.Query().Get("from"))
	to, toErr := strconv.Atoi(r.URL.Query().Get("to"))
	if fromErr != nil || toErr != nil {
		writeError(w, http.StatusBadRequest, "invalid_check", "Specify the indexes of two advisory checks.")
		return
	}
	diff, err := s.manager.ExportDiff(id, from, to)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_check", err.Error())
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(diff)
}

func (s *Server) handleAdvisoryNotifications(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"notifications": s.manager.Notifications()})
}

func (s *Server) handleReadAdvisoryNotifications(w http.ResponseWriter, _ *http.Request) {
	s.manager.MarkNotificationsRead()
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) handleAdvisoryRecheck(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	snapshot, err := s.manager.Snapshot(id)
	if err != nil {
		fail(w, err)
		return
	}
	if snapshot.Status != model.AuditReady || snapshot.SourcesDeleted {
		writeError(w, http.StatusConflict, "not_ready", "Open a completed audit before rechecking it.")
		return
	}
	tree := r.URL.Query().Get("tree")
	if tree != "" && tree != "current" && tree != "historical" {
		writeError(w, http.StatusBadRequest, "invalid_tree", "Choose the current or historical tree.")
		return
	}
	if tree == "historical" && snapshot.HistoricalCutoff == "" {
		writeError(w, http.StatusConflict, "no_historical_tree", audit.ErrNoHistoricalTree.Error())
		return
	}
	if s.manager.AdvisoriesRunning(id) {
		writeJSON(w, http.StatusAccepted, map[string]any{"started": false, "running": true})
		return
	}
	if _, running := s.activeRechecks.LoadOrStore(id, true); running {
		writeJSON(w, http.StatusAccepted, map[string]any{"started": false, "running": true})
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		result, err := s.manager.RecheckTree(ctx, id, tree)
		s.activeRechecks.Delete(id)
		if err != nil {
			message := err.Error()
			if errors.Is(err, audit.ErrRateLimited) {
				message = "Please wait before rechecking the online advisory database. " + message
			}
			s.hub.Broadcast(model.Event{Type: model.EventAdvisories, AuditID: id, Error: message})
			return
		}
		s.hub.Broadcast(model.Event{Type: model.EventAdvisories, AuditID: id, Data: map[string]any{"newCount": len(result.Diff.Added), "mode": result.Check.Mode}})
	}()
	writeJSON(w, http.StatusAccepted, map[string]any{"started": true})
}
