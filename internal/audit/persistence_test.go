package audit

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/tlmcguire/aisai/internal/config"
	"github.com/tlmcguire/aisai/internal/findings"
	"github.com/tlmcguire/aisai/internal/model"
	"github.com/tlmcguire/aisai/internal/sast"
)

func TestAuditInventorySurvivesRestartAndSourceDeletion(t *testing.T) {
	ctx := context.Background()
	workspace := t.TempDir()
	cfg := &config.Config{Workspace: workspace, Offline: true}
	source := filepath.Join(t.TempDir(), "example")
	writeFile(t, source, "requirements.txt", "Flask==2.0.0")
	writeFile(t, source, "app.py", "import flask\n\ndef view(request):\n    return eval(request.args['text'])\n")
	writeFile(t, cfg.AdvisoryDBPath(), "PyPI/flask.json", `{"vulns":[{"id":"AISAI-INVENTORY-FIXTURE","affected":[{"package":{"name":"flask","ecosystem":"PyPI"},"versions":["2.0.0"]}]}]}`)

	open := func() (*Manager, *findings.Store) {
		t.Helper()
		store, err := findings.Open(filepath.Join(workspace, "findings.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = store.Close() })
		return NewManager(Deps{Config: cfg, Store: store, SAST: sast.NewEngine()}), store
	}
	first, firstStore := open()
	created, err := first.CreateLocal(ctx, source)
	if err != nil {
		t.Fatal(err)
	}
	id := created.ID
	if err := first.Run(ctx, id); err != nil {
		t.Fatal(err)
	}
	beforeAdvisories, err := first.FetchAdvisories(ctx, id, false)
	if err != nil || len(beforeAdvisories) != 1 {
		t.Fatalf("advisories = %+v, %v", beforeAdvisories, err)
	}
	beforeFindings, err := first.Scan(ctx, id)
	if err != nil || len(beforeFindings) == 0 {
		t.Fatalf("scan findings = %+v, %v", beforeFindings, err)
	}
	if err := firstStore.SetState(ctx, id, beforeFindings[0].ID, model.StateConfirmed, nil); err != nil {
		t.Fatal(err)
	}
	beforeGraph, err := first.Graph(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	before, err := first.Snapshot(id)
	if err != nil {
		t.Fatal(err)
	}
	if err := firstStore.Close(); err != nil {
		t.Fatal(err)
	}

	second, secondStore := open()
	list := second.List()
	if len(list) != 1 || list[0].ID != id || list[0].FileCount != before.FileCount ||
		list[0].ChunkCount != before.ChunkCount || list[0].FindingCount != len(beforeFindings) {
		t.Fatalf("restored audits = %+v, expected %+v", list, before)
	}
	graph, err := second.Graph(ctx, id)
	if err != nil || !reflect.DeepEqual(graph, beforeGraph) {
		t.Fatalf("restored graph = %+v, %v; expected %+v", graph, err, beforeGraph)
	}
	checks, err := second.Checks(id)
	if err != nil || len(checks) != 1 || len(checks[0].Advisories) != 1 {
		t.Fatalf("restored advisory checks = %+v, %v", checks, err)
	}
	if _, err := second.DebugTarget(id); !errors.Is(err, ErrNotLocal) {
		t.Fatalf("restored audit should require fresh folder approval to debug: %v", err)
	}
	writeFile(t, source, "app.py", "print('changed original')\n")
	afterFindings, err := second.Scan(ctx, id)
	if err != nil || len(afterFindings) != len(beforeFindings) || afterFindings[0].ID != beforeFindings[0].ID {
		t.Fatalf("rescan of restored source copy = %+v, %v", afterFindings, err)
	}
	persisted, err := secondStore.Get(ctx, id, beforeFindings[0].ID)
	if err != nil || persisted.State != model.StateConfirmed {
		t.Fatalf("restored triage state = %+v, %v", persisted, err)
	}
	if _, err := second.DeleteSources(ctx, id); err != nil {
		t.Fatal(err)
	}
	if err := secondStore.Close(); err != nil {
		t.Fatal(err)
	}

	third, _ := open()
	snapshot, err := third.Snapshot(id)
	if err != nil || !snapshot.SourcesDeleted || snapshot.FileCount != 0 || snapshot.FindingCount != len(beforeFindings) {
		t.Fatalf("restored audit after deleting sources = %+v, %v", snapshot, err)
	}
	graph, err = third.Graph(ctx, id)
	if err != nil || !reflect.DeepEqual(graph, beforeGraph) {
		t.Fatalf("restored graph after deleting sources = %+v, %v", graph, err)
	}
}
